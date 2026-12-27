package catalog

import (
	"strings"
	"testing"
)

func TestNormalizeKeyTurkish(t *testing.T) {
	t.Parallel()
	// İ/i/I/ı are the Turkish edge cases the spec calls out explicitly.
	pairs := [][2]string{
		{"İstanbul", "istanbul"},
		{"ISTANBUL", "istanbul"},
		{"ışık", "isik"},
		{"Café", "cafe"},
		{"  Night   Road ", "night road"},
	}
	for _, p := range pairs {
		if got, want := NormalizeKey(p[0]), NormalizeKey(p[1]); got != want {
			t.Fatalf("NormalizeKey(%q)=%q != NormalizeKey(%q)=%q", p[0], got, p[1], want)
		}
	}
	// Display text keeps the original characters and case.
	if got := NormalizeText("İstanbul Şarkı"); got != "İstanbul Şarkı" {
		t.Fatalf("NormalizeText lost metadata: %q", got)
	}
}

func TestSuggestedPrimaryTag(t *testing.T) {
	t.Parallel()
	got := SuggestedPrimaryTag("Demo Artist", "Night Road", "trk_jbswy3dpjbswy3dpjbswy3dpjb")
	if !strings.HasPrefix(got, "demo_artist_night_road_") {
		t.Fatalf("unexpected tag %q", got)
	}
	if len(got) > maxSlugLen {
		t.Fatalf("tag too long: %d", len(got))
	}
	// Deterministic for the same track id.
	if again := SuggestedPrimaryTag("Demo Artist", "Night Road", "trk_jbswy3dpjbswy3dpjbswy3dpjb"); again != got {
		t.Fatalf("not deterministic: %q vs %q", got, again)
	}
	// Long titles are truncated but keep the disambiguating suffix.
	long := SuggestedPrimaryTag(strings.Repeat("A", 100), strings.Repeat("B", 100), "trk_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	if len(long) > maxSlugLen || !strings.HasSuffix(long, ShortID("trk_aaaaaaaaaaaaaaaaaaaaaaaaaa")) {
		t.Fatalf("bad long tag %q", long)
	}
}

func TestNormalizeTagSlug(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"#Night Road": "night_road",
		"a--b":        "a_b",
		"__x__":       "x",
		"Ünlü Şarkı":  "unlu_sarki",
		"":            "",
		"emoji 🎵 tag": "emoji_tag",
	}
	for in, want := range cases {
		if got := NormalizeTagSlug(in); got != want {
			t.Fatalf("NormalizeTagSlug(%q)=%q want %q", in, got, want)
		}
	}
}

func TestRenderTagTemplate(t *testing.T) {
	t.Parallel()
	got := RenderTagTemplate("{artist}_{title}_{short_track_id}", "Demo Artist", "Night Road", "trk_jbswy3dpjbswy3dpjbswy3dpjb")
	want := "demo_artist_night_road_" + ShortID("trk_jbswy3dpjbswy3dpjbswy3dpjb")
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestLogicalKey(t *testing.T) {
	t.Parallel()
	base := LogicalKey("trk_1", "prf_1", "rev1", "scope_a")
	if base != LogicalKey("trk_1", "prf_1", "rev1", "scope_a") {
		t.Fatal("logical key must be deterministic")
	}
	if base == LogicalKey("trk_1", "prf_1", "rev1", "scope_b") {
		t.Fatal("different rights scopes must not collide")
	}
	if base == LogicalKey("trk_1", "prf_2", "rev1", "scope_a") {
		t.Fatal("different profiles must not collide")
	}
	if base == LogicalKey("trk_1", "prf_1", "rev2", "scope_a") {
		t.Fatal("different source revisions must not collide")
	}
	// Whitespace normalises so a padded value cannot create a second key.
	if base != LogicalKey(" trk_1", "prf_1 ", "rev1", " scope_a") {
		t.Fatal("whitespace should normalise")
	}
	// Field-boundary shifting must not collide (canonical JSON, not concatenation).
	if LogicalKey("ab", "c", "", "") == LogicalKey("a", "bc", "", "") {
		t.Fatal("field boundary collision")
	}
}
