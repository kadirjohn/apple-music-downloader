package amdlengine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/providers"
)

// Importer creates the local catalog identity and rights rows required before
// the existing member/guest admission pipeline can use an Apple track link.
type Importer struct {
	DB         *db.DB
	Client     *Client
	AllowGuest bool
	Now        func() time.Time
}

// NewImporter builds an opt-in importer. AllowGuest is deliberately independent
// from engine enablement so member access never silently becomes public access.
func NewImporter(database *db.DB, client *Client, allowGuest bool) *Importer {
	return &Importer{DB: database, Client: client, AllowGuest: allowGuest,
		Now: func() time.Time { return time.Now().UTC() }}
}

type rowQuery interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (i *Importer) findExisting(ctx context.Context, q rowQuery, externalID, storefront string) (domain.TrackID, error) {
	var trackID domain.TrackID
	err := q.QueryRowContext(ctx, `SELECT track_id FROM source_mappings
		WHERE source_id = 'apple_music' AND source_kind = 'apple_music'
		  AND external_id = ? AND (storefront_scope = '' OR storefront_scope = ?)
		LIMIT 1`, externalID, storefront).Scan(&trackID)
	return trackID, err
}

func (i *Importer) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now().UTC()
}

// backfillArtwork fills only the artwork omitted by older imports. It never
// replaces an operator-visible value or repeats the album/metadata import.
func (i *Importer) backfillArtwork(ctx context.Context, trackID domain.TrackID, externalID, storefront string) error {
	var current string
	if err := i.DB.SQL.QueryRowContext(ctx, `SELECT artwork_url FROM tracks WHERE id = ?`, trackID).Scan(&current); err != nil {
		return err
	}
	if strings.TrimSpace(current) != "" {
		return nil
	}
	_, canonicalURL, err := songURL(providers.SourceRef{ExternalID: externalID, Storefront: storefront})
	if err != nil {
		return err
	}
	lookup, err := i.Client.Lookup(ctx, canonicalURL)
	if err != nil {
		return classifyError(err)
	}
	if lookup.Type != "song" || lookup.ID != strings.TrimPrefix(externalID, "song:") {
		return fmt.Errorf("amdlengine: lookup returned inconsistent song identity")
	}
	if strings.TrimSpace(lookup.ArtworkURL) == "" {
		return nil
	}
	_, err = i.DB.SQL.ExecContext(ctx, `UPDATE tracks SET artwork_url = ?, updated_at = ?
		WHERE id = ? AND artwork_url = ''`, lookup.ArtworkURL, db.ToMS(i.now()), trackID)
	return err
}

// ImportTrack resolves authoritative Apple metadata and atomically creates one
// track, its apple_music source mapping and its explicitly scoped rights policy.
// It implements catalog.RemoteImporter without importing that package.
func (i *Importer) ImportTrack(ctx context.Context, rawURL, storefront, trackID string) (domain.TrackID, error) {
	if i.DB == nil || i.Client == nil {
		return "", providers.ErrNotConfigured
	}
	externalID := "song:" + trackID
	if existing, err := i.findExisting(ctx, i.DB.SQL, externalID, storefront); err == nil {
		if backfillErr := i.backfillArtwork(ctx, existing, externalID, storefront); backfillErr != nil {
			return existing, backfillErr
		}
		return existing, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	// Rebuild a clean canonical URL from the validated identity; slugs are not
	// authoritative and userinfo/ports never reach the engine or the database.
	_, canonicalURL, err := songURL(providers.SourceRef{ExternalID: externalID, Storefront: storefront})
	if err != nil {
		return "", err
	}
	lookup, err := i.Client.Lookup(ctx, canonicalURL)
	if err != nil {
		return "", classifyError(err)
	}
	if lookup.Type != "song" || lookup.ID != trackID || lookup.AlbumID == "" {
		return "", fmt.Errorf("amdlengine: lookup returned inconsistent song identity")
	}
	// Lookup reads in the default account's storefront. Use the same behavior for
	// the album position read instead of assuming the link storefront is served.
	album, err := i.Client.Album(ctx, lookup.AlbumID, "")
	if err != nil {
		return "", classifyError(err)
	}
	var position *AlbumTrack
	for idx := range album.Tracks {
		if album.Tracks[idx].ID == trackID {
			position = &album.Tracks[idx]
			break
		}
	}
	if position == nil {
		return "", fmt.Errorf("amdlengine: song is absent from its album catalog response")
	}

	revision := "v1:" + lookup.AlbumID + ":" + trackID + ":" + lookup.ReleaseDate
	now := i.now()
	var importedID domain.TrackID
	created := false
	// WriteTx, not Tx: the existence check below reads before the inserts write.
	// Concurrent first imports of one song would otherwise all read inside a
	// deferred transaction and every loser's write upgrade would fail with
	// SQLITE_BUSY instead of waiting and finding the winner's row.
	err = i.DB.WriteTx(ctx, func(tx *sql.Tx) error {
		if existing, findErr := i.findExisting(ctx, tx, externalID, storefront); findErr == nil {
			importedID = existing
			return nil
		} else if !errors.Is(findErr, sql.ErrNoRows) {
			return findErr
		}
		importedID = domain.TrackID(ids.New(ids.Track))
		created = true
		if err := db.CreateTrack(ctx, tx, domain.Track{
			ID: importedID, Title: lookup.Title, Artist: lookup.ArtistName, Album: lookup.AlbumName,
			ArtworkURL: lookup.ArtworkURL, ReleaseDate: lookup.ReleaseDate, DiscNumber: position.DiscNumber,
			TrackNumber: position.TrackNumber, DurationMS: lookup.DurationMS,
			// ISRC is omitted unless Apple supplies it; it is never inferred.
			Status: "active",
		}); err != nil {
			return err
		}
		mappingID := domain.SourceMappingID(ids.New(ids.SourceMapping))
		if _, err := tx.ExecContext(ctx, `INSERT INTO source_mappings
			(id, track_id, source_id, source_kind, external_id, storefront_scope,
			 canonical_url, source_revision, metadata_checked_at, created_at)
			VALUES (?, ?, 'apple_music', 'apple_music', ?, ?, ?, ?, ?, ?)`,
			mappingID, importedID, externalID, storefront, canonicalURL, revision,
			db.ToMS(now), db.ToMS(now)); err != nil {
			return err
		}
		policyID := domain.RightsPolicyID(ids.New(ids.RightsPolicy))
		guest := 0
		if i.AllowGuest {
			guest = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rights_policies
			(id, scope_key, version, status, source_authorization_ref,
			 distribution_authorization_ref, allowed_web, allowed_telegram,
			 allow_remote_retention, allow_local_library_retention, allow_guest_download,
			 reviewed_by, reviewed_at, created_at)
			VALUES (?, ?, 1, 'approved', 'operator-amdl-engine', 'operator-configured',
			 1, 0, 0, 0, ?, 'amdlengine-import', ?, ?)`,
			policyID, "apple_music:"+storefront+":"+externalID, guest, db.ToMS(now), db.ToMS(now)); err != nil {
			return err
		}
		return db.UpsertTrackRights(ctx, tx, db.TrackRights{
			TrackID: importedID, PolicyID: policyID, ApprovedSourceMapping: mappingID,
		})
	})
	if err != nil {
		return "", err
	}
	if !created {
		if backfillErr := i.backfillArtwork(ctx, importedID, externalID, storefront); backfillErr != nil {
			return importedID, backfillErr
		}
	}
	return importedID, nil
}
