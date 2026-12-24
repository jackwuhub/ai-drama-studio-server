package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errCatalogSnapshotMissing = errors.New("catalog snapshot missing")
	errCatalogChangesMissing  = errors.New("catalog changes table missing")
)

const AICostPrimaryScope = "primary-token"

const aicostExitScopePrefix = "aicost-exit:"

func AICostExitScope(capability, group string) string {
	return aicostExitScopePrefix + capability + ":" + group
}

// MatchesAICostExitScope checks capability and group for exit scopes and preserves legacy scopes.
func MatchesAICostExitScope(scope, capability, group string) bool {
	if capability == "image_edit" && group != "" && scope == AICostExitScope("image_generation", group) {
		return true
	}
	return !strings.HasPrefix(scope, aicostExitScopePrefix) ||
		(capability != "" && group != "" && scope == AICostExitScope(capability, group))
}

type catalogRepository interface {
	insertSnapshot(context.Context, string, Snapshot) (string, error)
	listOperatorSummaries(context.Context, int) ([]CatalogSummary, error)
	catalogChanges(context.Context) (CatalogChanges, error)
	acknowledgeCatalogChange(context.Context, string, string) error
	operatorPayload(context.Context, string) ([]byte, error)
	snapshotScope(context.Context, string) (string, error)
	authorizeOperator(context.Context, string) error
	savePriceDraft(context.Context, string, string, PriceDraftInput, PriceSource) (PriceDraft, error)
	priceDraft(context.Context, string) (PriceDraft, error)
	listOfferings(context.Context, time.Time) ([]OperatorOffering, error)
	setOfferingPublicDescription(context.Context, string, string) error
	setOfferingEnabled(context.Context, string, string, bool, func(context.Context, string, string) error) error
}

type pgCatalogRepository struct{ pool *pgxpool.Pool }

func (r pgCatalogRepository) setOfferingPublicDescription(ctx context.Context, id, description string) error {
	return setOfferingPublicDescription(ctx, r.pool, id, description)
}

func setOfferingPublicDescription(ctx context.Context, db interface {
	catalogSnapshotQueryer
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, id, description string) error {
	single, err := currentConfigurationAvailable(ctx, db)
	if err != nil {
		return err
	}
	if single {
		return ErrCurrentConfigurationConflict // Use the aggregate save/CAS after cutover.
	}
	updated, err := db.Exec(ctx, `UPDATE public.model_offerings SET operator_public_description=$2
		WHERE id=$1 AND status IN ('draft','unpublished','published')`, id, description)
	if err == nil && updated.RowsAffected() == 0 {
		return ErrCatalogNotFound
	}
	return err
}

func (r pgCatalogRepository) insertManualSource(ctx context.Context, id, scope string, spec json.RawMessage, at time.Time) (string, error) {
	var storedID string
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var err error
		storedID, err = insertManualSourceTx(ctx, tx, id, scope, spec, at)
		return err
	})
	return storedID, err
}

func insertManualSourceTx(ctx context.Context, tx pgx.Tx, id, scope string, spec json.RawMessage, at time.Time) (string, error) {
	var storedID string
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('manual-model-source:' || $1,0))`, scope); err != nil {
		return "", err
	}
	err := tx.QueryRow(ctx, `SELECT id::text FROM public.model_source_receipts WHERE source_scope=$1 AND catalog_version=$2
		AND manual_spec_digest=sha256(convert_to(($3::jsonb)::text,'UTF8')) ORDER BY fetched_at,id LIMIT 1`, scope, manualCatalogVersion, spec).Scan(&storedID)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return storedID, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO public.model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at,manual_spec_digest)
		VALUES ($1,$2,$3,'succeeded',$4,sha256(convert_to(($5::jsonb)::text,'UTF8'))) RETURNING id::text`, id, scope, manualCatalogVersion, at, spec).Scan(&storedID)
	return storedID, err
}

func (r pgCatalogRepository) snapshotScope(ctx context.Context, snapshotID string) (string, error) {
	var scope string
	err := r.pool.QueryRow(ctx, `SELECT source_scope FROM public.upstream_catalog_snapshots
		WHERE id=$1 AND fetch_status='succeeded'`, snapshotID).Scan(&scope)
	return scope, err
}

