package catalog

import (
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// The catalog advertises which delivery modes a ready asset can use. Offering local
// library retention when the process has no library root promises a mode the worker
// cannot publish into, so the offered list must be narrowed to the running platform.
func TestPlatformModesDropsUnavailableLibrary(t *testing.T) {
	t.Parallel()
	modes := []domain.DeliveryMode{domain.ModeTelegramNative, domain.ModeLocalEphemeral, domain.ModeLocalLibrary}

	off := &Service{LibraryEnabled: func() bool { return false }}
	got := off.platformModes(modes)
	for _, m := range got {
		if m == domain.ModeLocalLibrary {
			t.Fatalf("library mode must not be offered without a library root: %v", got)
		}
	}
	if len(got) != 2 {
		t.Fatalf("expected the other two modes to survive, got %v", got)
	}
	// The input slice is owned by the caller and must not be mutated in place.
	if len(modes) != 3 || modes[2] != domain.ModeLocalLibrary {
		t.Fatalf("platformModes mutated its input: %v", modes)
	}

	on := &Service{LibraryEnabled: func() bool { return true }}
	if got := on.platformModes(modes); len(got) != 3 {
		t.Fatalf("an enabled library keeps every mode, got %v", got)
	}
	// A service built without the hook (unit tests, tools) reports nothing as available.
	bare := &Service{}
	if got := bare.platformModes(modes); len(got) != 2 {
		t.Fatalf("an unwired service must not advertise the library, got %v", got)
	}
}
