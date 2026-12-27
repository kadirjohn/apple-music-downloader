package db

import (
	"encoding/json"
	"strings"
	"testing"
)

// DTOs that cross the HTTP boundary must serialise with documented snake_case names.
// A Go field name leaking here blanks the admin UI (this happened twice), so the shape
// is asserted directly.
func TestAPIDTOJSONShape(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(StoragePolicyRow{Preset: "download_only", Version: 2})
	if err != nil {
		t.Fatal(err)
	}
	payload := string(raw)
	for _, want := range []string{`"preset"`, `"capabilities"`, `"version"`, `"grant_ttl_seconds"`} {
		if !strings.Contains(payload, want) {
			t.Fatalf("missing %s in %s", want, payload)
		}
	}
	for _, forbidden := range []string{`"Preset"`, `"Version"`, `"Capabilities"`} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("Go field name leaked: %s", forbidden)
		}
	}
}

// Backup history must expose an id and never the server filesystem path.
func TestBackupRunJSONShape(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(BackupRunRow{ID: "bak_1", State: "succeeded"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"backup_id"`) {
		t.Fatalf("missing backup_id: %s", raw)
	}
	if strings.Contains(string(raw), "DestinationRef") {
		t.Fatalf("filesystem path field leaked: %s", raw)
	}
}
