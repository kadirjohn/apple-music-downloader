package delivery

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTrackFilename(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, artist, title, container, want string }{
		{"turkish letters survive", "Ayşe Güneş", "Gece Yolu", "wav", "Ayşe Güneş - Gece Yolu.wav"},
		{"no artist", "", "Gece Yolu", "flac", "Gece Yolu.flac"},
		{"path separators", "../../etc", "pass/wd", "m4a", "etc - pass wd.m4a"},
		{"windows characters", `A:B*?`, `"C" <D>|`, "mp3", "A B - C D.mp3"},
		{"header injection", "A\r\nSet-Cookie: x", "B", "ogg", "A Set-Cookie x - B.ogg"},
		{"bidi override", "A", "evil\u202Efdp", "wav", "A - evil fdp.wav"},
		{"nothing readable", "", "../..", "wav", "track-abc.wav"},
		{"unknown container", "A", "B", "zip", "A - B.bin"},
	} {
		if got := TrackFilename(tc.artist, tc.title, tc.container, "track-abc"); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTrackFilenameIsBounded(t *testing.T) {
	t.Parallel()
	got := TrackFilename(strings.Repeat("ş", 200), strings.Repeat("ğ", 200), "wav", "x")
	if len(got) > maxNameBytes+len(".wav") {
		t.Fatalf("name is %d bytes", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatalf("name was cut inside a character: %q", got)
	}
}
