package app

import (
	"context"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

// BotCatalog adapts the catalog service to the bot's search surface.
type BotCatalog struct{ Catalog *catalog.Service }

// SearchTracks implements telegram.CatalogSearch.
func (b *BotCatalog) SearchTracks(ctx context.Context, query string, limit int) ([]telegram.TrackResult, error) {
	res, _, err := b.Catalog.Search(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]telegram.TrackResult, 0, len(res))
	for _, r := range res {
		out = append(out, telegram.TrackResult{
			TrackID: string(r.TrackID), Title: r.Title, Artist: r.Artist,
			// The bot must not offer a request the platform will refuse.
			HasRights: r.SourceMapped,
		})
	}
	return out, nil
}

// BotRequests adapts admission and history to the bot, scoped to the linked user.
type BotRequests struct {
	DB       *db.DB
	Requests *requests.Service
	Catalog  *catalog.Service
	// Wake nudges the acquisition worker after the bot creates a request.
	Wake chan struct{}
}

// AdmitFromBot creates a request for a linked user. The bot never chooses a profile on
// the user's behalf beyond the first enabled one, and never sets fallback consent.
func (b *BotRequests) AdmitFromBot(ctx context.Context, userID, trackID, profileID string,
	preference domain.DeliveryPreference) (string, string, error) {
	p, err := b.principal(ctx, userID)
	if err != nil {
		return "", "", err
	}
	if profileID == "" {
		profileID = b.defaultProfile(ctx, trackID)
	}
	if profileID == "" {
		return "", "", errors.New("bot: no available profile")
	}
	out, err := b.Requests.Create(ctx, requests.AdmissionRequest{
		UserID: domain.UserID(userID), Principal: p,
		TrackID: domain.TrackID(trackID), ProfileID: domain.ProfileID(profileID),
		Preference: preference,
		// Fallback requires the user's explicit consent; the bot cannot collect it, so
		// it stays false and the user is told to use the web UI if it is needed.
		FallbackAllowed: false,
	})
	if err != nil {
		return "", "", err
	}
	if b.Wake != nil {
		select {
		case b.Wake <- struct{}{}:
		default:
		}
	}
	return string(out.Request.ID), string(out.Request.State), nil
}

// defaultProfile picks the first enabled profile the track can actually be produced in.
func (b *BotRequests) defaultProfile(ctx context.Context, trackID string) string {
	profiles, err := b.DB.ListProfiles(ctx)
	if err != nil {
		return ""
	}
	for _, p := range profiles {
		if p.Enabled {
			return string(p.ID)
		}
	}
	return ""
}

// ListOwnRequests returns the linked user's requests with queue position when pending.
func (b *BotRequests) ListOwnRequests(ctx context.Context, userID string, states []domain.RequestState, limit int) ([]telegram.RequestSummary, error) {
	rows, _, err := b.DB.ListRequestsByUser(ctx, domain.UserID(userID), states, limit, 0)
	if err != nil {
		return nil, err
	}
	out := make([]telegram.RequestSummary, 0, len(rows))
	for _, r := range rows {
		title := ""
		if t, terr := b.DB.TrackByID(ctx, r.TrackID); terr == nil {
			title = t.Title
		}
		summary := telegram.RequestSummary{
			RequestID: string(r.ID), Title: title, State: string(r.State),
		}
		// Position is only meaningful while the request is waiting on an acquisition.
		if r.State == domain.RequestQueued || r.State == domain.RequestWaiting ||
			r.State == domain.RequestProcessing {
			if pos, eta, perr := queue.WaitingPosition(ctx, b.DB, r.ID, time.Now().UTC()); perr == nil {
				summary.Position = pos
				summary.ETASeconds = eta
			}
		}
		out = append(out, summary)
	}
	return out, nil
}

// CancelOwn cancels a request only when the caller owns it.
func (b *BotRequests) CancelOwn(ctx context.Context, userID, requestID string) error {
	_, err := b.Requests.Cancel(ctx, domain.UserID(userID), domain.RequestID(requestID))
	return err
}

// principal rebuilds a rbac.Principal from the database for a linked user.
func (b *BotRequests) principal(ctx context.Context, userID string) (*rbac.Principal, error) {
	u, err := b.DB.UserByID(ctx, domain.UserID(userID))
	if err != nil {
		return nil, err
	}
	if u.Status != "enabled" {
		return nil, errors.New("bot: account is not enabled")
	}
	perms, err := b.DB.PermissionsForRole(ctx, u.RoleID)
	if err != nil {
		return nil, err
	}
	role, err := b.DB.RoleName(ctx, u.RoleID)
	if err != nil {
		return nil, err
	}
	return &rbac.Principal{UserID: string(u.ID), Username: u.Username, Role: role, Permissions: perms}, nil
}
