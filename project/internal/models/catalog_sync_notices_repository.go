package models

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// The documented distributor contract has no authoritative completeness field.
// Explicit partial-response markers are sufficient to reject a result, but their
// absence is never sufficient to infer that omitted models actually disappeared.
func aicostCatalogExplicitlyPartial(raw json.RawMessage) bool {
	var envelope struct {
		HasMore    bool            `json:"has_more"`
		NextCursor json.RawMessage `json:"next_cursor"`
		Total      json.RawMessage `json:"total"`
		TotalCount json.RawMessage `json:"total_count"`
		Data       struct {
			HasMore    bool              `json:"has_more"`
			NextCursor json.RawMessage   `json:"next_cursor"`
			Total      json.RawMessage   `json:"total"`
			TotalCount json.RawMessage   `json:"total_count"`
			Models     []json.RawMessage `json:"models"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return true
	}
	hasCursor := func(v json.RawMessage) bool { return len(v) > 0 && string(v) != `null` && string(v) != `""` }
	if envelope.HasMore || envelope.Data.HasMore || hasCursor(envelope.NextCursor) || hasCursor(envelope.Data.NextCursor) {
		return true
	}
	for _, rawCount := range []json.RawMessage{envelope.Total, envelope.TotalCount, envelope.Data.Total, envelope.Data.TotalCount} {
		var count int64
		if len(rawCount) > 0 && string(rawCount) != `null` && (json.Unmarshal(rawCount, &count) != nil || count != int64(len(envelope.Data.Models))) {
			return true
		}
	}
	return false
}

type CatalogSyncNotice struct {
	ID          string    `json:"id"`
	SourceScope string    `json:"source_scope"`
	Kind        string    `json:"kind"`
	ObservedAt  time.Time `json:"observed_at"`
}

const (
	catalogSyncAccepted           = "accepted"
	catalogSyncFailed             = "sync_failed"
	catalogSyncCoverageUnverified = "coverage_unverified"
)

// Allows the API to run before migration 101. Without the migration the
// membership safety guards still apply, but there is no durable bell feed.
func catalogSyncNoticeAvailable(ctx context.Context, db catalogSnapshotQueryer) (bool, error) {
	var available bool
	err := db.QueryRow(ctx, `SELECT to_regclass('public.aicost_catalog_sync_state') IS NOT NULL
		AND to_regclass('public.aicost_catalog_sync_notices') IS NOT NULL`).Scan(&available)
	return available, err
}

type catalogSyncObservation struct {
	observedAt time.Time
	outcome    string
}

func readCatalogSyncObservation(ctx context.Context, tx pgx.Tx, scope string) (catalogSyncObservation, error) {
	var state catalogSyncObservation
	err := tx.QueryRow(ctx, `SELECT observed_at, outcome FROM public.aicost_catalog_sync_state
		WHERE source_scope=$1`, scope).Scan(&state.observedAt, &state.outcome)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, nil
	}
	return state, err
}

func catalogSyncNoticeKind(previous, next string) string {
	if previous == next {
		return ""
	}
	if next != catalogSyncAccepted {
		return next
	}
	if previous != "" {
		return "sync_recovered"
	}
	return ""
}

// Caller holds the scope's catalog advisory lock and has checked freshness.
func writeCatalogSyncObservation(ctx context.Context, tx pgx.Tx, scope string, at time.Time, before, outcome string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO public.aicost_catalog_sync_state (source_scope, observed_at, outcome)
		VALUES ($1,$2,$3) ON CONFLICT (source_scope) DO UPDATE SET observed_at=EXCLUDED.observed_at, outcome=EXCLUDED.outcome`, scope, at, outcome); err != nil {
		return err
	}
	kind := catalogSyncNoticeKind(before, outcome)
	if kind == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO public.aicost_catalog_sync_notices (source_scope, observed_at, kind)
		VALUES ($1,$2,$3) ON CONFLICT (source_scope, observed_at) DO NOTHING`, scope, at, kind)
	return err
}

func (r pgCatalogRepository) recordCatalogSyncFailure(ctx context.Context, scope string, at time.Time) error {
	return pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		available, err := catalogSyncNoticeAvailable(ctx, tx)
		if err != nil || !available {
			return err
		}
		if err := lockCatalogScope(ctx, tx, scope); err != nil {
			return err
		}
		state, err := readCatalogSyncObservation(ctx, tx, scope)
		if err != nil || !at.After(state.observedAt) {
			return err
		}
		// Also honor the last successful older-binary observation during rolling upgrades.
		var stale bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.aicost_catalog_observations
			WHERE source_scope=$1 AND observed_at >= $2)`, scope, at).Scan(&stale); err != nil || stale {
			return err
		}
		return writeCatalogSyncObservation(ctx, tx, scope, at, state.outcome, catalogSyncFailed)
	})
}

func lockCatalogScope(ctx context.Context, tx pgx.Tx, scope string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-catalog:' || $1, 0))`, scope)
	return err
}

func readPendingCatalogSyncNotices(ctx context.Context, tx pgx.Tx) ([]CatalogSyncNotice, error) {
	available, err := catalogSyncNoticeAvailable(ctx, tx)
	if err != nil || !available {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id::text, source_scope, kind, observed_at
		FROM public.aicost_catalog_sync_notices WHERE acknowledged_at IS NULL
		ORDER BY observed_at DESC, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (CatalogSyncNotice, error) {
		var notice CatalogSyncNotice
		err := row.Scan(&notice.ID, &notice.SourceScope, &notice.Kind, &notice.ObservedAt)
		return notice, err
	})
}

func (r pgCatalogRepository) acknowledgeCatalogSyncNotice(ctx context.Context, operatorID, id string) error {
	available, err := catalogSyncNoticeAvailable(ctx, r.pool)
	if err != nil {
		return err
	}
	if !available {
		return ErrCatalogNotFound
	}
	var exists bool
	err = r.pool.QueryRow(ctx, `WITH acknowledged AS (
		UPDATE public.aicost_catalog_sync_notices SET acknowledged_at=clock_timestamp(), acknowledged_by=$2
		WHERE id=$1 AND acknowledged_at IS NULL RETURNING id
	), audit AS (
		INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome)
		SELECT gen_random_uuid(),'operator',$2,'model.catalog_sync_notice_acknowledged','model_catalog_sync_notice',id,'succeeded' FROM acknowledged
	)
	SELECT EXISTS(SELECT 1 FROM public.aicost_catalog_sync_notices WHERE id=$1)`, id, operatorID).Scan(&exists)
	if err == nil && !exists {
		return ErrCatalogNotFound
	}
	return err
}