func (r pgCatalogRepository) insertSnapshot(ctx context.Context, id string, snapshot Snapshot) (string, error) {
	var storedID string
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if snapshot.CatalogVersion == manualCatalogVersion {
			// Manual evidence is immutable and may be reused on a retry, but
			// must never update the distributor observation watermark.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-manual:' || $1 || ':' || $2, 0))`, snapshot.SourceScope, snapshot.SHA256); err != nil {
				return err
			}
			err := tx.QueryRow(ctx, `SELECT id::text FROM public.upstream_catalog_snapshots
				WHERE catalog_version='operator-manual-aicost-v1' AND source_scope=$1 AND payload_sha256=$2
				AND fetch_status='succeeded' AND payload=$3::jsonb ORDER BY fetched_at,id LIMIT 1`,
				snapshot.SourceScope, snapshot.SHA256, []byte(snapshot.Payload)).Scan(&storedID)
			if err == nil {
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO public.upstream_catalog_snapshots
				(id,catalog_version,source_scope,payload,payload_sha256,fetch_status,fetched_at)
				VALUES ($1,$2,$3,$4::jsonb,$5,'succeeded',$6)`, id, snapshot.CatalogVersion, snapshot.SourceScope, []byte(snapshot.Payload), snapshot.SHA256, snapshot.FetchedAt)
			storedID = id
			return err
		}
		if err := lockCatalogScope(ctx, tx, snapshot.SourceScope); err != nil {
			return err
		}
		noticesAvailable, err := catalogSyncNoticeAvailable(ctx, tx)
		if err != nil {
			return err
		}
		var state catalogSyncObservation
		if noticesAvailable {
			state, err = readCatalogSyncObservation(ctx, tx, snapshot.SourceScope)
			if err != nil {
				return err
			}
			if !state.observedAt.IsZero() && !snapshot.FetchedAt.After(state.observedAt) {
				return ErrCatalogSnapshotStale
			}
		}
		var previousID string
		var samePayload, olderObservation, membershipLoss bool
		err = tx.QueryRow(ctx, `SELECT id::text, payload = $2::jsonb, GREATEST(fetched_at,
			(SELECT observed_at FROM public.aicost_catalog_observations WHERE source_scope=$1)) >= $3,
			EXISTS (SELECT spec->>'model_name' FROM jsonb_array_elements(payload #> '{data,models}') AS before_item(spec)
				EXCEPT SELECT spec->>'model_name' FROM jsonb_array_elements($2::jsonb #> '{data,models}') AS after_item(spec))
			FROM public.upstream_catalog_snapshots WHERE source_scope=$1 AND fetch_status='succeeded' AND catalog_version IS DISTINCT FROM $4
			ORDER BY fetched_at DESC, id DESC LIMIT 1`, snapshot.SourceScope, []byte(snapshot.Payload), snapshot.FetchedAt, manualCatalogVersion).
			Scan(&previousID, &samePayload, &olderObservation, &membershipLoss)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if olderObservation && !samePayload {
			return ErrCatalogSnapshotStale
		}
		// Xiaoxiao's public directory supplies an exact count, validated by
		// ImportXiaoxiaoSnapshot before reaching this store. A removed model
		// must not prevent price updates for the remaining models. Offerings
		// are retained independently and missing price evidence is held.
		if (membershipLoss && snapshot.SourceScope != XiaoxiaoCatalogScope) || aicostCatalogExplicitlyPartial(snapshot.Payload) {
			if noticesAvailable && !olderObservation {
				if err := writeCatalogSyncObservation(ctx, tx, snapshot.SourceScope, snapshot.FetchedAt, state.outcome, catalogSyncCoverageUnverified); err != nil {
					return err
				}
			}
			// Commit the scope notice, but do not persist an ambiguous snapshot.
			return nil
		}
		if noticesAvailable && !olderObservation {
			if err := writeCatalogSyncObservation(ctx, tx, snapshot.SourceScope, snapshot.FetchedAt, state.outcome, catalogSyncAccepted); err != nil {
				return err
			}
		}
		// Keep the latest observation time even when the immutable snapshot is reused.
		if !olderObservation {
			if _, err := tx.Exec(ctx, `INSERT INTO public.aicost_catalog_observations (source_scope, observed_at) VALUES ($1,$2)
				ON CONFLICT (source_scope) DO UPDATE SET observed_at=EXCLUDED.observed_at`,
				snapshot.SourceScope, snapshot.FetchedAt); err != nil {
				return err
			}
		}
		if samePayload {
			storedID = previousID
			return nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.upstream_catalog_snapshots
			(id,catalog_version,source_scope,payload,payload_sha256,fetch_status,fetched_at)
			VALUES ($1,$2,$3,$4::jsonb,$5,'succeeded',$6)`,
			id, snapshot.CatalogVersion, snapshot.SourceScope, []byte(snapshot.Payload), snapshot.SHA256, snapshot.FetchedAt); err != nil {
			return err
		}
		storedID = id
		if previousID == "" || snapshot.SourceScope != AICostPrimaryScope {
			return nil
		}
		_, err = tx.Exec(ctx, `SELECT public.record_aicost_catalog_changes($1,$2)`, previousID, id)
		return err
	})
	if err == nil && storedID == "" {
		return "", ErrCatalogCoverageUnverified
	}
	return storedID, err
}

func (r pgCatalogRepository) listOperatorSummaries(ctx context.Context, limit int) ([]CatalogSummary, error) {
	rows, err := r.pool.Query(ctx, `WITH latest AS (
		SELECT id, catalog_version, source_scope, payload_sha256, payload, fetched_at
		FROM public.upstream_catalog_snapshots WHERE fetch_status='succeeded' AND catalog_version IS DISTINCT FROM $3
		ORDER BY fetched_at DESC, id DESC LIMIT $1
	), primary_snapshot AS (
		SELECT id, catalog_version, source_scope, payload_sha256, payload, fetched_at
		FROM public.upstream_catalog_snapshots WHERE fetch_status='succeeded' AND source_scope=$2 AND catalog_version IS DISTINCT FROM $3
		ORDER BY fetched_at DESC, id DESC LIMIT 1
	), summaries AS (
		SELECT latest.*, false AS pinned FROM latest WHERE id NOT IN (SELECT id FROM primary_snapshot)
		UNION ALL SELECT primary_snapshot.*, true AS pinned FROM primary_snapshot
	)
	SELECT id::text, COALESCE(catalog_version,''), source_scope, payload_sha256,
		jsonb_array_length(payload->'data'->'models'), fetched_at
	FROM (
		SELECT * FROM summaries ORDER BY pinned DESC, fetched_at DESC, id DESC LIMIT $1
	) selected ORDER BY fetched_at DESC, id DESC`, limit, AICostPrimaryScope, manualCatalogVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := make([]CatalogSummary, 0)
	for rows.Next() {
		var item CatalogSummary
		if err := rows.Scan(&item.ID, &item.CatalogVersion, &item.SourceScope, &item.SHA256, &item.ModelCount, &item.FetchedAt); err != nil {
			return nil, err
		}
		results = append(results, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

type catalogSnapshotPair struct {
	currentID       *string
	previousID      *string
	currentPayload  []byte
	previousPayload []byte
}

func (r pgCatalogRepository) catalogChanges(ctx context.Context) (CatalogChanges, error) {
	out := CatalogChanges{Changes: []CatalogModelChange{}}
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		out.SyncNotices, err = readPendingCatalogSyncNotices(ctx, tx, "")
		if err != nil {
			return err
		}
		pair, err := latestDistinctSnapshots(ctx, tx)
		if err != nil || pair.currentID == nil {
			return err
		}
		out.CurrentSnapshotID, out.PreviousSnapshotID = pair.currentID, pair.previousID

		rows, err := tx.Query(ctx, `SELECT c.id::text,
			CASE WHEN c.kind='added' THEN $1::text ELSE c.snapshot_id::text END,
			c.model_id, c.kind, s.fetched_at, c.fields, c.before_spec, c.after_spec, current_model.spec
			FROM public.aicost_catalog_changes c JOIN public.upstream_catalog_snapshots s ON s.id=c.snapshot_id
			LEFT JOIN LATERAL (
				SELECT spec FROM jsonb_array_elements($2::jsonb #> '{data,models}') AS models(spec)
				WHERE c.kind='added' AND spec->>'model_name'=c.model_id LIMIT 1
			) current_model ON true
			WHERE c.acknowledged_at IS NULL AND c.kind <> 'removed'
			AND (c.kind <> 'added' OR (
				NOT EXISTS (SELECT 1 FROM public.model_offerings o WHERE o.upstream_model_id=c.model_id)
				AND current_model.spec IS NOT NULL
				AND NOT EXISTS (SELECT 1 FROM public.aicost_catalog_changes newer
					JOIN public.upstream_catalog_snapshots ns ON ns.id=newer.snapshot_id
					WHERE newer.kind='added' AND newer.model_id=c.model_id AND (ns.fetched_at,ns.id)>(s.fetched_at,s.id))
			)) ORDER BY s.fetched_at DESC, c.model_id, c.id`, *pair.currentID, pair.currentPayload)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
				return errCatalogChangesMissing
			}
			return err
		}
		pending, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CatalogModelChange, error) {
			var change CatalogModelChange
			err := row.Scan(&change.ID, &change.SnapshotID, &change.ModelID, &change.Kind, &change.ObservedAt, &change.Fields, &change.beforeSpec, &change.afterSpec, &change.currentSpec)
			return change, err
		})
		if err != nil {
			return err
		}
		out.Changes = pending
		return nil
	})
	if errors.Is(err, errCatalogChangesMissing) {
		return r.catalogChangesBeforeMigration(ctx)
	}
	return out, err
}

