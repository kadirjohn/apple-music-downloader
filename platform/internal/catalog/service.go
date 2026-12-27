package catalog

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// ErrUnmapped marks a source link with no approved local mapping.
var ErrUnmapped = errors.New("catalog: source is not mapped to a managed track")

// Availability describes whether a track can be delivered right now.
type Availability string

const (
	AvailReady            Availability = "ready"
	AvailNeedsAcquisition Availability = "needs_acquisition"
	AvailNeedsReview      Availability = "needs_review"
	AvailUnavailable      Availability = "unavailable"
)

// ProfileAvailability is one profile's state for a track.
type ProfileAvailability struct {
	ProfileID    domain.ProfileID `json:"profile_id"`
	DisplayName  string           `json:"display_name"`
	Availability Availability     `json:"availability"`
	// Modes lists delivery modes currently usable for this profile.
	Modes []domain.DeliveryMode `json:"delivery_modes"`
	// RealCodec/Container/Size expose measured media facts, empty when unknown.
	RealCodec     string `json:"actual_codec,omitempty"`
	RealContainer string `json:"actual_container,omitempty"`
	Bytes         int64  `json:"bytes,omitempty"`
}

// SearchResult is one row of the search response.
type SearchResult struct {
	TrackID      domain.TrackID        `json:"track_id"`
	Title        string                `json:"title"`
	Artist       string                `json:"artist"`
	Album        string                `json:"album,omitempty"`
	ArtworkURL   string                `json:"artwork_url,omitempty"`
	DurationMS   int64                 `json:"duration_ms,omitempty"`
	Tags         []string              `json:"tags"`
	Profiles     []ProfileAvailability `json:"available_profiles"`
	SourceMapped bool                  `json:"source_mapped"`
}

// TrackDetail is the track page payload.
type TrackDetail struct {
	SearchResult
	ISRC        string `json:"isrc,omitempty"`
	ReleaseDate string `json:"release_date,omitempty"`
	DiscNumber  int    `json:"disc_number,omitempty"`
	TrackNumber int    `json:"track_number,omitempty"`
	// PermittedModes is the intersection of admin preset, account and rights.
	PermittedModes  []domain.DeliveryMode `json:"permitted_modes"`
	FallbackAllowed bool                  `json:"fallback_allowed"`
}

// RemoteImporter resolves an Apple track link through the operator-configured
// engine and creates its local catalog, source and rights rows. It is nil unless
// the operator explicitly enables the engine integration.
type RemoteImporter interface {
	ImportTrack(ctx context.Context, rawURL, storefront, trackID string) (domain.TrackID, error)
}

// Service answers catalog queries. Local identity lookups stay local; only an
// explicit engine integration may import a previously unmapped Apple track link.
type Service struct {
	DB  *db.DB
	Now func() time.Time
	// LibraryEnabled reports whether the process can serve the persistent local
	// library. It is wired from the runtime configuration, not the database.
	LibraryEnabled func() bool
	Importer       RemoteImporter
}

// LibraryAvailable reports whether local-library retention can actually be served.
func (s *Service) LibraryAvailable() bool {
	return s.LibraryEnabled != nil && s.LibraryEnabled()
}

// NewService builds a catalog service.
func NewService(d *db.DB) *Service {
	return &Service{DB: d, Now: func() time.Time { return time.Now().UTC() }}
}

// Search runs identifier/hashtag/ISRC/FTS resolution in the documented order.
func (s *Service) Search(ctx context.Context, query string, limit int) ([]SearchResult, QueryKind, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	kind, payload := Classify(query)
	switch kind {
	case QueryID:
		id := domain.TrackID(payload.(string))
		return s.byIDsWithin(ctx, []domain.TrackID{id}, limit, kind)
	case QueryHashtag:
		id, err := s.DB.TrackIDByTagSlug(ctx, payload.(string))
		if errors.Is(err, db.ErrNotFound) {
			return nil, kind, nil
		}
		if err != nil {
			return nil, kind, err
		}
		return s.byIDsWithin(ctx, []domain.TrackID{id}, limit, kind)
	case QueryISRC:
		ids, err := s.tracksByISRC(ctx, payload.(string), limit)
		if err != nil {
			return nil, kind, err
		}
		return s.byIDsWithin(ctx, ids, limit, kind)
	case QueryURL:
		link := payload.(AppleLink)
		id, err := s.trackForLink(ctx, link)
		if errors.Is(err, db.ErrNotFound) {
			return nil, kind, nil
		}
		if err != nil {
			return nil, kind, err
		}
		return s.byIDsWithin(ctx, []domain.TrackID{id}, limit, kind)
	default:
		text := strings.TrimSpace(query)
		if text == "" {
			return nil, kind, nil
		}
		ids, err := s.fts(ctx, text, limit)
		if err != nil {
			return nil, kind, err
		}
		return s.byIDsWithin(ctx, ids, limit, kind)
	}
}

