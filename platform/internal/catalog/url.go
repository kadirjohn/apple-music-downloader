// Package catalog owns canonical track identity: offline Apple Music link parsing,
// Unicode normalisation, tag slugs, and the immutable asset logical key.
package catalog

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// LinkKind distinguishes what the user pasted.
type LinkKind string

const (
	LinkTrack    LinkKind = "track"
	LinkAlbum    LinkKind = "album"
	LinkPlaylist LinkKind = "playlist"
	LinkArtist   LinkKind = "artist"
	LinkUnknown  LinkKind = "unknown"
)

// AppleLink is the offline identity extracted from a music.apple.com URL. No
// network call is made: the parser only normalises what the user supplied.
type AppleLink struct {
	Kind       LinkKind
	Storefront string // lowercase 2-letter storefront code, e.g. "us"
	AlbumID    string // collection id from the path, if any
	TrackID    string // song id from `?i=` or a /song/ path
	Slug       string // informational only; never used for identity
	CleanURL   string
}

var trackIDPattern = regexp.MustCompile(`^[0-9]{1,20}$`)

// ErrNotAppleURL is returned when the input is not a music.apple.com link at all.
var ErrNotAppleURL = errors.New("not an Apple Music URL")

// ErrInvalidAppleURL is returned when the link is Apple-shaped but fails the
// security or shape checks.
type ErrInvalidAppleURL struct{ Reason string }

func (e *ErrInvalidAppleURL) Error() string { return "invalid Apple Music URL: " + e.Reason }

// ParseAppleURL parses an Apple Music link without touching the network.
//
// Rejected inputs: non-https schemes, credentials in the authority, explicit
// ports, control characters, loopback/private hosts, malformed paths, unknown
// storefronts. The `i` query parameter always wins over the album path id, so an
// album link with `?i=` resolves to that song — never the collection.
func ParseAppleURL(raw string) (AppleLink, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return AppleLink{}, ErrNotAppleURL
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return AppleLink{}, &ErrInvalidAppleURL{Reason: "control characters"}
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return AppleLink{}, ErrNotAppleURL
	}
	if !strings.EqualFold(u.Hostname(), "music.apple.com") {
		if strings.Contains(strings.ToLower(u.Host), "music.apple.com") {
			return AppleLink{}, &ErrInvalidAppleURL{Reason: "unexpected host"}
		}
		return AppleLink{}, ErrNotAppleURL
	}
	if u.Scheme != "https" {
		return AppleLink{}, &ErrInvalidAppleURL{Reason: "scheme must be https"}
	}
	if u.User != nil {
		return AppleLink{}, &ErrInvalidAppleURL{Reason: "userinfo is not allowed"}
	}
	if port := u.Port(); port != "" {
		return AppleLink{}, &ErrInvalidAppleURL{Reason: "explicit port is not allowed"}
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		return AppleLink{}, &ErrInvalidAppleURL{Reason: "host must not be an IP literal"}
	}

	segments := splitPath(u.Path)
	if len(segments) == 0 {
		return AppleLink{}, &ErrInvalidAppleURL{Reason: "empty path"}
	}
	// Apple URLs are /<storefront>/<kind>/<slug>/<id>. Some share links omit the
	// slug as /<storefront>/<kind>/<id>.
	storefront := strings.ToLower(segments[0])
	if len(storefront) != 2 || !isAlpha(storefront) {
		return AppleLink{}, &ErrInvalidAppleURL{Reason: "missing storefront"}
	}
	if len(segments) < 3 {
		return AppleLink{}, &ErrInvalidAppleURL{Reason: "missing entity segment"}
	}
	kindSeg := strings.ToLower(segments[1])
	last := segments[len(segments)-1]
	if !trackIDPattern.MatchString(last) {
		return AppleLink{}, &ErrInvalidAppleURL{Reason: "missing numeric id"}
	}

	link := AppleLink{Storefront: storefront, Slug: strings.Join(segments[2:len(segments)-1], "/")}
	switch kindSeg {
	case "song":
		link.Kind = LinkTrack
		link.TrackID = last
	case "album":
		link.Kind = LinkAlbum
		link.AlbumID = last
	case "playlist":
		link.Kind = LinkPlaylist
		link.AlbumID = last
	case "artist":
		link.Kind = LinkArtist
		link.AlbumID = last
	default:
		return AppleLink{}, &ErrInvalidAppleURL{Reason: "unknown entity kind " + strconv.Quote(kindSeg)}
	}

	// `?i=` selects a song inside a collection and always takes precedence.
	if i := u.Query().Get("i"); i != "" {
		if !trackIDPattern.MatchString(i) {
			return AppleLink{}, &ErrInvalidAppleURL{Reason: "malformed i parameter"}
		}
		link.TrackID = i
		link.Kind = LinkTrack
	}

	clean := url.URL{
		Scheme: "https",
		Host:   "music.apple.com",
		Path:   "/" + storefront + "/" + kindSeg + "/" + last,
	}
	if link.Kind == LinkTrack && kindSeg != "song" && link.TrackID != "" {
		q := url.Values{}
		q.Set("i", link.TrackID)
		clean.RawQuery = q.Encode()
	}
	link.CleanURL = clean.String()
	return link, nil
}

