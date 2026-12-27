package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// NormalizeText collapses whitespace in user-supplied display text while keeping
// the original characters and case.
func NormalizeText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// NormalizeKey produces a case-folded, accent-stripped key for equality lookups
// and FTS input. Turkish dotless ı maps to i and İ to i so `İstanbul` and
// `istanbul` collide deliberately — the display metadata keeps the original.
func NormalizeKey(s string) string {
	s = NormalizeText(s)
	// Fold Turkish dotless/dotted capitals before lower-casing: `İ` lowercases to
	// `i` + combining dot, which would otherwise leave an `i` plus a mark.
	s = strings.Map(func(r rune) rune {
		switch r {
		case 'İ', 'ı':
			return 'i'
		}
		return r
	}, s)
	var b strings.Builder
	for _, r := range s {
		r = unicode.ToLower(r)
		// Decompose so accented letters lose their base-carrying marks below.
		for _, d := range norm.NFD.String(string(r)) {
			if unicode.Is(unicode.Mn, d) {
				continue
			}
			b.WriteRune(d)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// normalizeTag pulls a user- or template-supplied tag towards the allowed slug
// alphabet: letters, digits and underscores; separators collapse to `_`.
func normalizeTag(s string) string {
	s = NormalizeKey(s)
	var b strings.Builder
	lastUnderscore := false
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastUnderscore = false
		default:
			if !lastUnderscore && b.Len() > 0 {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	return strings.Trim(b.String(), "_")
}

// NormalizeTagSlug canonicalises a hashtag body (without the leading `#`).
func NormalizeTagSlug(s string) string { return normalizeTag(s) }

const maxSlugLen = 48

// ShortID returns a stable 6-hex-character suffix derived from a platform track id.
// It is not a secret; it only disambiguates colliding slugs.
func ShortID(trackID string) string {
	sum := sha256.Sum256([]byte(trackID))
	return hex.EncodeToString(sum[:])[:6]
}

// SuggestedPrimaryTag builds the deterministic default hashtag
// `#<artist>_<title>_<short>` truncated to a Telegram-friendly length.
func SuggestedPrimaryTag(artist, title, trackID string) string {
	base := normalizeTag(artist + " " + title)
	short := ShortID(trackID)
	if keep := maxSlugLen - len(short) - 1; len(base) > keep {
		base = strings.Trim(base[:keep], "_")
	}
	if base == "" {
		return short
	}
	return base + "_" + short
}

// RenderTagTemplate expands the supported placeholders in a tag template. Unknown
// placeholders are left untouched so the admin preview shows the mistake instead of
// silently dropping data.
func RenderTagTemplate(tmpl, artist, title, trackID string) string {
	r := strings.NewReplacer(
		"{artist}", artist,
		"{title}", title,
		"{short_track_id}", ShortID(trackID),
		"{track_id}", trackID,
	)
	return normalizeTag(r.Replace(tmpl))
}

type logicalKeyInput struct {
	Schema         int    `json:"schema"`
	TrackID        string `json:"track_id"`
	ProfileID      string `json:"profile_id"`
	SourceRevision string `json:"source_revision"`
	RightsScope    string `json:"rights_scope"`
}

// LogicalKey computes the immutable asset cache key from the four identity
// dimensions in the spec. Struct field order is fixed and the encoder is Go's
// canonical JSON, so equal inputs always produce equal keys. Empty and whitespace
// values normalise to "".
func LogicalKey(trackID, profileID, sourceRevision, rightsScope string) string {
	in := logicalKeyInput{
		Schema:         1,
		TrackID:        strings.TrimSpace(trackID),
		ProfileID:      strings.TrimSpace(profileID),
		SourceRevision: strings.TrimSpace(sourceRevision),
		RightsScope:    strings.TrimSpace(rightsScope),
	}
	buf, _ := json.Marshal(in) // cannot fail for this shape
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:])
}
