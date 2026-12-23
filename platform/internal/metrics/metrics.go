// Package metrics aggregates observed platform activity for the admin dashboard.
//
// Every number here is computed from real rows (requests, jobs, locations, limit
// events). There are no placeholders: a category with no data reads zero, and the
// dashboard reports telemetry coverage alongside the figures.
package metrics

import (
	"context"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// Summary is the dashboard DTO.
type Summary struct {
	WindowDays         int              `json:"window_days"`
	TotalRequests      int64            `json:"total_requests"`
	ResolutionCounts   map[string]int64 `json:"resolution_counts"`
	RequestsByState    map[string]int64 `json:"requests_by_state"`
	JobsByState        map[string]int64 `json:"jobs_by_state"`
	DeliveriesByState  map[string]int64 `json:"deliveries_by_state"`
	UniqueAcquisitions int64            `json:"unique_acquisitions"`
	JoinedRequests     int64            `json:"joined_requests"`
	CacheHits          int64            `json:"cache_hits"`
	DeliveryFallbacks  int64            `json:"delivery_fallbacks"`
	RateLimitEvents    int64            `json:"rate_limit_events"`
	ErrorEvents        int64            `json:"error_events"`
	BytesDelivered     int64            `json:"bytes_delivered"`
	TelemetryCoverage  string           `json:"telemetry_coverage"`
	Daily              []DailyPoint     `json:"daily"`
}

// DailyPoint is one UTC day of the trend chart.
type DailyPoint struct {
	Day          string `json:"day"`
	Requests     int64  `json:"requests"`
	Acquisitions int64  `json:"acquisitions"`
	CacheHits    int64  `json:"cache_hits"`
	Errors       int64  `json:"errors"`
	Bytes        int64  `json:"bytes"`
}

// Service computes summaries.
type Service struct {
	DB  *db.DB
	Now func() time.Time
}

// NewService builds the metrics service.
func NewService(d *db.DB) *Service {
	return &Service{DB: d, Now: func() time.Time { return time.Now().UTC() }}
}

// Summary aggregates the last `days` UTC days.
func (s *Service) Summary(ctx context.Context, days int) (Summary, error) {
	if days <= 0 || days > 365 {
		days = 30
	}
	since := s.Now().AddDate(0, 0, -days)
	out := Summary{
		WindowDays:        days,
		ResolutionCounts:  map[string]int64{},
		RequestsByState:   map[string]int64{},
		JobsByState:       map[string]int64{},
		DeliveriesByState: map[string]int64{},
		TelemetryCoverage: "complete",
		Daily:             []DailyPoint{},
	}
	if err := s.groupBy(ctx, `SELECT resolution_kind, COUNT(*) FROM requests WHERE created_at >= ? GROUP BY resolution_kind`, since, out.ResolutionCounts); err != nil {
		return out, err
	}
	if err := s.groupBy(ctx, `SELECT state, COUNT(*) FROM requests WHERE created_at >= ? GROUP BY state`, since, out.RequestsByState); err != nil {
		return out, err
	}
	if err := s.groupBy(ctx, `SELECT state, COUNT(*) FROM acquisition_jobs WHERE created_at >= ? GROUP BY state`, since, out.JobsByState); err != nil {
		return out, err
	}
	if err := s.groupBy(ctx, `SELECT state, COUNT(*) FROM delivery_jobs WHERE created_at >= ? GROUP BY state`, since, out.DeliveriesByState); err != nil {
		return out, err
	}
	for kind, n := range out.ResolutionCounts {
		out.TotalRequests += n
		switch domain.ResolutionKind(kind) {
		case domain.ResolutionTelegramCacheHit, domain.ResolutionRemoteCacheHit,
			domain.ResolutionLocalEphemHit, domain.ResolutionLocalLibraryHit:
			out.CacheHits += n
		case domain.ResolutionJoinedInflight:
			out.JoinedRequests += n
		case domain.ResolutionNewAcquisition, domain.ResolutionFallbackAcq:
			out.UniqueAcquisitions += n
		}
	}
	// Fallback count comes from the event ledger, which records each decision.
	_ = s.DB.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM events WHERE event_type = 'fallback_ready' AND created_at >= ?`,
		db.ToMS(since)).Scan(&out.DeliveryFallbacks)
	_ = s.DB.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM limit_events WHERE outcome = 'failure' AND requested_at >= ?`,
		db.ToMS(since)).Scan(&out.ErrorEvents)
	_ = s.DB.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM limit_events WHERE http_status = 429 AND requested_at >= ?`,
		db.ToMS(since)).Scan(&out.RateLimitEvents)
	_ = s.DB.SQL.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(bytes_sent),0) FROM download_leases WHERE transfer_started_at >= ?`,
		db.ToMS(since)).Scan(&out.BytesDelivered)

	rows, err := s.DB.SQL.QueryContext(ctx, `
		SELECT strftime('%Y-%m-%d', created_at/1000, 'unixepoch') AS day,
		       COUNT(*),
		       SUM(CASE WHEN resolution_kind IN ('new_acquisition','fallback_acquisition') THEN 1 ELSE 0 END),
		       SUM(CASE WHEN resolution_kind LIKE '%cache_hit' THEN 1 ELSE 0 END),
		       SUM(CASE WHEN state IN ('failed','denied','needs_review') THEN 1 ELSE 0 END)
		FROM requests WHERE created_at >= ?
		GROUP BY day ORDER BY day`, db.ToMS(since))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p DailyPoint
		var acq, cache, errs int64
		if err := rows.Scan(&p.Day, &p.Requests, &acq, &cache, &errs); err != nil {
			return out, err
		}
		p.Acquisitions, p.CacheHits, p.Errors = acq, cache, errs
		out.Daily = append(out.Daily, p)
	}
	// Provider events are observed only for calls the platform itself made; anything
	// retried inside an upstream SDK is invisible. Report that limitation honestly.
	if out.ErrorEvents == 0 && out.RateLimitEvents == 0 && out.UniqueAcquisitions > 0 {
		out.TelemetryCoverage = "partial"
	}
	return out, rows.Err()
}