func (s *Service) tracksByISRC(ctx context.Context, isrc string, limit int) ([]domain.TrackID, error) {
	rows, err := s.DB.SQL.QueryContext(ctx, `SELECT id FROM tracks WHERE isrc = ? LIMIT ?`, isrc, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.TrackID
	for rows.Next() {
		var id domain.TrackID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// trackForLink resolves an Apple link to a managed track through source mappings.
func (s *Service) trackForLink(ctx context.Context, link AppleLink) (domain.TrackID, error) {
	external := FormatAppleExternalID(link)
	m, err := s.DB.SourceMappingByExternal(ctx, "apple_music", "apple_music", external, link.Storefront)
	if err == nil {
		s.backfillArtwork(ctx, link, m.TrackID)
		return m.TrackID, nil
	}
	if !errors.Is(err, db.ErrNotFound) || s.Importer == nil || link.TrackID == "" {
		return "", err
	}
	if _, importErr := s.Importer.ImportTrack(ctx, link.CleanURL, link.Storefront, link.TrackID); importErr != nil {
		return "", importErr
	}
	m, err = s.DB.SourceMappingByExternal(ctx, "apple_music", "apple_music", external, link.Storefront)
	if err != nil {
		return "", err
	}
	return m.TrackID, nil
}

// backfillArtwork is deliberately best-effort: an older import remains searchable
// and downloadable when Apple or the engine is temporarily unavailable.
func (s *Service) backfillArtwork(ctx context.Context, link AppleLink, trackID domain.TrackID) {
	if s.Importer == nil || link.TrackID == "" {
		return
	}
	track, err := s.DB.TrackByID(ctx, trackID)
	if err != nil || strings.TrimSpace(track.ArtworkURL) != "" {
		return
	}
	_, _ = s.Importer.ImportTrack(ctx, link.CleanURL, link.Storefront, link.TrackID)
}

// fts runs a safe FTS5 prefix query. User terms are quoted so no FTS operator can be
// injected; each term becomes a prefix match.
func (s *Service) fts(ctx context.Context, text string, limit int) ([]domain.TrackID, error) {
	terms := strings.Fields(NormalizeKey(text))
	if len(terms) == 0 {
		return nil, nil
	}
	if len(terms) > 8 {
		terms = terms[:8]
	}
	quoted := make([]string, 0, len(terms))
	for _, t := range terms {
		t = strings.ReplaceAll(t, `"`, "")
		if t == "" {
			continue
		}
		quoted = append(quoted, `"`+t+`"*`)
	}
	if len(quoted) == 0 {
		return nil, nil
	}
	match := strings.Join(quoted, " ")
	rows, err := s.DB.SQL.QueryContext(ctx, `
		SELECT t.id FROM tracks_fts f JOIN tracks t ON t.rowid = f.rowid
		WHERE tracks_fts MATCH ?
		ORDER BY bm25(tracks_fts, 10.0, 8.0, 3.0)
		LIMIT ?`, match, limit)
	if err != nil {
		// An unmatchable malformed query is an empty result, not a server error.
		return nil, nil
	}
	defer rows.Close()
	var out []domain.TrackID
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, domain.TrackID(id))
	}
	return out, rows.Err()
}

// byIDsWithin wraps byIDs with the query kind for the API response.
func (s *Service) byIDsWithin(ctx context.Context, ids []domain.TrackID, limit int, kind QueryKind) ([]SearchResult, QueryKind, error) {
	res, err := s.byIDs(ctx, ids, limit)
	return res, kind, err
}

func (s *Service) byIDs(ctx context.Context, ids []domain.TrackID, limit int) ([]SearchResult, error) {
	if len(ids) == 0 {
		return []SearchResult{}, nil
	}
	if len(ids) > limit {
		ids = ids[:limit]
	}
	tracks, err := s.DB.TracksByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]SearchResult, 0, len(ids))
	for _, id := range ids {
		t, ok := tracks[id]
		if !ok {
			continue
		}
		res, err := s.buildResult(ctx, t)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, nil
}

