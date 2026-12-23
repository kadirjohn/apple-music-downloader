package delivery

import (
	"testing"
)

func TestParseSingleRange(t *testing.T) {
	t.Parallel()
	const size = 1000
	cases := []struct {
		header string
		start  int64
		length int64
		ok     bool
	}{
		{"bytes=0-99", 0, 100, true},
		{"bytes=100-", 100, 900, true},
		{"bytes=-100", 900, 100, true},
		{"bytes=900-2000", 900, 100, true}, // end clamped to size
		{"bytes=0-0", 0, 1, true},
		{"bytes=999-", 999, 1, true},
		// Rejections.
		{"bytes=1000-", 0, 0, false},   // start at/beyond end
		{"bytes=5-2", 0, 0, false},     // inverted
		{"bytes=abc-def", 0, 0, false}, // malformed
		{"items=0-5", 0, 0, false},     // wrong unit
		{"bytes=0-1,5-6", 0, 0, false}, // multi-range
		{"bytes=-0", 0, 0, false},      // zero suffix
		{"bytes=", 0, 0, false},        // empty
	}
	for _, tc := range cases {
		start, length, err := parseSingleRange(tc.header, size)
		if tc.ok {
			if err != nil {
				t.Fatalf("%s: unexpected error %v", tc.header, err)
			}
			if start != tc.start || length != tc.length {
				t.Fatalf("%s: got %d,%d want %d,%d", tc.header, start, length, tc.start, tc.length)
			}
		} else if err == nil {
			t.Fatalf("%s: expected error", tc.header)
		}
	}
}

func TestSafeFilenameHasNoPath(t *testing.T) {
	t.Parallel()
	name := sanitizeFilename("../../etc/passwd")
	if name == "" || name != "etcpasswd" {
		t.Fatalf("filename not sanitised: %q", name)
	}
	if sanitizeFilename("../..") == "" {
		t.Fatal("all-punctuation input must fall back to a safe default")
	}
}