func (r pgCatalogRepository) catalogChangesBeforeMigration(ctx context.Context) (CatalogChanges, error) {
	pair, err := latestDistinctSnapshots(ctx, r.pool)
	if err != nil {
		return CatalogChanges{}, err
	}
	return changesFromSnapshotPair(pair)
}

func changesFromSnapshotPair(pair catalogSnapshotPair) (CatalogChanges, error) {
	out := CatalogChanges{CurrentSnapshotID: pair.currentID, PreviousSnapshotID: pair.previousID, Changes: []CatalogModelChange{}}
	if pair.previousID == nil {
		return out, nil
	}
	previous, err := decodeAICostSnapshotModels(pair.previousPayload)
	if err != nil {
		return CatalogChanges{}, err
	}
	current, err := decodeAICostSnapshotModels(pair.currentPayload)
	if err != nil {
		return CatalogChanges{}, err
	}
	for _, change := range diffCatalogModels(previous, current) {
		if change.Kind != "removed" {
			out.Changes = append(out.Changes, change)
		}
	}
	return out, nil
}

type catalogSnapshotQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func latestDistinctSnapshots(ctx context.Context, queryer catalogSnapshotQueryer) (catalogSnapshotPair, error) {
	var pair catalogSnapshotPair
	err := queryer.QueryRow(ctx, `WITH latest AS (
		SELECT id, payload, fetched_at FROM public.upstream_catalog_snapshots
		WHERE fetch_status='succeeded' AND source_scope=$1 AND catalog_version IS DISTINCT FROM $2 ORDER BY fetched_at DESC, id DESC LIMIT 1
	)
	SELECT latest.id::text, previous.id::text, latest.payload, previous.payload
	FROM latest LEFT JOIN LATERAL (
		SELECT id, payload FROM public.upstream_catalog_snapshots
		WHERE fetch_status='succeeded' AND source_scope=$1 AND catalog_version IS DISTINCT FROM $2
		AND (fetched_at, id) < (latest.fetched_at, latest.id) AND payload <> latest.payload
		ORDER BY fetched_at DESC, id DESC LIMIT 1
	) previous ON true`, AICostPrimaryScope, manualCatalogVersion).Scan(&pair.currentID, &pair.previousID, &pair.currentPayload, &pair.previousPayload)
	if errors.Is(err, pgx.ErrNoRows) {
		return pair, nil
	}
	return pair, err
}

func (r pgCatalogRepository) acknowledgeCatalogChange(ctx context.Context, operatorID, id string) error {
	var exists bool
	err := r.pool.QueryRow(ctx, `WITH acknowledged AS (
		UPDATE public.aicost_catalog_changes SET acknowledged_at=clock_timestamp(), acknowledged_by=$2
		WHERE id=$1 AND acknowledged_at IS NULL RETURNING id
	), audit AS (
		INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome)
		SELECT gen_random_uuid(),'operator',$2,'model.catalog_change_acknowledged','model_catalog_change',id,'succeeded' FROM acknowledged
	)
	SELECT EXISTS(SELECT 1 FROM public.aicost_catalog_changes WHERE id=$1)`, id, operatorID).Scan(&exists)
	if err == nil && !exists {
		return r.acknowledgeCatalogSyncNotice(ctx, operatorID, id, "")
	}
	return err
}

func (r pgCatalogRepository) operatorPayload(ctx context.Context, snapshotID string) ([]byte, error) {
	var payload []byte
	err := r.pool.QueryRow(ctx, `SELECT payload FROM public.upstream_catalog_snapshots
		WHERE id=$1 AND fetch_status='succeeded'`, snapshotID).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errCatalogSnapshotMissing
	}
	return payload, err
}

