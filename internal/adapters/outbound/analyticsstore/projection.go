package analyticsstore

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// Projection is the Postgres WRITER (report.Projection). Apply claims the
// event id and projects the fact in ONE transaction: the id is recorded if and
// only if its effect is, so a failure anywhere leaves nothing behind and the
// redelivered event is applied afresh, while a replay of an applied id is a
// no-op.
type Projection struct {
	pool *pgxpool.Pool
}

// NewProjection constructs a Projection over the writer pool.
func NewProjection(pool *pgxpool.Pool) *Projection { return &Projection{pool: pool} }

var _ report.Projection = (*Projection)(nil)

const claimSQL = `
	INSERT INTO analytics_processed_events (event_id, event_type, occurred_at)
	VALUES ($1, $2, $3)
	ON CONFLICT (event_id) DO NOTHING`

const (
	// A storage job is stored once: a second ContainerStored of the same job
	// id (a redelivery under another event id) does not count twice.
	insertStoredSQL = `
	INSERT INTO store_facts (storage_job_id, asrs_id, container_id, port_id, stored_at, event_id)
	VALUES ($1, $2, $3, $4, $5, $6)
	ON CONFLICT (storage_job_id) DO NOTHING`

	insertPresentedSQL = `
	INSERT INTO presentation_facts (storage_job_id, asrs_id, port_id, container_id, presented_at, scan_result, event_id)
	VALUES ($1, $2, $3, $4, $5, $6, $7)
	ON CONFLICT (storage_job_id) DO NOTHING`

	insertFailureSQL = `
	INSERT INTO job_failures (event_id, storage_job_id, asrs_id, job_kind, reason, plc_reason, failed_at)
	VALUES ($1, $2, $3, $4, $5, $6, $7)`

	insertUnitStateSQL = `
	INSERT INTO unit_state_changes (event_id, asrs_id, unit_id, aisle, state, previous_state, changed_at)
	VALUES ($1, $2, $3, $4, $5, $6, $7)`

	insertBlockedSQL = `
	INSERT INTO position_block_facts (block_id, asrs_id, storage_job_id, reason, blocked_at)
	VALUES ($1, $2, $3, $4, $5)
	ON CONFLICT (block_id) DO UPDATE SET storage_job_id = EXCLUDED.storage_job_id, reason = EXCLUDED.reason,
		blocked_at = EXCLUDED.blocked_at`

	insertUnblockedSQL = `
	INSERT INTO position_block_facts (block_id, asrs_id, unblocked_at)
	VALUES ($1, $2, $3)
	ON CONFLICT (block_id) DO UPDATE SET unblocked_at = EXCLUDED.unblocked_at`

	insertCapacitySQL = `
	INSERT INTO capacity_samples (event_id, asrs_id, units_total, units_available, open_jobs, measured_at)
	VALUES ($1, $2, $3, $4, $5, $6)`
)

// Apply implements report.Projection.
func (p *Projection) Apply(ctx context.Context, e report.Event) (bool, error) {
	if err := e.Validate(); err != nil {
		return false, fmt.Errorf("%w: %w", report.ErrRejected, err)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("analyticsstore: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op once committed

	tag, err := tx.Exec(ctx, claimSQL, e.EventID, string(e.Kind), e.At)
	if err != nil {
		return false, classify(fmt.Errorf("analyticsstore: claim event %s: %w", e.EventID, err))
	}
	if tag.RowsAffected() == 0 {
		return false, nil // already applied: the deferred rollback ends the empty tx
	}
	if err := project(ctx, tx, e); err != nil {
		return false, classify(fmt.Errorf("analyticsstore: project %s %s: %w", e.Kind, e.EventID, err))
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("analyticsstore: commit: %w", err)
	}
	return true, nil
}

// errUnknownKind is deterministic: no retry can make the store accept it.
var errUnknownKind = errors.New("unknown event kind")

func project(ctx context.Context, tx pgx.Tx, e report.Event) error {
	var err error
	switch e.Kind {
	case report.KindContainerStored:
		_, err = tx.Exec(ctx, insertStoredSQL, e.JobID, e.AsrsID, e.ContainerID, e.PortID, e.OccurredAt, e.EventID)
	case report.KindContainerPresented:
		_, err = tx.Exec(ctx, insertPresentedSQL, e.JobID, e.AsrsID, e.PortID, e.ContainerID, e.OccurredAt, report.NormalizeScan(e.ScanResult), e.EventID)
	case report.KindJobFailed:
		_, err = tx.Exec(ctx, insertFailureSQL, e.EventID, e.JobID, e.AsrsID, report.NormalizeJobKind(e.JobKind), report.NormalizeReason(e.Reason), e.PLCReason, e.OccurredAt)
	case report.KindUnitState:
		_, err = tx.Exec(ctx, insertUnitStateSQL, e.EventID, e.AsrsID, e.UnitID, e.Aisle, report.NormalizeState(e.State), report.NormalizeState(e.PreviousState), e.OccurredAt)
	case report.KindCapacity:
		_, err = tx.Exec(ctx, insertCapacitySQL, e.EventID, e.AsrsID, e.UnitsTotal, e.UnitsAvailable, e.OpenJobs, e.OccurredAt)
	case report.KindPositionBlocked:
		_, err = tx.Exec(ctx, insertBlockedSQL, e.BlockID, e.AsrsID, e.JobID, e.Reason, e.OccurredAt)
	case report.KindPositionUnblocked:
		_, err = tx.Exec(ctx, insertUnblockedSQL, e.BlockID, e.AsrsID, e.OccurredAt)
	default:
		err = fmt.Errorf("%w %q", errUnknownKind, e.Kind)
	}
	return err
}

// classify wraps a Postgres data-exception (SQLSTATE class 22) or
// integrity-violation (class 23) error, and an unknown event kind, in
// report.ErrRejected: the same event can never succeed, so the consumer
// dead-letters it instead of retrying forever. Everything else (connection
// loss, timeouts, locks, failovers, a raised exception) stays transient.
func classify(err error) error {
	var pgErr *pgconn.PgError
	if errors.Is(err, errUnknownKind) || (errors.As(err, &pgErr) && deterministicClass(pgErr.Code)) {
		return fmt.Errorf("%w: %w", report.ErrRejected, err)
	}
	return err
}

// deterministicClass reports whether an SQLSTATE is in class 22 or 23.
func deterministicClass(code string) bool {
	return len(code) == 5 && (code[:2] == "22" || code[:2] == "23")
}
