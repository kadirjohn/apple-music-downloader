package testenv_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"io"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/ingest"
	"github.com/kadirjohn/amdl-platform/internal/providers"
	"github.com/kadirjohn/amdl-platform/internal/providers/upload"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// pcmWAV builds a real 16-bit PCM WAV of the requested duration. The tone differs per
// seed so two uploads cannot accidentally share a digest.
func pcmWAV(seconds float64, sampleRate, channels, bitDepth int, seed int) []byte {
	const byteRateMul = 1
	frames := int(seconds * float64(sampleRate))
	blockAlign := channels * bitDepth / 8
	dataBytes := frames * blockAlign
	var buf bytes.Buffer
	hdr := make([]byte, 44)
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(36+dataBytes))
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(sampleRate*blockAlign*byteRateMul))
	binary.LittleEndian.PutUint16(hdr[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(hdr[34:36], uint16(bitDepth))
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], uint32(dataBytes))
	buf.Write(hdr)
	samples := make([]int16, frames*channels)
	for i := range samples {
		samples[i] = int16((i*seed)%2000 - 1000)
	}
	out := make([]byte, dataBytes)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(s))
	}
	buf.Write(out)
	return buf.Bytes()
}

// TestOperatorUploadBecomesPlayableMedia is the end-to-end proof that real, authorized
// audio can enter the platform: an operator uploads a licensed WAV, it is recorded as an
// approved source, a user requests it, the acquisition worker streams it through the
// ordinary pipeline, and a web download returns byte-identical audio.
func TestOperatorUploadBecomesPlayableMedia(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()

	// The fixture provider is replaced by the upload provider: this test must not touch
	// synthesised bytes anywhere.
	up := upload.New(env.Staging)
	env.Acq.Providers = providers.NewRegistry(up)

	owner := env.CreateUser("owner", rbac.RoleOwner)
	trackID := env.AddTrack("Licensed Session", "Studio Artist", "lic-001", "prf_wav_pcm")

	svc := &ingest.Service{DB: env.DB, Staging: env.Staging, MaxBytes: 32 << 20, Now: env.Now}
	audio := pcmWAV(0.5, 44100, 2, 16, 3)
	res, err := svc.Upload(ctx, ingest.Request{
		TrackID: trackID, ProfileID: "prf_wav_pcm", Filename: "session.wav",
		Body: bytes.NewReader(audio), DeclaredSize: int64(len(audio)),
	})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if res.Bytes != int64(len(audio)) {
		t.Fatalf("bytes: got %d want %d", res.Bytes, len(audio))
	}
	if res.Container != "wav" || res.Codec != "pcm_s16le" {
		t.Fatalf("measured facts wrong: %+v", res)
	}
	if res.DurationMS < 400 || res.DurationMS > 600 {
		t.Fatalf("duration should be ~500ms, got %d", res.DurationMS)
	}
	if res.Recoverability != string(domain.RecoverLocationOnly) {
		t.Fatalf("an upload-only asset must be location_only, got %s", res.Recoverability)
	}

	// The user requests it like any other asset.
	out, err := env.Admit(owner, trackID, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatalf("admit: %v", err)
	}
	env.RunAcquisitionOnce()

	job, err := env.DB.JobForRequest(ctx, out.Request.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if job.State != domain.JobReady {
		t.Fatalf("job state: %s (last error %q)", job.State, job.LastErrorCode)
	}

	// The stored source must be byte-identical to what was uploaded.
	loc, err := env.DB.HealthyLocalLocation(ctx, job.AssetID, domain.StorageEphemeral, env.Now())
	if err != nil {
		entry, _ := env.DB.AssetByID(ctx, job.AssetID)
		_ = entry
		t.Fatalf("ephemeral location: %v", err)
	}
	f, err := env.Staging.Open(loc.RelativePath)
	if err != nil {
		t.Fatalf("open published: %v", err)
	}
	stored, _ := io.ReadAll(f)
	_ = f.Close()
	if !bytes.Equal(stored, audio) {
		t.Fatalf("published bytes differ from uploaded bytes (%d vs %d)", len(stored), len(audio))
	}
	asset, err := env.DB.AssetByID(ctx, job.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	if asset.SHA256 != res.SHA256 {
		t.Fatalf("asset digest %s != measured %s", asset.SHA256, res.SHA256)
	}
}

// TestUploadRefusedWithoutApprovedRights proves an upload cannot confer its own
// permission: the track must already carry an approved policy.
func TestUploadRefusedWithoutApprovedRights(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{})
	ctx := context.Background()

	// A track with no rights row at all.
	trackID := domain.TrackID(ids.New(ids.Track))
	if err := env.DB.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO tracks (id, title, artist, duration_ms, created_at, updated_at)
			VALUES (?, 'Uncleared', 'Nobody', 1000, 0, 0)`, trackID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	svc := &ingest.Service{DB: env.DB, Staging: env.Staging, MaxBytes: 32 << 20, Now: env.Now}
	audio := pcmWAV(0.2, 44100, 2, 16, 1)
	_, err := svc.Upload(ctx, ingest.Request{
		TrackID: trackID, ProfileID: "prf_wav_pcm", Filename: "x.wav",
		Body: bytes.NewReader(audio), DeclaredSize: int64(len(audio)),
	})
	if err != ingest.ErrRightsNotApproved {
		t.Fatalf("expected ErrRightsNotApproved, got %v", err)
	}
	// Nothing must have been left in staging for a refused upload.
	if n := countStaged(t, env); n != 0 {
		t.Fatalf("refused upload left %d staged files", n)
	}
}

// TestUploadRejectsWrongContainer proves the profile is not a suggestion: a FLAC file
// offered as a WAV profile is refused before any file is retained.
func TestUploadRejectsWrongContainer(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{})
	ctx := context.Background()
	env.CreateUser("u", rbac.RoleUser)
	trackID := env.AddTrack("Mismatch", "Artist", "lic-mis", "prf_wav_pcm")

	flac := append([]byte("fLaC"), bytes.Repeat([]byte{0}, 512)...)
	svc := &ingest.Service{DB: env.DB, Staging: env.Staging, MaxBytes: 32 << 20, Now: env.Now}
	_, err := svc.Upload(ctx, ingest.Request{
		TrackID: trackID, ProfileID: "prf_wav_pcm", Filename: "x.flac",
		Body: bytes.NewReader(flac), DeclaredSize: int64(len(flac)),
	})
	if err == nil {
		t.Fatal("a FLAC file must not satisfy a WAV profile")
	}
	if n := countStaged(t, env); n != 0 {
		t.Fatalf("rejected upload left %d staged files", n)
	}
}

// TestUploadRejectsOversize proves the byte ceiling is enforced while streaming, even
// when the client understates the length.
func TestUploadRejectsOversize(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{})
	ctx := context.Background()
	env.CreateUser("u", rbac.RoleUser)
	trackID := env.AddTrack("Huge", "Artist", "lic-huge", "prf_wav_pcm")

	svc := &ingest.Service{DB: env.DB, Staging: env.Staging, MaxBytes: 4096, Now: env.Now}
	audio := pcmWAV(2, 44100, 2, 16, 1)
	_, err := svc.Upload(ctx, ingest.Request{
		TrackID: trackID, ProfileID: "prf_wav_pcm", Filename: "big.wav",
		Body: bytes.NewReader(audio), DeclaredSize: 100, // lies about the size
	})
	if err == nil {
		t.Fatal("oversize stream must be refused")
	}
	if n := countStaged(t, env); n != 0 {
		t.Fatalf("oversize upload left %d staged files", n)
	}
}

// countStaged reports how many live staged paths a run left behind.
func countStaged(t *testing.T, env *testenv.Env) int {
	t.Helper()
	paths, err := env.DB.ActiveRelativePaths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(paths)
}

// TestUploadRecoverabilityStaysLocationOnly proves the honest answer survives publishing.
// An uploaded file has no second original: once the ephemeral copy is cleaned up the
// bytes are gone forever, so the asset must never advertise itself as recoverable from
// source. Every publisher used to overwrite this with `source_available`.
func TestUploadRecoverabilityStaysLocationOnly(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	up := upload.New(env.Staging)
	env.Acq.Providers = providers.NewRegistry(up)

	user := env.CreateUser("u", rbac.RoleUser)
	trackID := env.AddTrack("Honest", "Artist", "lic-honest", "prf_wav_pcm")
	svc := &ingest.Service{DB: env.DB, Staging: env.Staging, MaxBytes: 32 << 20, Now: env.Now}
	audio := pcmWAV(0.3, 44100, 2, 16, 9)
	if _, err := svc.Upload(ctx, ingest.Request{
		TrackID: trackID, ProfileID: "prf_wav_pcm", Filename: "h.wav",
		Body: bytes.NewReader(audio), DeclaredSize: int64(len(audio)),
	}); err != nil {
		t.Fatalf("upload: %v", err)
	}
	out, err := env.Admit(user, trackID, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()
	asset, err := env.DB.AssetByID(ctx, out.Request.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	if asset.State != domain.AssetReady {
		t.Fatalf("asset not ready: %s", asset.State)
	}
	if asset.Recoverability != domain.RecoverLocationOnly {
		t.Fatalf("an upload-only asset must stay location_only after publish, got %s",
			asset.Recoverability)
	}
}

// TestFixtureRecoverabilityIsSourceAvailable proves the opposite case: a re-openable
// remote source does make the asset recoverable, so the distinction is real rather than
// a constant.
func TestFixtureRecoverabilityIsSourceAvailable(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	user := env.CreateUser("u", rbac.RoleUser)
	trackID := env.AddTrack("Rebuildable", "Artist", "fx-recover", "prf_wav_pcm")
	out, err := env.Admit(user, trackID, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()
	asset, err := env.DB.AssetByID(ctx, out.Request.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	if asset.Recoverability != domain.RecoverSourceAvailable {
		t.Fatalf("a fixture-backed asset is recoverable from source, got %s", asset.Recoverability)
	}
}
