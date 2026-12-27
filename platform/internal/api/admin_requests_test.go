package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// The admin request list must show every request when no user filter is given. It
// delegated to the per-user query with an empty user id, which compiled to
// `WHERE user_id = ”` — so the panel was permanently empty no matter how many
// requests existed, and requests could not be investigated from the UI at all.
func TestAdminRequestListWithoutFilterReturnsAll(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)
	seedRequests(t, env.db, "usr_a", "trk_a", "req_a")
	seedRequests(t, env.db, "usr_b", "trk_b", "req_b")

	code, body := env.get(t, "/admin/requests")
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	var out struct {
		Requests []map[string]any `json:"requests"`
		Total    int              `json:"total"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Total != 2 || len(out.Requests) != 2 {
		t.Fatalf("unfiltered admin list must show both requests, got total=%d rows=%d: %s",
			out.Total, len(out.Requests), body)
	}
}

// Filtering by a user still narrows the list, so the fix did not turn the filter off.
func TestAdminRequestListFiltersByUser(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)
	seedRequests(t, env.db, "usr_a", "trk_a", "req_a")
	seedRequests(t, env.db, "usr_b", "trk_b", "req_b")

	code, body := env.get(t, "/admin/requests?user_id=usr_a")
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	var out struct {
		Requests []map[string]any `json:"requests"`
		Total    int              `json:"total"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Total != 1 || len(out.Requests) != 1 {
		t.Fatalf("user filter must return only that user's requests, got total=%d: %s", out.Total, body)
	}
	if got := out.Requests[0]["request_id"]; got != "req_a" {
		t.Fatalf("expected req_a, got %v", got)
	}
}

// seedRequests inserts one request for a user, with the rows it references.
func seedRequests(t *testing.T, d *db.DB, userID, trackID, reqID string) {
	t.Helper()
	ctx := context.Background()
	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO users (id, username, username_normalized, password_hash, role_id, status, created_at, updated_at)
		  VALUES (?, ?, ?, 'x', 'rol_user', 'enabled', 0, 0)`, []any{userID, userID, userID}},
		{`INSERT INTO tracks (id,title,artist,created_at,updated_at) VALUES (?, 'T','A',0,0)`, []any{trackID}},
		{`INSERT INTO source_mappings (id,track_id,source_id,source_kind,external_id,created_at)
		  VALUES (?, ?, 'fixture','fixture',?,0)`, []any{"src_" + trackID, trackID, "ext_" + trackID}},
		{`INSERT INTO rights_policies (id,scope_key,version,status,allowed_web,allowed_telegram,created_at)
		  VALUES (?, ?, 1,'approved',1,1,0)`, []any{"rts_" + trackID, "s:" + trackID}},
		{`INSERT INTO assets (id,logical_key,track_id,profile_id,source_mapping_id,rights_policy_id,state,created_at)
		  VALUES (?, ?, ?, 'prf_wav_pcm', ?, ?, 'ready', 0)`,
			[]any{"ast_" + trackID, "lk_" + trackID, trackID, "src_" + trackID, "rts_" + trackID}},
		{`INSERT INTO requests (id,user_id,track_id,asset_id,rights_policy_id,destination_kind,
		   delivery_policy_id,delivery_policy_version,delivery_preference,state,resolution_kind,
		   fallback_allowed,created_at,updated_at)
		  VALUES (?, ?, ?, ?, ?, 'web','dlp_download_only',1,'web_download','ready',
		   'new_acquisition',1,0,0)`, []any{reqID, userID, trackID, "ast_" + trackID, "rts_" + trackID}},
	}
	for _, s := range stmts {
		if _, err := d.SQL.ExecContext(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed %q: %v", s.q, err)
		}
	}
	_ = domain.RequestReady
}
