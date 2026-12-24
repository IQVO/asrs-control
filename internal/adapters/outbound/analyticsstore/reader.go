package analyticsstore

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// Reader is the Postgres READER (report.Reader). Every range query filters the
// business instant with `>= from AND < to`, and days are UTC calendar days.
// SQL only selects and counts; every derived figure (availability, shares, the
// bounded reason breakdown) is computed in internal/analytics/report.
type Reader struct {
	pool *pgxpool.Pool
}

// NewReader constructs a Reader over the (read-only) reports pool.
func NewReader(pool *pgxpool.Pool) *Reader { return &Reader{pool: pool} }

var _ report.Reader = (*Reader)(nil)

// throughputSQL: per AS/RS, UTC day and port, the containers stored and
// presented.
//
//	$1 from, $2 to, $3 asrs_id ('' = every AS/RS)
const throughputSQL = `
	SELECT asrs_id, day, port_id, sum(stored)::int, sum(presented)::int FROM (
		SELECT asrs_id, (stored_at AT TIME ZONE 'UTC')::date AS day, port_id, 1 AS stored, 0 AS presented
		FROM store_facts
		WHERE stored_at >= $1 AND stored_at < $2 AND ($3 = '' OR asrs_id = $3)
		UNION ALL
		SELECT asrs_id, (presented_at AT TIME ZONE 'UTC')::date, port_id, 0, 1
		FROM presentation_facts
		WHERE presented_at >= $1 AND presented_at < $2 AND ($3 = '' OR asrs_id = $3)
	) t
	GROUP BY asrs_id, day, port_id
	ORDER BY asrs_id, day, port_id`

// Throughput implements report.Reader.
func (r *Reader) Throughput(ctx context.Context, q report.Query) ([]report.PortDay, error) {
	return collect(ctx, r.pool, throughputSQL, func(rows pgx.Rows) (report.PortDay, error) {
		var d report.PortDay
		err := rows.Scan(&d.AsrsID, &d.Day, &d.PortID, &d.Stored, &d.Presented)
		d.Day = d.Day.UTC()
		return d, err
	}, q.From, q.To, q.AsrsID)
}

// failuresSQL: per AS/RS, UTC day and (normalised) reason, the failed jobs.
//
//	$1 from, $2 to, $3 asrs_id ('' = every AS/RS)
const failuresSQL = `
	SELECT asrs_id, (failed_at AT TIME ZONE 'UTC')::date AS day, reason, count(*)::int
	FROM job_failures
	WHERE failed_at >= $1 AND failed_at < $2 AND ($3 = '' OR asrs_id = $3)
	GROUP BY asrs_id, day, reason
	ORDER BY asrs_id, day, reason`

// Failures implements report.Reader.
func (r *Reader) Failures(ctx context.Context, q report.Query) ([]report.FailureDay, error) {
	return collect(ctx, r.pool, failuresSQL, func(rows pgx.Rows) (report.FailureDay, error) {
		var d report.FailureDay
		err := rows.Scan(&d.AsrsID, &d.Day, &d.Reason, &d.Count)
		d.Day = d.Day.UTC()
		return d, err
	}, q.From, q.To, q.AsrsID)
}

// unitStatesSQL: every state change in the range plus, per unit, the newest
// change before it (the carry-in), so a fault that began before the range is
// seen.
//
//	$1 from, $2 to, $3 asrs_id ('' = every AS/RS)
const unitStatesSQL = `
	SELECT asrs_id, unit_id, state, changed_at
	FROM unit_state_changes
	WHERE changed_at < $2 AND ($3 = '' OR asrs_id = $3)
	  AND (changed_at >= $1 OR event_id IN (
	        SELECT DISTINCT ON (asrs_id, unit_id) event_id
	        FROM unit_state_changes
	        WHERE changed_at < $1 AND ($3 = '' OR asrs_id = $3)
	        ORDER BY asrs_id, unit_id, changed_at DESC, event_id DESC))
	ORDER BY asrs_id, unit_id, changed_at, event_id`