func (r pgCatalogRepository) authorizeOperator(ctx context.Context, operatorID string) error {
	var active bool
	if err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators
		WHERE id=$1 AND status='active')`, operatorID).Scan(&active); err != nil {
		return err
	}
	if !active {
		return ErrCatalogForbidden
	}
	return nil
}

// All published price revisions, even retired ones, bind the model's group.
// Job-only billing evidence never participates in catalog selection.
const fixedAICostGroupQuery = `SELECT p.upstream_reference->>'group' AS group_name
	FROM public.model_offerings candidate JOIN public.price_versions p ON p.offering_id=candidate.id
	LEFT JOIN public.model_source_receipts source ON source.id=candidate.upstream_snapshot_id
	CROSS JOIN LATERAL (SELECT COALESCE(to_jsonb(candidate)->>'channel_scope',source.source_scope,'')) binding(scope)
        WHERE candidate.upstream_model_id = $1 AND candidate.status<>'retired' AND p.version_no IS NOT NULL AND p.upstream_reference->>'provider'='aicost'
	AND p.upstream_reference->>'catalog_version' IS DISTINCT FROM '` + manualCatalogVersion + `'
	AND CASE WHEN $2 LIKE 'channel:%' THEN binding.scope=$2 ELSE binding.scope NOT LIKE 'channel:%' END
	AND jsonb_typeof(p.upstream_reference->'group')='string' AND p.upstream_reference->>'group' <> ''
	ORDER BY p.created_at, p.id LIMIT 1`

func (r pgCatalogRepository) savePriceDraft(ctx context.Context, operatorID, publicModelID string, input PriceDraftInput, source PriceSource) (PriceDraft, error) {
	offeringID, err := catalogUUID()
	if err != nil {
		return PriceDraft{}, err
	}
	versionID, err := catalogUUID()
	if err != nil {
		return PriceDraft{}, err
	}
	var draft PriceDraft
	err = pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		combined, err := CurrentConfigurationAvailable(ctx, tx)
		if err != nil {
			return err
		}
		if combined {
			return ErrPriceDraftConflict // The combined current configuration is now the only write path.
		}
		var scope string
		if err := tx.QueryRow(ctx, `SELECT source_scope FROM public.model_source_receipts
			WHERE id=$1 AND fetch_status='succeeded'`, source.SnapshotID).Scan(&scope); err != nil {
			return err
		}
		if scope == XiaoxiaoCatalogScope {
			return ErrPriceDraftConflict
		}
		// Preserve the lock namespace for legacy accounts while independent
		// channel models no longer share a billing-group identity.
		groupLock := input.ModelID
		if strings.HasPrefix(scope, "channel:") {
			groupLock = scope + "/" + input.ModelID
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-price-group:' || $1, 0))`, groupLock); err != nil {
			return err
		}
		if !MatchesAICostExitScope(scope, input.Capability, source.Group) {
			return ErrPriceGroupConflict
		}
		if source.PriceMultiplier == "" {
			var fixedGroup string
			err := tx.QueryRow(ctx, fixedAICostGroupQuery, input.ModelID, scope).Scan(&fixedGroup)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if fixedGroup != "" && source.Group != fixedGroup {
				return ErrPriceGroupConflict
			}
		} else if scope != AICostPrimaryScope && !strings.HasPrefix(scope, "channel:") {
			return ErrPriceGroupConflict
		}
		if input.ExpectedVersion == 0 && publicModelID != ChannelModelID(scope, input.ModelID) || strings.HasPrefix(scope, "channel:") && VideoUpscaleResolution(input.ModelID) != "" {
			return ErrPriceDraftConflict
		}
		if input.ExpectedVersion == 0 {
			var existingBinding bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.model_offerings o
				LEFT JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id
				WHERE COALESCE(o.channel_scope,r.source_scope)=$1 AND o.upstream_model_id=$2
				AND o.id IS DISTINCT FROM public.offering_id_for_legacy_model_key($3))`, scope, input.ModelID, publicModelID).Scan(&existingBinding); err != nil {
				return err
			}
			if existingBinding {
				return ErrPriceDraftConflict
			}
			if _, err := tx.Exec(ctx, `INSERT INTO public.model_offerings
				(id, upstream_snapshot_id, historical_model_key, upstream_model_id, display_name, capability, created_by, updated_by, channel_scope)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$7,$8) ON CONFLICT (historical_model_key) DO NOTHING`,
				offeringID, source.SnapshotID, publicModelID, input.ModelID, input.DisplayName, input.Capability, operatorID, scope); err != nil {
				return err
			}
		}
		// Serializes edits for this public ID, including edits racing with publication.
		var storedModel, storedCapability, storedScope string
		err = tx.QueryRow(ctx, `SELECT id::text, upstream_model_id, capability, COALESCE(channel_scope,'') FROM public.model_offerings
			WHERE id=public.offering_id_for_legacy_model_key($1) AND (($2 AND status='published') OR (NOT $2 AND status IN ('draft', 'unpublished'))) FOR UPDATE`,
			publicModelID, input.ApplyToPublished).Scan(&offeringID, &storedModel, &storedCapability, &storedScope)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPriceDraftConflict
		}
		if err != nil {
			return err
		}
		if storedModel != input.ModelID || storedCapability != input.Capability || (storedScope != "" && storedScope != scope) {
			return ErrPriceDraftConflict
		}
		var current int
		var replay bool
		var previousBilling *AICostBilling
		var previousWire string
		var sourceMatches bool
		err = tx.QueryRow(ctx, `SELECT p.version_no, p.upstream_reference->'aicost_billing', COALESCE(p.upstream_reference->>'text_wire_protocol',''),
			p.retired_at IS NULL AND p.created_by=$2 AND o.display_name=$3
			AND p.pricing_rule=$4::jsonb AND p.upstream_reference=$5::jsonb,
			COALESCE(p.verified_channel_scope=o.channel_scope
				AND (p.upstream_reference - 'aicost_billing')=($5::jsonb - 'aicost_billing'),false)
			FROM public.price_versions p JOIN public.model_offerings o ON o.id=p.offering_id
			WHERE p.offering_id=$1 AND p.version_no IS NOT NULL ORDER BY p.version_no DESC LIMIT 1 FOR UPDATE OF p`,
			offeringID, operatorID, input.DisplayName, input.Rule, source).Scan(&current, &previousBilling, &previousWire, &replay, &sourceMatches)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if replay && (current == input.ExpectedVersion || current-1 == input.ExpectedVersion) {
			draft, err = readPriceDraft(ctx, tx, publicModelID)
			return err
		}
		if current != input.ExpectedVersion || (current > 0 && previousWire != source.TextWireProtocol) {
			return ErrPriceDraftConflict
		}
		if input.ReusePriceSource && !sourceMatches {
			return ErrPriceDraftConflict
		}
		if !input.ReusePriceSource && source.CatalogVersion != manualCatalogVersion && (scope == AICostPrimaryScope || strings.HasPrefix(scope, "channel:")) {
			// Replays above still return the saved offer after a catalog refresh.
			// Check what the operator saw, even when the new price retains an
			// older evidence snapshot with an identical model specification.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-catalog:' || $1, 0))`, scope); err != nil {
				return err
			}
			var latestID string
			if err := tx.QueryRow(ctx, `SELECT id::text FROM public.upstream_catalog_snapshots
				WHERE source_scope=$1 AND fetch_status='succeeded' AND catalog_version IS DISTINCT FROM $2 ORDER BY fetched_at DESC,id DESC LIMIT 1`, scope, manualCatalogVersion).Scan(&latestID); err != nil {
				return err
			}
			if !strings.EqualFold(input.SnapshotID, latestID) {
				return ErrCatalogSnapshotStale
			}
		}
		if previousBilling != nil {
			billing := source.AICostBilling
			if billing == nil || (billing.MarkupPercent == "" && billing.PointsPerUSD != previousBilling.PointsPerUSD) ||
				billing.QuotaPerUSD != previousBilling.QuotaPerUSD ||
				(source.PriceMultiplier == "" && billing.EvidenceReference != previousBilling.EvidenceReference) {
				return ErrPriceBillingConflict
			}
		}
		var live publishedPriceActivation
		if input.ApplyToPublished {
			var migrated bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=63)`).Scan(&migrated); err != nil {
				return err
			}
			if !migrated {
				return ErrActivationMigrationRequired
			}
			live, err = preparePublishedPriceActivation(ctx, tx, offeringID, versionID, current, input, source)
			if err != nil {
				return err
			}
		}
		// The immutability trigger compares retirement against its own clock.
		// Use the same boundary for the new version so the effective periods meet.
		// For live repricing both versions and the selector change in one commit.
		var boundary time.Time
		err = tx.QueryRow(ctx, `UPDATE public.price_versions
			SET retired_at=GREATEST(clock_timestamp() + CASE WHEN $2 THEN interval '0' ELSE interval '1 second' END,
				effective_at + interval '1 microsecond')
			WHERE offering_id=$1 AND retired_at IS NULL AND version_no IS NOT NULL RETURNING retired_at`, offeringID, input.ApplyToPublished).Scan(&boundary)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var effectiveAt *time.Time
		if err == nil {
			effectiveAt = &boundary
		}
		if !input.ApplyToPublished {
			if _, err := tx.Exec(ctx, `UPDATE public.model_offerings SET upstream_snapshot_id=$2, listed_at=NULL,
			display_name=$3, updated_by=$4, updated_at=clock_timestamp() WHERE id=$1`,
				offeringID, source.SnapshotID, input.DisplayName, operatorID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.price_versions
			(id, offering_id, version_no, billing_unit, pricing_rule, upstream_reference, currency_or_unit, effective_at, created_by)
			VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,'points',COALESCE($7::timestamptz,clock_timestamp()),$8)`,
			versionID, offeringID, current+1, string(input.Rule.Unit), input.Rule, source, effectiveAt, operatorID); err != nil {
			return err
		}
		if input.ApplyToPublished {
			if err := live.apply(ctx, tx, operatorID); err != nil {
				return err
			}
		}
		draft, err = readPriceDraft(ctx, tx, publicModelID)
		return err
	})
	return draft, err
}