func (s *Service) buildResult(ctx context.Context, t domain.Track) (SearchResult, error) {
	res := SearchResult{TrackID: t.ID, Title: t.Title, Artist: t.Artist, Album: t.Album,
		DurationMS: t.DurationMS, Tags: []string{}}
	if strings.TrimSpace(t.ArtworkURL) != "" {
		res.ArtworkURL = "/api/platform/v1/catalog/tracks/" + url.PathEscape(string(t.ID)) + "/artwork"
	}
	tags, err := s.DB.TagsForTrack(ctx, t.ID)
	if err != nil {
		return res, err
	}
	for _, tag := range tags {
		res.Tags = append(res.Tags, "#"+tag.Slug)
	}
	rights, err := s.DB.RightsForTrack(ctx, t.ID)
	if err == nil {
		res.SourceMapped = true
		mapping, mapErr := s.DB.SourceMappingByID(ctx, rights.ApprovedSourceMapping)
		if mapErr != nil {
			return res, mapErr
		}
		res.Profiles, err = s.profileAvailability(ctx, t.ID, rights.PolicyID, mapping.SourceID)
		if err != nil {
			return res, err
		}
	} else if !errors.Is(err, db.ErrNotFound) {
		return res, err
	}
	if res.Profiles == nil {
		res.Profiles = []ProfileAvailability{}
	}
	return res, nil
}

func (s *Service) profileAvailability(ctx context.Context, trackID domain.TrackID, policyID domain.RightsPolicyID, sourceID string) ([]ProfileAvailability, error) {
	policy, err := s.DB.RightsPolicyByID(ctx, policyID)
	if err != nil {
		return nil, err
	}
	profiles, err := s.DB.ListEnabledProfilesForSource(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	out := make([]ProfileAvailability, 0, len(profiles))
	for _, p := range profiles {
		pa := ProfileAvailability{ProfileID: p.ID, DisplayName: p.DisplayName, Modes: []domain.DeliveryMode{}}
		// The newest asset for this track+profile decides availability.
		asset, err := s.DB.LatestAssetFor(ctx, trackID, p.ID)
		switch {
		case err == nil:
			if asset.State == domain.AssetReady {
				pa.Availability = AvailReady
			} else if asset.State == domain.AssetUnavailable || asset.State == domain.AssetRevoked {
				pa.Availability = AvailUnavailable
			} else {
				pa.Availability = AvailNeedsAcquisition
			}
			pa.RealCodec, pa.RealContainer = asset.ActualCodec, asset.Container
			if asset.Bytes > 0 {
				pa.Bytes = asset.Bytes
			}
			if asset.State == domain.AssetReady && CheckPolicyReady(policy, s.Now()) {
				pa.Modes = s.platformModes(modesFor(policy))
			}
		case errors.Is(err, db.ErrNotFound):
			if CheckPolicyReady(policy, s.Now()) {
				pa.Availability = AvailNeedsAcquisition
			} else {
				pa.Availability = AvailNeedsReview
			}
		default:
			return nil, err
		}
		if pa.Availability == "" {
			pa.Availability = AvailNeedsReview
		}
		out = append(out, pa)
	}
	return out, nil
}

// CheckPolicyReady reports whether a policy currently permits delivery.
func CheckPolicyReady(p domain.RightsPolicy, now time.Time) bool {
	if p.Status != domain.RightsApproved {
		return false
	}
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return false
	}
	return true
}

