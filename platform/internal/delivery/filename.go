package delivery

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// maxNameBytes keeps an attachment name well under the 255-byte limit most filesystems
// share, with room for the " (1)" a browser appends to a second copy.
const maxNameBytes = 180

// TrackFilename is the name a person sees in their downloads folder: "Artist - Title.ext".
//
// It discloses nothing new: the same title and artist are on the page the file was asked
// from. Everything a filesystem or a header could misread is dropped, and when nothing
// readable is left the caller's own fallback (derived from an id) is used instead.
func TrackFilename(artist, title, container, fallback string) string {
	base := cleanNamePart(title)
	if a := cleanNamePart(artist); a != "" && base != "" {
		base = a + " - " + base
	}
	base = strings.TrimRight(clipBytes(base, maxNameBytes), " .-")
	if base == "" {
		base = sanitizeFilename(fallback)
	}
	return base + extFor(container)
}

// cleanNamePart keeps letters of any script and drops what is unsafe in a file name: path
// separators, the characters Windows refuses, control characters, and the invisible
// formatting characters that can make "exe.wav" read as something else.
func cleanNamePart(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == utf8.RuneError, unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			b.WriteByte(' ')
		case strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	// Leading dots would hide the file or climb a directory; runs of spaces are noise.
	return strings.TrimLeft(strings.Join(strings.Fields(b.String()), " "), ". ")
}

// clipBytes shortens s to at most n bytes without cutting a character in half.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// attachmentName names a member's download after the track. A track row that cannot be
// read is not worth failing a transfer for: the id-based name still works.
func attachmentName(ctx context.Context, tx db.DBTX, asset domain.Asset, reqID domain.RequestID) string {
	var title, artist string
	if err := tx.QueryRowContext(ctx, `SELECT title, artist FROM tracks WHERE id = ?`, asset.TrackID).
		Scan(&title, &artist); err != nil {
		return SafeFilename(asset, reqID)
	}
	return TrackFilename(artist, title, asset.Container, "track-"+strings.TrimPrefix(string(reqID), "req_"))
}
