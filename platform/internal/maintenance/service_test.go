package maintenance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
)

// The state serialises with documented snake_case names. The admin dashboard and the
// public status page both read `mode`; leaking Go field names silently blanks the UI.
func TestStateJSONShape(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(maintenance.State{Mode: domain.ModeIngestPaused, Version: 3})
	if err != nil {
		t.Fatal(err)
	}
	payload := string(raw)
	for _, want := range []string{`"mode"`, `"reason_public"`, `"set_by"`, `"version"`} {
		if !strings.Contains(payload, want) {
			t.Fatalf("missing %s in %s", want, payload)
		}
	}
	for _, forbidden := range []string{"Mode", "ReasonPublic", "SetBy", "Version"} {
		if strings.Contains(payload, `"`+forbidden) {
			t.Fatalf("Go field name %q leaked: %s", forbidden, payload)
		}
	}
}

// Mode predicates drive admission and delivery guards; assert them directly.
func TestModePredicates(t *testing.T) {
	t.Parallel()
	cases := []struct {
		mode                                    domain.MaintenanceMode
		blocksIngest, blocksDelivery, blocksNew bool
	}{
		{domain.ModeNormal, false, false, false},
		{domain.ModeIngestPaused, true, false, false},
		{domain.ModeReadOnly, false, false, true},
		{domain.ModeFullMaintenance, true, true, true},
	}
	for _, c := range cases {
		st := maintenance.State{Mode: c.mode}
		if st.BlocksIngest() != c.blocksIngest {
			t.Fatalf("%s: BlocksIngest = %v", c.mode, st.BlocksIngest())
		}
		if st.BlocksDelivery() != c.blocksDelivery {
			t.Fatalf("%s: BlocksDelivery = %v", c.mode, st.BlocksDelivery())
		}
		if st.BlocksNewRequests() != c.blocksNew {
			t.Fatalf("%s: BlocksNewRequests = %v", c.mode, st.BlocksNewRequests())
		}
	}
}