func splitPath(p string) []string {
	var out []string
	for _, seg := range strings.Split(p, "/") {
		if seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

func isAlpha(s string) bool {
	for _, r := range s {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// FormatSourceExternalID renders the canonical external identifier used in
// source_mappings for an Apple link: `<kind>:<id>` scoped by storefront.
func FormatAppleExternalID(link AppleLink) string {
	switch {
	case link.TrackID != "":
		return "song:" + link.TrackID
	case link.AlbumID != "":
		return "collection:" + link.AlbumID
	default:
		return ""
	}
}

// ValidateISRC checks the 12-character ISRC shape (2 country + 3 registrant + 7
// year/designation). This validates format only — it never implies a recording
// match.
func ValidateISRC(s string) (string, bool) {
	up := strings.ToUpper(strings.TrimSpace(s))
	if len(up) != 12 {
		return "", false
	}
	for i, r := range up {
		switch {
		case i < 2: // country letters
			if r < 'A' || r > 'Z' {
				return "", false
			}
		case i < 5: // registrant alphanumeric
			if !isAlnum(r) {
				return "", false
			}
		default: // year + designation digits
			if r < '0' || r > '9' {
				return "", false
			}
		}
	}
	return up, true
}

func isAlnum(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// QueryKind classifies a free-text search input.
type QueryKind string

const (
	QueryText    QueryKind = "text"
	QueryHashtag QueryKind = "hashtag"
	QueryISRC    QueryKind = "isrc"
	QueryURL     QueryKind = "url"
	QueryID      QueryKind = "id"
)

// Classify detects what the user typed so the search service can pick the right
// resolution path before falling back to FTS.
func Classify(q string) (QueryKind, any) {
	s := strings.TrimSpace(q)
	switch {
	case strings.HasPrefix(s, "#"):
		return QueryHashtag, NormalizeTagSlug(strings.TrimPrefix(s, "#"))
	case strings.HasPrefix(s, "trk_") && len(s) == 30:
		return QueryID, s
	case strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://"):
		if link, err := ParseAppleURL(s); err == nil {
			return QueryURL, link
		}
		return QueryText, s
	}
	if isrc, ok := ValidateISRC(s); ok {
		return QueryISRC, isrc
	}
	return QueryText, s
}

// ErrUnsupportedQuery marks inputs that look structured but are invalid, so the
// API can answer 400 instead of a silent empty result.
var ErrUnsupportedQuery = errors.New("unsupported query")

// Describe renders a link for logs without leaking anything user-specific.
func (l AppleLink) Describe() string {
	return fmt.Sprintf("%s:%s/%s", l.Kind, l.Storefront, l.TrackID+l.AlbumID)
}