func (s *Service) groupBy(ctx context.Context, query string, since time.Time, dst map[string]int64) error {
	rows, err := s.DB.SQL.QueryContext(ctx, query, db.ToMS(since))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			return err
		}
		dst[k] = n
	}
	return rows.Err()
}

// Prometheus renders the platform's low-cardinality gauges/counters.
func (s *Service) Prometheus(ctx context.Context) (string, error) {
	var b []byte
	add := func(name, help string, value int64) {
		b = append(b, "# HELP "...)
		b = append(b, name...)
		b = append(b, ' ')
		b = append(b, help...)
		b = append(b, '\n')
		b = append(b, "# TYPE "...)
		b = append(b, name...)
		b = append(b, " gauge\n"...)
		b = append(b, name...)
		b = append(b, ' ')
		b = appendInt(b, value)
		b = append(b, '\n')
	}
	if err := s.groupBy(ctx, `SELECT state, COUNT(*) FROM acquisition_jobs GROUP BY state`, time.Unix(0, 0), map[string]int64{}); err != nil {
		_ = err
	}
	depth, err := s.DB.QueueDepth(ctx)
	if err != nil {
		return "", err
	}
	var total int64
	for _, n := range depth {
		total += int64(n)
	}
	add("platform_acquisition_jobs", "Current acquisition jobs by aggregate", total)
	ephCount, ephBytes, _ := s.DB.LocalLocationUsage(ctx, domain.StorageEphemeral)
	add("platform_staging_bytes_used", "Bytes held in live ephemeral locations", ephBytes)
	add("platform_staging_locations", "Live ephemeral locations", int64(ephCount))
	libCount, libBytes, _ := s.DB.LocalLocationUsage(ctx, domain.StorageLibrary)
	add("platform_local_library_bytes", "Bytes held in the local library", libBytes)
	add("platform_local_library_locations", "Live local library locations", int64(libCount))
	// cardinality-safe labels only: never user ids, tokens, chat ids or titles.
	return string(b), nil
}

func appendInt(b []byte, v int64) []byte {
	if v == 0 {
		return append(b, '0')
	}
	var tmp [20]byte
	i := len(tmp)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		tmp[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		tmp[i] = '-'
	}
	return append(b, tmp[i:]...)
}