func (r pgCatalogRepository) priceDraft(ctx context.Context, publicModelID string) (PriceDraft, error) {
	return readPriceDraft(ctx, r.pool, publicModelID)
}

func readPriceDraft(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, publicModelID string) (PriceDraft, error) {
	var draft PriceDraft
	err := db.QueryRow(ctx, `SELECT o.id::text, public.offering_legacy_model_key(o.id), o.display_name, o.capability,
		p.id::text, p.version_no, p.pricing_rule, p.upstream_reference, p.created_at
		FROM public.model_offerings o JOIN public.price_versions p ON p.offering_id=o.id
		WHERE o.id=public.offering_id_for_legacy_model_key($1) AND o.status IN ('draft', 'unpublished', 'published')
		AND p.retired_at IS NULL AND p.version_no IS NOT NULL AND p.upstream_reference->>'provider'='aicost'`, publicModelID).
		Scan(&draft.OfferingID, &draft.PublicModelID, &draft.DisplayName, &draft.Capability,
			&draft.VersionID, &draft.Version, &draft.Rule, &draft.Source, &draft.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PriceDraft{}, ErrCatalogNotFound
	}
	return draft, err
}

func (r pgCatalogRepository) listOfferings(ctx context.Context, now time.Time) ([]OperatorOffering, error) {
	return r.listOfferingsForScope(ctx, now, "")
}