// UnitStates implements report.Reader.
func (r *Reader) UnitStates(ctx context.Context, q report.Query) ([]report.UnitChange, error) {
	return collect(ctx, r.pool, unitStatesSQL, func(rows pgx.Rows) (report.UnitChange, error) {
		var c report.UnitChange
		err := rows.Scan(&c.AsrsID, &c.UnitID, &c.State, &c.At)
		c.At = c.At.UTC()
		return c, err
	}, q.From, q.To, q.AsrsID)
}

// capacitySQL: the same carry-in shape per AS/RS.
//
//	$1 from, $2 to, $3 asrs_id ('' = every AS/RS)
const capacitySQL = `
	SELECT asrs_id, measured_at, units_total, open_jobs
	FROM capacity_samples
	WHERE measured_at < $2 AND ($3 = '' OR asrs_id = $3)
	  AND (measured_at >= $1 OR event_id IN (
	        SELECT DISTINCT ON (asrs_id) event_id
	        FROM capacity_samples
	        WHERE measured_at < $1 AND ($3 = '' OR asrs_id = $3)
	        ORDER BY asrs_id, measured_at DESC, event_id DESC))
	ORDER BY asrs_id, measured_at, event_id`

// Capacity implements report.Reader.
func (r *Reader) Capacity(ctx context.Context, q report.Query) ([]report.CapacitySample, error) {
	return collect(ctx, r.pool, capacitySQL, func(rows pgx.Rows) (report.CapacitySample, error) {
		var c report.CapacitySample
		err := rows.Scan(&c.AsrsID, &c.At, &c.UnitsTotal, &c.OpenJobs)
		c.At = c.At.UTC()
		return c, err
	}, q.From, q.To, q.AsrsID)
}

// LastEventAt implements report.Reader: the newest CloudEvents time among the
// applied events, nil while none was applied.
func (r *Reader) LastEventAt(ctx context.Context) (*time.Time, error) {
	var at *time.Time
	if err := r.pool.QueryRow(ctx, `SELECT max(occurred_at) FROM analytics_processed_events`).Scan(&at); err != nil {
		return nil, fmt.Errorf("analyticsstore: last event: %w", err)
	}
	if at != nil {
		utc := at.UTC()
		at = &utc
	}
	return at, nil
}

// Ping checks the analytical database answers (the reports' /readyz).
func (r *Reader) Ping(ctx context.Context) error { return r.pool.Ping(ctx) }

// collect runs query with args and scans every row; the result is a non-nil
// slice even when empty.
func collect[T any](ctx context.Context, pool *pgxpool.Pool, query string, scan func(pgx.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("analyticsstore: query: %w", err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("analyticsstore: scan: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("analyticsstore: rows: %w", err)
	}
	return out, nil
}

var _ report.BlockHistory = (*Reader)(nil)

const positionBlocksSQL = `
	SELECT block_id, asrs_id, COALESCE(storage_job_id, ''), COALESCE(reason, ''), COALESCE(blocked_at, 'epoch'), unblocked_at
	FROM position_block_facts
	WHERE asrs_id = $1
	ORDER BY blocked_at NULLS LAST, block_id`

// PositionBlocks implements report.BlockHistory.
func (r *Reader) PositionBlocks(ctx context.Context, asrsID string) ([]report.PositionBlockRow, error) {
	return collect(ctx, r.pool, positionBlocksSQL, func(rows pgx.Rows) (report.PositionBlockRow, error) {
		var b report.PositionBlockRow
		err := rows.Scan(&b.BlockID, &b.AsrsID, &b.StorageJobID, &b.Reason, &b.BlockedAt, &b.UnblockedAt)
		b.BlockedAt = b.BlockedAt.UTC()
		if b.UnblockedAt != nil {
			u := b.UnblockedAt.UTC()
			b.UnblockedAt = &u
		}
		return b, err
	}, asrsID)
}
