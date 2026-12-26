package guest

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// Eligibility failures. Each maps to one user-facing sentence in the API layer; a
// visitor never sees the code itself, and an ineligible track is simply absent from
// search rather than annotated.
var (
	ErrTrackInactive     = errors.New("guest: track is not active")
	ErrRightsDenied      = errors.New("guest: rights policy does not permit guest delivery")
	ErrPolicyExpired     = errors.New("guest: rights policy expired")
	ErrProfileDisabled   = errors.New("guest: quality profile is disabled")
	ErrNoApprovedSource  = errors.New("guest: no approved media source")
	ErrSourceNotServable = errors.New("guest: the approved source cannot serve a guest")
)

// CheckTrack is the single eligibility decision. It runs at search time, at admission,
// before any provider call, when a grant is minted and again on every GET/HEAD.
//
// One function, called from every gate, is the point: five subtly different inline
// checks are how "search hid it but the API still served it" happens.
func (s *Store) CheckTrack(ctx context.Context, c TrackCandidate, now time.Time) error {
	if c.Status != "" && c.Status != "active" {
		return ErrTrackInactive
	}
	if !c.Eligible || c.Reason != "" {
		return reasonError(c.Reason)
	}
	_ = now
	return nil
}

func reasonError(reason string) error {
	switch reason {
	case "inactive":
		return ErrTrackInactive
	case "rights":
		return ErrRightsDenied
	case "expired":
		return ErrPolicyExpired
	case "profile":
		return ErrProfileDisabled
	case "unmapped":
		return ErrNoApprovedSource
	case "source":
		return ErrSourceNotServable
	default:
		return ErrRightsDenied
	}
}

// PublicDTO is the complete set of fields a visitor may see about a track. Anything not
// listed here — internal ids, hashes, provider names, storage paths, bot targets — is
// deliberately absent rather than filtered out later, so a new column cannot leak by
// default.
type PublicDTO struct {
	TrackID    domain.TrackID  `json:"track_id"`
	Title      string          `json:"title"`
	Artist     string          `json:"artist"`
	Album      string          `json:"album,omitempty"`
	ArtworkURL string          `json:"artwork_url,omitempty"`
	DurationMS int64           `json:"duration_ms,omitempty"`
	Profiles   []PublicProfile `json:"profiles"`
	// Revision is the opaque local-copy key: the browser stores files against
	// track+profile+revision so a re-prepared file is never mistaken for an old one.
	Revision string `json:"revision"`
}

// PublicProfile is one selectable quality.
type PublicProfile struct {
	ProfileID   domain.ProfileID `json:"profile_id"`
	DisplayName string           `json:"display_name"`
	Format      string           `json:"format,omitempty"`
	Bytes       int64            `json:"bytes,omitempty"`
	Ready       bool             `json:"ready"`
}

// ToPublic renders a candidate as the visitor-visible DTO.
func ToPublic(c TrackCandidate) PublicDTO {
	out := PublicDTO{
		TrackID: c.TrackID, Title: c.Title, Artist: c.Artist, Album: c.Album,
		DurationMS: c.DurationMS, Revision: c.Revision, Profiles: []PublicProfile{},
	}
	if c.HasArtwork {
		out.ArtworkURL = "/api/platform/v1/guest/tracks/" + url.PathEscape(string(c.TrackID)) + "/artwork"
	}
	if c.ProfileID != "" {
		out.Profiles = append(out.Profiles, PublicProfile{
			ProfileID: c.ProfileID, DisplayName: c.ProfileName, Format: formatLabel(c.RealContainer),
			Bytes: c.Bytes, Ready: c.AssetState == string(domain.AssetReady),
		})
	}
	return out
}

// formatLabel turns a container code into the word printed on a result row.
func formatLabel(container string) string {
	switch container {
	case "wav":
		return "WAV"
	case "flac":
		return "FLAC"
	case "m4a", "mp4":
		return "AAC"
	case "mp3":
		return "MP3"
	case "ogg":
		return "OGG"
	}
	return ""
}
