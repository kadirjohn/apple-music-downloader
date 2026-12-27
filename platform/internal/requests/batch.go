package requests

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// BatchMaxDefault bounds an explicit selection when the user has no override.
const BatchMaxDefault = 25

// BatchRequest is the validated input for a batch admission.
type BatchRequest struct {
	UserID          domain.UserID
	Principal       *rbac.Principal
	Title           string
	TrackIDs        []domain.TrackID
	ProfileID       domain.ProfileID
	Preference      domain.DeliveryPreference
	FallbackAllowed bool
}

// CreateBatch admits each selected track as its own request, attached to one batch
// aggregate. Tracks are admitted sequentially through the same dedup path, so two
// identical tracks in one batch join the same job. A partial failure does not abort
// the batch: the successful requests stand and the failed ones are reported.
type BatchFailure struct {
	TrackID domain.TrackID
	Code    string
	Message string
}

// BatchResult pairs an admission outcome with failures.
type BatchResult struct {
	BatchID  domain.BatchID
	Outcomes []Outcome
	Failures []BatchFailure
}

// CreateBatch runs a bounded batch admission.
func (s *Service) CreateBatch(ctx context.Context, in BatchRequest) (BatchResult, error) {
	if in.Principal == nil {
		return BatchResult{}, ErrNotOwner
	}
	if len(in.TrackIDs) == 0 {
		return BatchResult{}, fmt.Errorf("%w: empty selection", ErrBatchTooLarge)
	}
	limits, err := s.limitsForUser(ctx, in.UserID)
	if err != nil {
		return BatchResult{}, err
	}
	max := limits.MaxBatchTracks
	if max <= 0 {
		max = BatchMaxDefault
	}
	if len(in.TrackIDs) > max {
		return BatchResult{}, fmt.Errorf("%w: %d > %d", ErrBatchTooLarge, len(in.TrackIDs), max)
	}
	batchID := domain.BatchID(ids.New(ids.Batch))
	title := in.Title
	if title == "" {
		title = "Seçilen parçalar"
	}
	if err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		return db.InsertBatch(ctx, tx, domain.Batch{ID: batchID, UserID: in.UserID, Title: title, TotalTracks: len(in.TrackIDs)})
	}); err != nil {
		return BatchResult{}, err
	}

	res := BatchResult{BatchID: batchID}
	for i, trackID := range in.TrackIDs {
		out, err := s.Create(ctx, AdmissionRequest{
			UserID: in.UserID, Principal: in.Principal, TrackID: trackID,
			ProfileID: in.ProfileID, Preference: in.Preference,
			FallbackAllowed: in.FallbackAllowed, BatchID: batchID, SequenceNumber: int64(i),
		})
		if err != nil {
			code, _ := ResolveError(err)
			res.Failures = append(res.Failures, BatchFailure{TrackID: trackID, Code: code})
			continue
		}
		res.Outcomes = append(res.Outcomes, out)
		// Link the request into the batch after admission committed.
		_ = s.DB.Tx(ctx, func(tx *sql.Tx) error {
			return db.InsertBatchItem(ctx, tx, batchID, out.Request.ID, int64(i))
		})
	}
	return res, nil
}

func (s *Service) limitsForUser(ctx context.Context, userID domain.UserID) (domain.UserLimits, error) {
	return s.DB.LimitsForUser(ctx, userID, s.Defaults)
}
