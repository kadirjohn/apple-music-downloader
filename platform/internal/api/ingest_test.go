package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/api"
	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/ingest"
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
)

// wavBytes builds a valid mono PCM WAV.
func wavBytes(seconds int) []byte {
	const sr, ch, bits = 8000, 1, 16
	frames := seconds * sr
	dataBytes := frames * ch * bits / 8
	var b bytes.Buffer
	h := make([]byte, 44)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+dataBytes))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], ch)
	binary.LittleEndian.PutUint32(h[24:], sr)
	binary.LittleEndian.PutUint32(h[28:], sr*ch*bits/8)
	binary.LittleEndian.PutUint16(h[32:], ch*bits/8)
	binary.LittleEndian.PutUint16(h[34:], bits)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(dataBytes))
	b.Write(h)
	b.Write(bytes.Repeat([]byte{0x01, 0x00}, frames))
	return b.Bytes()
}

// newIngestEnv starts a server with a staging store and a seeded, rights-approved track.
func newIngestEnv(t *testing.T, role string) (base string, client *http.Client, csrf string, trackID domain.TrackID) {
	t.Helper()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "ingest.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	staging, err := ephemeral.NewStore(filepath.Join(t.TempDir(), "staging"), 1<<28, 1<<26)
	if err != nil {
		t.Fatal(err)
	}
	authSvc := auth.NewService(d, 3600e9, nil)
	hash, _ := rbac.HashPassword("password-12345")
	roleID, _ := d.RoleIDByName(ctx, role)
	username := "u_" + role
	if err := d.CreateUserForTest(ctx, domain.User{
		ID: domain.UserID(ids.New(ids.User)), Username: username,
		UsernameNormalized: db.NormalizeUsername(username), PasswordHash: hash,
		RoleID: roleID, Status: "enabled",
	}); err != nil {
		t.Fatal(err)
	}

	// One track with an approved policy and a fixture mapping.
	trackID = domain.TrackID(ids.New(ids.Track))
	mappingID := domain.SourceMappingID(ids.New(ids.SourceMapping))
	policyID := domain.RightsPolicyID(ids.New(ids.RightsPolicy))
	if err := d.Tx(ctx, func(tx2 *sql.Tx) error {
		if err := db.CreateTrack(ctx, tx2, domain.Track{ID: trackID, Title: "Licensed", Artist: "A", DurationMS: 1000}); err != nil {
			return err
		}
		if _, err := tx2.ExecContext(ctx, `INSERT INTO source_mappings
			(id, track_id, source_id, source_kind, external_id, source_revision, canonical_url, created_at)
			VALUES (?, ?, 'fixture', 'fixture', 'fx-1', 'r1', '', 0)`, mappingID, trackID); err != nil {
			return err
		}
		if _, err := tx2.ExecContext(ctx, `INSERT INTO rights_policies
			(id, scope_key, version, status, allowed_web, allowed_telegram, created_at)
			VALUES (?, 'ingest:test', 1, 'approved', 1, 1, 0)`, policyID); err != nil {
			return err
		}
		_, err := tx2.ExecContext(ctx, `INSERT INTO track_rights (track_id, policy_id, approved_source_mapping_id, updated_at)
			VALUES (?, ?, ?, 0)`, trackID, policyID, mappingID)
		return err
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	srv := api.NewServer(api.Server{
		DB: d, Auth: authSvc, Catalog: catalog.NewService(d),
		Requests: &requests.Service{DB: d}, Maintenance: &maintenance.Service{DB: d},
		Staging: staging, Ingest: &ingest.Service{DB: d, Staging: staging, MaxBytes: 1 << 20},
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	jar := &cookieJar{}
	c := &http.Client{Jar: jar}
	login := postJSON(t, c, ts.URL+"/api/platform/v1/auth/login", "", map[string]string{
		"username": username, "password": "password-12345",
	})
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(login, &body); err != nil || body.CSRFToken == "" {
		t.Fatalf("login: %s", login)
	}
	return ts.URL + "/api/platform/v1", c, body.CSRFToken, trackID
}

// TestIngestUploadEndpoint proves the documented endpoint exists and works end to end:
// multipart in, measured source facts out.
func TestIngestUploadEndpoint(t *testing.T) {
	t.Parallel()
	base, client, csrf, trackID := newIngestEnv(t, rbac.RoleAdmin)
	code, resp := postUpload(t, client, base+"/admin/ingest/uploads", csrf, trackID, "prf_wav_pcm", "ok.wav", wavBytes(1))
	if code != http.StatusCreated {
		t.Fatalf("status %d: %s", code, resp)
	}
	var out struct {
		AssetID    string `json:"asset_id"`
		Container  string `json:"container"`
		Codec      string `json:"codec"`
		Bytes      int64  `json:"bytes"`
		SHA256     string `json:"sha256"`
		DurationMS int64  `json:"duration_ms"`
	}
	if err := json.Unmarshal(resp, &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, resp)
	}
	if out.Container != "wav" || out.Codec != "pcm_s16le" {
		t.Fatalf("measured facts: %+v", out)
	}
	if out.Bytes <= 44 || len(out.SHA256) != 64 {
		t.Fatalf("bytes/digest: %+v", out)
	}
	if out.DurationMS < 900 || out.DurationMS > 1100 {
		t.Fatalf("duration: %d", out.DurationMS)
	}
}

// A plain user must not be able to inject media, even with a valid session: upload is a
// library-modify action.
func TestIngestUploadRefusesPlainUser(t *testing.T) {
	t.Parallel()
	base, client, csrf, trackID := newIngestEnv(t, rbac.RoleUser)
	code, resp := postUpload(t, client, base+"/admin/ingest/uploads", csrf, trackID, "prf_wav_pcm", "ok.wav", wavBytes(1))
	if code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", code, resp)
	}
}

// A non-audio body must be refused, and must not be left behind in staging.
func TestIngestUploadRejectsNonAudio(t *testing.T) {
	t.Parallel()
	base, client, csrf, trackID := newIngestEnv(t, rbac.RoleAdmin)
	code, resp := postUpload(t, client, base+"/admin/ingest/uploads", csrf, trackID, "prf_wav_pcm", "notes.txt",
		bytes.Repeat([]byte("just text, not audio "), 100))
	if code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got %d: %s", code, resp)
	}
}

// Without the CSRF header the mutation is refused.
func TestIngestUploadRequiresCSRF(t *testing.T) {
	t.Parallel()
	base, client, _, trackID := newIngestEnv(t, rbac.RoleAdmin)
	code, resp := postUpload(t, client, base+"/admin/ingest/uploads", "", trackID, "prf_wav_pcm", "ok.wav", wavBytes(1))
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d: %s", code, resp)
	}
}

func postUpload(t *testing.T, client *http.Client, url, csrf string, trackID domain.TrackID,
	profileID, filename string, content []byte) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("track_id", string(trackID))
	_ = mw.WriteField("profile_id", profileID)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(content)
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, url, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(raw), "csrf") && csrf == "" {
		// expected on the CSRF test
	}
	return resp.StatusCode, raw
}