func (r pgCatalogRepository) listOfferingsForScope(ctx context.Context, now time.Time, scope string) ([]OperatorOffering, error) {
	// Keep schema detection and the price projection in one snapshot.
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	query, err := publicCatalogQuery(ctx, tx)
	if err != nil {
		return nil, err
	}
	var hasBinding bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=43)`).Scan(&hasBinding); err != nil {
		return nil, err
	}
	textConfig := `'{}'::jsonb`
	if hasBinding {
		textConfig = `CASE WHEN o.status IN ('draft','unpublished') THEN (` +
			strings.NewReplacer("$1", "o.id", "$2", "p.id").Replace(textPublicationConfigSQL) + `) ELSE '{}'::jsonb END`
	}
	single, err := currentConfigurationAvailable(ctx, tx)
	if err != nil {
		return nil, err
	}
	currentJoin := ``
	currentProjection := `0::bigint, false, NULL::jsonb, false, ''`
	statusFilter := ``
	priceJoin := latestOfferingPriceJoin
	var hasSavedNames bool
	if err := tx.QueryRow(ctx, `SELECT to_regprocedure('public.allocate_saved_model_call_name(uuid,boolean)') IS NOT NULL`).Scan(&hasSavedNames); err != nil {
		return nil, err
	}
	nameProjection := `''::text`
	if hasSavedNames {
		nameProjection = `COALESCE((SELECT n.call_name FROM public.model_public_call_names n WHERE n.offering_id=o.id AND n.is_primary),'')`
	}
	if single {
		statusFilter = ` AND o.status<>'retired'`
		currentJoin = `LEFT JOIN public.model_current_configurations cfg ON cfg.offering_id=o.id`
		currentProjection = `COALESCE(cfg.revision,0), (cfg.endpoint_type IS NOT NULL AND COALESCE(cfg.execution_constraints->>'publication_only','false')<>'true'), cfg.execution_constraints, cfg.specification IS NOT NULL,
			COALESCE(CASE WHEN pinned.id IS NULL THEN cfg.verified_channel_scope ELSE pinned.verified_channel_scope END,'')`
		// Reuse the existing safe projection for fields common to old and current
		// prices. Current rows always win, even when the saved price is incomplete.
		priceJoin = `LEFT JOIN public.price_versions pinned ON pinned.offering_id=cfg.offering_id
			AND pinned.id=(to_jsonb(cfg)->>'price_version_id')::uuid
			AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=76)
		LEFT JOIN LATERAL (
			SELECT cfg.config_token id,cfg.revision version_no,COALESCE(pinned.billing_unit,cfg.billing_unit),
			       COALESCE(pinned.pricing_rule,cfg.pricing_rule),COALESCE(pinned.upstream_reference,cfg.upstream_reference),
			       cfg.updated_at effective_at,NULL::timestamptz retired_at,
			       CASE WHEN pinned.id IS NULL THEN cfg.verified_channel_scope ELSE pinned.verified_channel_scope END verified_channel_scope
			WHERE cfg.offering_id IS NOT NULL
			UNION ALL
			(SELECT id,version_no,billing_unit,pricing_rule,upstream_reference,effective_at,retired_at,verified_channel_scope
			 FROM public.price_versions WHERE offering_id=o.id AND cfg.offering_id IS NULL AND version_no IS NOT NULL ORDER BY version_no DESC LIMIT 1)
		) p(id,version_no,billing_unit,pricing_rule,upstream_reference,effective_at,retired_at,verified_channel_scope) ON true`
	}
	args := []any{now}
	if scope != "" {
		statusFilter += ` AND COALESCE(to_jsonb(o)->>'channel_scope',s.source_scope,'')=$2`
		args = append(args, scope)
	}
	rows, err := tx.Query(ctx, `WITH visible(id, model_id, name, description, capability, parameters, unit, rule, max_points) AS (`+query+`)
		SELECT o.id::text, COALESCE(o.upstream_snapshot_id::text,''), public.offering_legacy_model_key(o.id), `+nameProjection+`, o.upstream_model_id, o.display_name, o.capability,
			`+operatorListingStatus+`, o.listed_at IS NOT NULL, v.id IS NOT NULL, o.published_at IS NOT NULL,
			COALESCE(p.version_no, 0), p.pricing_rule, COALESCE(p.upstream_reference->>'group', ''),
			CASE WHEN COALESCE(p.upstream_reference->>'price_multiplier','')='' THEN COALESCE(fixed.group_name, '') ELSE '' END,
			COALESCE(p.upstream_reference->>'price_multiplier',''), p.upstream_reference->'aicost_billing', COALESCE(p.upstream_reference->'ledger_only'='true'::jsonb,false),
			COALESCE(p.upstream_reference->>'text_wire_protocol',''), COALESCE(a.constraints_json, review.reviewed_constraints),
			COALESCE(review.execution_group, ''), checks.passed, checks.total, `+userInvocationVerified+`, COALESCE(v.description, ''), v.parameters,
			COALESCE(v.unit, ''), COALESCE(v.rule, ''), COALESCE(v.max_points, ''),
			COALESCE(p.id::text,''), COALESCE(p.billing_unit,''), p.upstream_reference, COALESCE(to_jsonb(o)->>'channel_scope',s.source_scope,''),
			COALESCE(o.public_description,''), COALESCE((`+activationPriceProjection+`),false), `+textConfig+`,
			COALESCE(to_jsonb(o)->>'operator_public_description',''), COALESCE(p.upstream_reference->'upstream_spec'->>'description',''), `+currentProjection+`
		FROM public.model_offerings o
		`+currentJoin+`
		LEFT JOIN visible v ON v.id=o.id::text
		LEFT JOIN LATERAL (SELECT id, price_version_id, credential_scope, reviewed_constraints, reviewed_constraints #>> '{aicost_billing,group}' AS execution_group
			FROM public.model_publication_reviews WHERE offering_id=o.id
			ORDER BY reviewed_at DESC, id DESC LIMIT 1) review ON v.id IS NOT NULL
		`+priceJoin+`
		LEFT JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
		`+operatorOfferingActivationJoin(query)+`
		LEFT JOIN LATERAL (`+strings.NewReplacer("$1", "o.upstream_model_id", "$2", "COALESCE(to_jsonb(o)->>'channel_scope',s.source_scope,'')").Replace(fixedAICostGroupQuery)+`) fixed ON true
		CROSS JOIN LATERAL (SELECT count(*) FILTER (WHERE t.test_status='passed') AS passed,
			count(*) FILTER (WHERE t.test_status IN ('passed', 'failed')) AS total
			FROM public.model_tests t
			WHERE t.offering_id=o.id AND t.evidence->>'credential_scope'=COALESCE(o.channel_scope,s.source_scope)
			AND t.evidence->>'upstream_model_id'=o.upstream_model_id) checks
		WHERE (o.upstream_snapshot_id IS NOT NULL OR o.channel_scope='channel:xiaoxiao')`+statusFilter+`
		ORDER BY o.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]OperatorOffering, 0)
	for rows.Next() {
		var item OperatorOffering
		var description, unit, rule, maxPoints string
		var parameters, constraints []byte
		var candidate activationCandidate
		var config textPublicationConfig
		var currentReady, currentTemplate bool
		var currentConstraints []byte
		var currentVerifiedScope string
		if err := rows.Scan(&item.OfferingID, &item.SourceSnapshotID, &item.PublicID, &item.CallName, &item.ModelID, &item.Name,
			&item.Capability, &item.Status, &item.ListedOnly, &item.Available, &item.PreviouslyPublished, &item.Version, &item.Rule,
			&item.Group, &item.FixedGroup, &item.PriceMultiplier, &item.AICostBilling, &item.LedgerOnly, &item.TextWireProtocol, &constraints, &item.ExecutionGroup, &item.TestPassed, &item.TestTotal, &item.UserInvocationVerified, &description, &parameters, &unit, &rule, &maxPoints,
			&item.PriceVersionID, &candidate.Unit, &candidate.SourceJSON, &candidate.Scope, &candidate.Description, &candidate.PriceMatches, &config,
			&item.PublicDescription, &item.UpstreamDescription, &item.CurrentConfigurationRevision, &currentReady, &currentConstraints, &currentTemplate, &currentVerifiedScope); err != nil {
			return nil, err
		}
		candidate.OfferingID, candidate.PriceID, candidate.SnapshotID, candidate.PublicID = item.OfferingID, item.PriceVersionID, item.SourceSnapshotID, item.PublicID
		item.ConfigurationVersion = config.Version
		candidate.Capability, candidate.UpstreamModel, candidate.Name, candidate.PriceNumber, candidate.RuleJSON = item.Capability, item.ModelID, item.Name, item.Version, item.Rule
		prepared, prepareErr := candidate.preparePublication()
		item.PriceReady = prepareErr == nil
		item.CredentialScope = candidate.Scope
		var source PriceSource
		item.ManualSource = json.Unmarshal(candidate.SourceJSON, &source) == nil && source.CatalogVersion == manualCatalogVersion
		item.CanPublish = item.PriceReady && (item.Status == "draft" || item.Status == "unpublished")
		if item.CanPublish && !publicationOnly(prepared.Activation.Constraints) {
			config.applyIfCompatible(&prepared)
		} else if item.Status == "draft" || item.Status == "unpublished" {
			var blocker *ActivationBlocker
			if errors.As(prepareErr, &blocker) {
				item.PublicationIssue = blocker.Reason
			}
		}
		if item.CurrentConfigurationRevision > 0 {
			item.PricePreview = CurrentOperatorPricePreview(CurrentConfiguration{BillingUnit: candidate.Unit, PricingRule: item.Rule,
				UpstreamReference: candidate.SourceJSON, ExecutionConstraints: currentConstraints, VerifiedChannelScope: currentVerifiedScope})
			item.PriceVersionID = "" // The current token is not a model price version.
			item.PriceReady = currentReady
			item.CanPublish = currentReady && (item.Status == "draft" || item.Status == "unpublished")
			item.PublicationIssue = ""
			if !currentReady && !item.Available {
				item.PublicationIssue = "请先保存完整的模型配置和售价。"
			}
			item.ConfigurationVersion = 0
			if currentTemplate {
				item.ConfigurationVersion = item.CurrentConfigurationRevision
			}
			constraints = currentConstraints
			item.XiaoxiaoProvisionalPrice = xiaoxiaoStatementConstraints(currentConstraints)
		} else if single && item.Status != "published" {
			item.CanPublish = false
			item.PublicationIssue = "请先保存模型配置。"
		}
		item.ConnectivityStatus = "untested"
		if item.Available {
			public, available := reviewedPublicModelWithUpscale(item.OfferingID, item.PublicID, item.Name,
				description, item.Capability, parameters, unit, rule, maxPoints, resolvedPublicUpscale(item.ModelID, constraints))
			item.Available = available && !publicationOnly(constraints)
			if item.Available {
				public.API = publishedAPICapabilities(item.Capability, item.ModelID, constraints)
				projectPublicCapabilities(&public, constraints, len(public.Modes) == 1 && public.Modes[0] == videoUpscaleMode)
				item.API = public.API
				item.PublishedCapability = &public
			}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	var policyAvailable bool
	for _, item := range items {
		if item.CredentialScope == XiaoxiaoCatalogScope {
			policyAvailable, err = xiaoxiaoPricePolicyAvailable(ctx, tx)
			if err != nil {
				return nil, err
			}
			break
		}
	}
	var xiaoxiaoObservation xiaoxiaoPriceObservation
	var xiaoxiaoDetails map[string]*XiaoxiaoCatalogDetails
	if policyAvailable {
		xiaoxiaoObservation, err = readXiaoxiaoObservation(ctx, tx)
		if err != nil {
			return nil, ErrCatalogStorage
		}
		xiaoxiaoDetails, err = readXiaoxiaoCatalogDetails(ctx, tx, xiaoxiaoObservation)
		if err != nil {
			return nil, ErrCatalogStorage
		}
	}
	for i := range items {
		item := &items[i]
		if item.CredentialScope != XiaoxiaoCatalogScope {
			continue
		}
		item.XiaoxiaoCatalogDetails = xiaoxiaoDetails[item.ModelID]
		// Listing is independent of runtime readiness. The execution and quote
		// readers continue to require a valid serving projection.
		item.CanPublish = item.Status == "draft" || item.Status == "unpublished"
		item.PublicationIssue = ""
		if policyAvailable {
			policy, err := readXiaoxiaoPolicyRecord(ctx, tx, item.OfferingID)
			if err != nil {
				return nil, err
			}
			if policy.mode == XiaoxiaoPriceFollow {
				item.XiaoxiaoMarkupPercent = policy.markup
				if xiaoxiaoObservation.id != "" {
					if evidence, found := xiaoxiaoObservation.evidence[item.ModelID]; found {
						item.XiaoxiaoCatalogRateEstimates = XiaoxiaoCatalogRateEstimates(evidence, policy.markup)
						if len(item.XiaoxiaoCatalogRateEstimates) == 0 && item.XiaoxiaoCatalogDetails != nil {
							evidence.CatalogRates = item.XiaoxiaoCatalogDetails.Rates
							item.XiaoxiaoCatalogRateEstimates = XiaoxiaoCatalogRateEstimates(evidence, policy.markup)
						}
						item.XiaoxiaoCatalogPriceStale = !xiaoxiaoObservation.fresh()
					}
				}
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.Status == "published" && item.Capability == "text" {
			published, err := NewPublicStore(r.pool).ListPublic(ctx, "", nil, now)
			if err != nil && !errors.Is(err, ErrReviewUnavailable) {
				return nil, err
			}
			attachPublishedTieredEstimates(items, published)
			break
		}
	}
	return items, nil
}

func attachPublishedTieredEstimates(items []OperatorOffering, published []PublicModel) {
	byOffering := make(map[string]*PublicTieredPriceEstimate)
	for _, model := range published {
		if model.Capability == "text" && model.Price.Unit == "tiered" && model.Price.TieredEstimate != nil {
			byOffering[model.OfferingID] = model.Price.TieredEstimate
		}
	}
	for i := range items {
		if items[i].Status == "published" && items[i].Capability == "text" {
			items[i].PublishedTieredEstimate = byOffering[items[i].OfferingID]
		}
	}
}

func operatorOfferingActivationJoin(query string) string {
	if !strings.Contains(query, "JOIN public.model_activation_contracts") {
		return `LEFT JOIN LATERAL (SELECT NULL::jsonb AS constraints_json) a ON true`
	}
	return `LEFT JOIN public.model_activation_contracts a ON a.id=public.current_model_activation_id(o.id,o.upstream_snapshot_id,o.upstream_model_id,o.published_at,$1) AND v.id IS NOT NULL`
}

// Production traffic is operational acceptance, not a publication review. In
// particular, do not insert model_tests rows that would supersede an approval.
const userInvocationVerified = `EXISTS (
	SELECT 1 FROM public.generation_jobs j
	JOIN public.upstream_calls ac ON ac.job_id=j.id AND ac.dispatch_review_id=review.id
	JOIN public.usage_records u ON u.job_id=j.id AND u.upstream_call_id=ac.id
	WHERE j.offering_id=o.id AND j.price_version_id=review.price_version_id
	AND j.api_key_id IS NOT NULL AND j.status='succeeded'
	AND ac.provider='aicost' AND ac.credential_scope=review.credential_scope AND ac.upstream_model_id=o.upstream_model_id
	AND ac.status='succeeded' AND ac.reconciliation_status='matched'
	AND nullif(ac.upstream_request_id,'') IS NOT NULL AND ac.upstream_request_id=j.upstream_request_id
	AND u.source='upstream_log' AND u.reconciliation_status='matched'
	AND u.upstream_request_id=ac.upstream_request_id AND u.upstream_event_id=ac.upstream_request_id
	AND u.user_charged_points=j.charged_points AND j.due_points=j.charged_points AND j.completed_at IS NOT NULL
	AND (j.capability='text' OR nullif(j.result_reference,'') IS NOT NULL)
) OR EXISTS (
 SELECT 1 FROM public.generation_jobs j
 JOIN public.upstream_calls ac ON ac.job_id=j.id
 JOIN public.xiaoxiao_statement_confirmations f ON f.call_id=ac.id
 JOIN public.usage_records u ON u.job_id=j.id AND u.upstream_call_id=ac.id
 WHERE j.offering_id=o.id AND j.price_version_id=COALESCE(
   (SELECT (to_jsonb(cfg_current)->>'price_version_id')::uuid FROM public.model_current_configurations cfg_current WHERE cfg_current.offering_id=o.id),p.id)
 AND j.api_key_id IS NOT NULL AND j.status='succeeded'
 AND ac.provider='xiaoxiao' AND ac.credential_scope='channel:xiaoxiao' AND ac.upstream_model_id=o.upstream_model_id
 AND ac.status='succeeded' AND ac.reconciliation_status='matched'
 AND nullif(ac.upstream_request_id,'') IS NOT NULL AND ac.upstream_request_id=j.upstream_request_id
 AND f.request_id=ac.upstream_request_id AND f.provider_model=ac.upstream_model_id
 AND f.quota_per_cny=ac.xiaoxiao_statement_quota_per_cny
 AND u.source='upstream_log' AND u.reconciliation_status='matched'
 AND u.upstream_request_id=ac.upstream_request_id AND u.upstream_event_id=ac.upstream_request_id
 AND u.user_charged_points=j.charged_points AND j.due_points=j.charged_points AND j.completed_at IS NOT NULL
 AND (j.capability='text' OR nullif(j.result_reference,'') IS NOT NULL)
)`

func (r pgCatalogRepository) setOfferingEnabled(ctx context.Context, operatorID, offeringID string, enabled bool, verify func(context.Context, string, string) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		return setOfferingEnabledTx(ctx, tx, operatorID, offeringID, enabled, verify)
	})
}

func setOfferingEnabledTx(ctx context.Context, tx pgx.Tx, operatorID, offeringID string, enabled bool, verify func(context.Context, string, string) error) error {
	if !enabled {
		return unpublishOfferingTx(ctx, tx, operatorID, offeringID)
	}
	available, err := activationAvailable(ctx, tx)
	if err != nil {
		return err
	}
	if !available {
		return ErrActivationMigrationRequired
	}
	single, err := currentConfigurationAvailable(ctx, tx)
	if err != nil {
		return err
	}
	if single {
		return publishCurrentOfferingTx(ctx, tx, operatorID, offeringID, verify)
	}
	return setOfferingActivatedTx(ctx, tx, operatorID, offeringID, verify)
}

func publishCurrentOfferingTx(ctx context.Context, tx pgx.Tx, operatorID, offeringID string, verify func(context.Context, string, string) error) error {
	var status, scope, model string
	err := tx.QueryRow(ctx, `SELECT o.status,COALESCE(o.channel_scope,r.source_scope,''),o.upstream_model_id
		FROM public.model_offerings o LEFT JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id
		WHERE o.id=$1 FOR UPDATE OF o`, offeringID).Scan(&status, &scope, &model)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCatalogNotFound
	}
	if err != nil || status == "published" {
		return err
	}
	if status != "draft" && status != "unpublished" {
		return ErrOfferingUnavailable
	}
	if scope != XiaoxiaoCatalogScope {
		cfg, err := ReadCurrentConfiguration(ctx, tx, offeringID)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !cfg.HasPublicationContract() {
			return &ActivationBlocker{Reason: "请先保存完整的模型配置和售价，再上架。"}
		}
		if err != nil {
			return err
		}
		if verify != nil {
			if err := verify(ctx, scope, model); err != nil {
				return &catalogVisibilityError{err: err}
			}
		}
	}
	_, err = tx.Exec(ctx, `UPDATE public.model_offerings SET status='published',listed_at=NULL,
		published_at=clock_timestamp(),updated_at=clock_timestamp(),updated_by=$2 WHERE id=$1`, offeringID, operatorID)
	return err
}

// Only published offerings are listed as published. Legacy listing timestamps do not grant access.
const operatorListingStatus = `o.status`

func unpublishOfferingTx(ctx context.Context, tx pgx.Tx, operatorID, offeringID string) error {
	var status string
	var listedOnly bool
	err := tx.QueryRow(ctx, `SELECT status, listed_at IS NOT NULL FROM public.model_offerings
			WHERE id=$1 AND (upstream_snapshot_id IS NOT NULL OR channel_scope='channel:xiaoxiao') FOR UPDATE`, offeringID).Scan(&status, &listedOnly)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCatalogNotFound
	}
	if err != nil {
		return err
	}
	if status != "published" && !listedOnly {
		return nil
	}
	_, err = tx.Exec(ctx, `UPDATE public.model_offerings SET status='unpublished', listed_at=NULL,
			updated_by=$2, updated_at=clock_timestamp() WHERE id=$1`, offeringID, operatorID)
	return err
}

func (r pgCatalogRepository) activeOperator(ctx context.Context, operatorID string) (bool, error) {
	var active bool
	err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators
		WHERE id=$1 AND status='active')`, operatorID).Scan(&active)
	return active, err
}