// modesFor lists the delivery modes a rights policy permits. The caller narrows the
// result to what the running platform can actually deliver, so the catalog never
// advertises a capability the operator has not enabled.
func modesFor(p domain.RightsPolicy) []domain.DeliveryMode {
	out := []domain.DeliveryMode{}
	if p.AllowedTelegram {
		out = append(out, domain.ModeTelegramNative)
	}
	if p.AllowedWeb {
		out = append(out, domain.ModeLocalEphemeral)
	}
	if p.AllowedWeb && p.AllowLocalLibraryRetention {
		out = append(out, domain.ModeLocalLibrary)
	}
	if p.AllowedWeb && p.AllowRemoteRetention {
		out = append(out, domain.ModeWebRemote)
	}
	return out
}

// platformModes drops retention modes when the running platform cannot honour them:
// without a library directory an offered "local library" choice is a promise the
// worker can only break.
func (s *Service) platformModes(modes []domain.DeliveryMode) []domain.DeliveryMode {
	if s.LibraryAvailable() {
		return modes
	}
	out := make([]domain.DeliveryMode, 0, len(modes))
	for _, m := range modes {
		if m != domain.ModeLocalLibrary {
			out = append(out, m)
		}
	}
	return out
}

// Detail returns the full track page for a track id.
func (s *Service) Detail(ctx context.Context, id domain.TrackID) (TrackDetail, error) {
	t, err := s.DB.TrackByID(ctx, id)
	if err != nil {
		return TrackDetail{}, err
	}
	res, err := s.buildResult(ctx, t)
	if err != nil {
		return TrackDetail{}, err
	}
	return TrackDetail{SearchResult: res, ISRC: t.ISRC, ReleaseDate: t.ReleaseDate,
		DiscNumber: t.DiscNumber, TrackNumber: t.TrackNumber,
		PermittedModes: mergeModes(res.Profiles), FallbackAllowed: true}, nil
}

func mergeModes(ps []ProfileAvailability) []domain.DeliveryMode {
	seen := map[domain.DeliveryMode]bool{}
	out := []domain.DeliveryMode{}
	for _, p := range ps {
		for _, m := range p.Modes {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}

// Resolve maps a pasted link or id to a track without network access.
type ResolveResult struct {
	Kind       QueryKind       `json:"kind"`
	TrackID    *domain.TrackID `json:"track_id,omitempty"`
	Unmapped   bool            `json:"unmapped,omitempty"`
	Storefront string          `json:"storefront,omitempty"`
	Message    string          `json:"message,omitempty"`
}

// Resolve classifies and resolves a user-supplied identifier.
func (s *Service) Resolve(ctx context.Context, input string) (ResolveResult, error) {
	kind, payload := Classify(input)
	res := ResolveResult{Kind: kind}
	switch kind {
	case QueryURL:
		link := payload.(AppleLink)
		res.Storefront = link.Storefront
		id, err := s.trackForLink(ctx, link)
		if errors.Is(err, db.ErrNotFound) {
			res.Unmapped = true
			res.Message = "Bu bağlantı yönetilen bir kayda eşlenmemiş; yönetici incelemesi gerekiyor."
			return res, nil
		}
		if err != nil {
			return res, err
		}
		res.TrackID = &id
		return res, nil
	case QueryID:
		id := domain.TrackID(payload.(string))
		if _, err := s.DB.TrackByID(ctx, id); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				res.Unmapped = true
				return res, nil
			}
			return res, err
		}
		res.TrackID = &id
		return res, nil
	case QueryHashtag:
		id, err := s.DB.TrackIDByTagSlug(ctx, payload.(string))
		if errors.Is(err, db.ErrNotFound) {
			res.Unmapped = true
			return res, nil
		}
		if err != nil {
			return res, err
		}
		res.TrackID = &id
		return res, nil
	default:
		return res, nil
	}
}

// EnsureSearchIndexed documents an invariant rather than doing work: the FTS index is
// maintained by SQLite triggers on `tracks` (migration 001), so any insert or update
// of title/artist/album is indexed inside the same transaction automatically. It
// exists so call sites state the intent and so this fact has one authoritative home.
func EnsureSearchIndexed(ctx context.Context, tx *sql.Tx, trackID domain.TrackID) error {
	return nil
}
