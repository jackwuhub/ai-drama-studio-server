package models

import (
	"context"
	"errors"
	"strings"
	"time"

	"ai-drama-studio-server/internal/pricing"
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
	setOfferingEnabled(context.Context, string, string, bool, func(context.Context, string, string) error) error
}

type pgCatalogRepository struct{ pool *pgxpool.Pool }

func (r pgCatalogRepository) snapshotScope(ctx context.Context, snapshotID string) (string, error) {
	var scope string
	err := r.pool.QueryRow(ctx, `SELECT source_scope FROM public.upstream_catalog_snapshots
		WHERE id=$1 AND fetch_status='succeeded'`, snapshotID).Scan(&scope)
	return scope, err
}

func (r pgCatalogRepository) insertSnapshot(ctx context.Context, id string, snapshot Snapshot) (string, error) {
	var storedID string
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-catalog:' || $1, 0))`, snapshot.SourceScope); err != nil {
			return err
		}
		var previousID string
		var samePayload, olderObservation bool
		err := tx.QueryRow(ctx, `SELECT id::text, payload = $2::jsonb, GREATEST(fetched_at,
			(SELECT observed_at FROM public.aicost_catalog_observations WHERE source_scope=$1)) >= $3
			FROM public.upstream_catalog_snapshots WHERE source_scope=$1 AND fetch_status='succeeded'
			ORDER BY fetched_at DESC, id DESC LIMIT 1`, snapshot.SourceScope, []byte(snapshot.Payload), snapshot.FetchedAt).
			Scan(&previousID, &samePayload, &olderObservation)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if olderObservation && !samePayload {
			return ErrCatalogSnapshotStale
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
	return storedID, err
}

func (r pgCatalogRepository) listOperatorSummaries(ctx context.Context, limit int) ([]CatalogSummary, error) {
	rows, err := r.pool.Query(ctx, `WITH latest AS (
		SELECT id, catalog_version, source_scope, payload_sha256, payload, fetched_at
		FROM public.upstream_catalog_snapshots WHERE fetch_status='succeeded'
		ORDER BY fetched_at DESC, id DESC LIMIT $1
	), primary_snapshot AS (
		SELECT id, catalog_version, source_scope, payload_sha256, payload, fetched_at
		FROM public.upstream_catalog_snapshots WHERE fetch_status='succeeded' AND source_scope=$2
		ORDER BY fetched_at DESC, id DESC LIMIT 1
	), summaries AS (
		SELECT latest.*, false AS pinned FROM latest WHERE id NOT IN (SELECT id FROM primary_snapshot)
		UNION ALL SELECT primary_snapshot.*, true AS pinned FROM primary_snapshot
	)
	SELECT id::text, COALESCE(catalog_version,''), source_scope, payload_sha256,
		jsonb_array_length(payload->'data'->'models'), fetched_at
	FROM (
		SELECT * FROM summaries ORDER BY pinned DESC, fetched_at DESC, id DESC LIMIT $1
	) selected ORDER BY fetched_at DESC, id DESC`, limit, AICostPrimaryScope)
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
			WHERE c.acknowledged_at IS NULL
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
	out.Changes = diffCatalogModels(previous, current)
	return out, nil
}

type catalogSnapshotQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func latestDistinctSnapshots(ctx context.Context, queryer catalogSnapshotQueryer) (catalogSnapshotPair, error) {
	var pair catalogSnapshotPair
	err := queryer.QueryRow(ctx, `WITH latest AS (
		SELECT id, payload, fetched_at FROM public.upstream_catalog_snapshots
		WHERE fetch_status='succeeded' AND source_scope=$1 ORDER BY fetched_at DESC, id DESC LIMIT 1
	)
	SELECT latest.id::text, previous.id::text, latest.payload, previous.payload
	FROM latest LEFT JOIN LATERAL (
		SELECT id, payload FROM public.upstream_catalog_snapshots
		WHERE fetch_status='succeeded' AND source_scope=$1
		AND (fetched_at, id) < (latest.fetched_at, latest.id) AND payload <> latest.payload
		ORDER BY fetched_at DESC, id DESC LIMIT 1
	) previous ON true`, AICostPrimaryScope).Scan(&pair.currentID, &pair.previousID, &pair.currentPayload, &pair.previousPayload)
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
		return ErrCatalogNotFound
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

// All versions participate so retiring a price does not release the model's group.
const fixedAICostGroupQuery = `SELECT p.upstream_reference->>'group' AS group_name
	FROM public.model_offerings candidate JOIN public.price_versions p ON p.offering_id=candidate.id
	WHERE candidate.upstream_model_id = $1 AND p.upstream_reference->>'provider'='aicost'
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
		// Take the model lock before checking versions so a concurrent first save is visible.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-price-group:' || $1, 0))`, input.ModelID); err != nil {
			return err
		}
		var scope string
		if err := tx.QueryRow(ctx, `SELECT source_scope FROM public.upstream_catalog_snapshots
			WHERE id=$1 AND fetch_status='succeeded'`, source.SnapshotID).Scan(&scope); err != nil {
			return err
		}
		if !MatchesAICostExitScope(scope, input.Capability, source.Group) {
			return ErrPriceGroupConflict
		}
		if source.PriceMultiplier == "" {
			var fixedGroup string
			err := tx.QueryRow(ctx, fixedAICostGroupQuery, input.ModelID).Scan(&fixedGroup)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if fixedGroup != "" && source.Group != fixedGroup {
				return ErrPriceGroupConflict
			}
		} else if scope != AICostPrimaryScope {
			return ErrPriceGroupConflict
		}
		if input.ExpectedVersion == 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO public.model_offerings
				(id, upstream_snapshot_id, public_model_id, upstream_model_id, display_name, capability, created_by, updated_by)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$7) ON CONFLICT (public_model_id) DO NOTHING`,
				offeringID, source.SnapshotID, publicModelID, input.ModelID, input.DisplayName, input.Capability, operatorID); err != nil {
				return err
			}
		}
		// Serializes edits for this public ID, including edits racing with publication.
		var storedModel, storedCapability string
		err = tx.QueryRow(ctx, `SELECT id::text, upstream_model_id, capability FROM public.model_offerings
			WHERE public_model_id=$1 AND status IN ('draft', 'unpublished') FOR UPDATE`,
			publicModelID).Scan(&offeringID, &storedModel, &storedCapability)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPriceDraftConflict
		}
		if err != nil {
			return err
		}
		if storedModel != input.ModelID || storedCapability != input.Capability {
			return ErrPriceDraftConflict
		}
		var current int
		var replay bool
		var previousBilling *AICostBilling
		var previousWire string
		err = tx.QueryRow(ctx, `SELECT p.version_no, p.upstream_reference->'aicost_billing', COALESCE(p.upstream_reference->>'text_wire_protocol',''),
			p.retired_at IS NULL AND p.created_by=$2 AND o.display_name=$3
			AND p.pricing_rule=$4::jsonb AND p.upstream_reference=$5::jsonb
			FROM public.price_versions p JOIN public.model_offerings o ON o.id=p.offering_id
			WHERE p.offering_id=$1 ORDER BY p.version_no DESC LIMIT 1`,
			offeringID, operatorID, input.DisplayName, input.Rule, source).Scan(&current, &previousBilling, &previousWire, &replay)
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
		if scope == AICostPrimaryScope {
			// Replays above still return the saved offer after a catalog refresh.
			// Check what the operator saw, even when the new price retains an
			// older evidence snapshot with an identical model specification.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('aicost-catalog:' || $1, 0))`, scope); err != nil {
				return err
			}
			var latestID string
			if err := tx.QueryRow(ctx, `SELECT id::text FROM public.upstream_catalog_snapshots
				WHERE source_scope=$1 AND fetch_status='succeeded' ORDER BY fetched_at DESC,id DESC LIMIT 1`, scope).Scan(&latestID); err != nil {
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
		// The immutability trigger compares retirement against its own clock.
		// Use the same boundary for the new version so the effective periods meet.
		var boundary time.Time
		err = tx.QueryRow(ctx, `UPDATE public.price_versions
			SET retired_at=GREATEST(clock_timestamp() + interval '1 second', effective_at + interval '1 microsecond')
			WHERE offering_id=$1 AND retired_at IS NULL RETURNING retired_at`, offeringID).Scan(&boundary)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var effectiveAt *time.Time
		if err == nil {
			effectiveAt = &boundary
		}
		if _, err := tx.Exec(ctx, `UPDATE public.model_offerings SET upstream_snapshot_id=$2, listed_at=NULL,
			display_name=$3, updated_by=$4, updated_at=clock_timestamp() WHERE id=$1`,
			offeringID, source.SnapshotID, input.DisplayName, operatorID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.price_versions
			(id, offering_id, version_no, billing_unit, pricing_rule, upstream_reference, currency_or_unit, effective_at, created_by)
			VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,'points',COALESCE($7::timestamptz,clock_timestamp()),$8)`,
			versionID, offeringID, current+1, string(input.Rule.Unit), input.Rule, source, effectiveAt, operatorID); err != nil {
			return err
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
	err := db.QueryRow(ctx, `SELECT o.id::text, o.public_model_id, o.display_name, o.capability,
		p.id::text, p.version_no, p.pricing_rule, p.upstream_reference, p.created_at
		FROM public.model_offerings o JOIN public.price_versions p ON p.offering_id=o.id
		WHERE o.public_model_id=$1 AND o.status IN ('draft', 'unpublished')
		AND p.retired_at IS NULL AND p.upstream_reference->>'provider'='aicost'`, publicModelID).
		Scan(&draft.OfferingID, &draft.PublicModelID, &draft.DisplayName, &draft.Capability,
			&draft.VersionID, &draft.Version, &draft.Rule, &draft.Source, &draft.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PriceDraft{}, ErrCatalogNotFound
	}
	return draft, err
}

func (r pgCatalogRepository) listOfferings(ctx context.Context, now time.Time) ([]OperatorOffering, error) {
	query, err := publicCatalogQuery(ctx, r.pool)
	if err != nil {
		return nil, err
	}
	rows, err := r.pool.Query(ctx, `WITH visible(id, model_id, name, description, capability, parameters, unit, rule, max_points) AS (`+query+`)
		SELECT o.id::text, o.upstream_snapshot_id::text, o.public_model_id, o.upstream_model_id, o.display_name, o.capability,
			`+operatorListingStatus+`, o.listed_at IS NOT NULL, v.id IS NOT NULL,
			COALESCE(p.version_no, 0), p.pricing_rule, COALESCE(p.upstream_reference->>'group', ''),
			CASE WHEN COALESCE(p.upstream_reference->>'price_multiplier','')='' THEN COALESCE(fixed.group_name, '') ELSE '' END,
			COALESCE(p.upstream_reference->>'price_multiplier',''), p.upstream_reference->'aicost_billing', COALESCE(p.upstream_reference->'ledger_only'='true'::jsonb,false),
			COALESCE(p.upstream_reference->>'text_wire_protocol',''), COALESCE(a.constraints_json, review.reviewed_constraints),
			COALESCE(review.execution_group, ''), checks.passed, checks.total, `+userInvocationVerified+`, COALESCE(v.description, ''), v.parameters,
			COALESCE(v.unit, ''), COALESCE(v.rule, ''), COALESCE(v.max_points, '')
		FROM public.model_offerings o
		LEFT JOIN visible v ON v.id=o.id::text
		LEFT JOIN LATERAL (SELECT id, price_version_id, credential_scope, reviewed_constraints, reviewed_constraints #>> '{aicost_billing,group}' AS execution_group
			FROM public.model_publication_reviews WHERE offering_id=o.id
			ORDER BY reviewed_at DESC, id DESC LIMIT 1) review ON v.id IS NOT NULL
		LEFT JOIN LATERAL (SELECT version_no, pricing_rule, upstream_reference
			FROM public.price_versions WHERE offering_id=o.id
			ORDER BY version_no DESC LIMIT 1) p ON true
		`+operatorOfferingActivationJoin(query)+`
		LEFT JOIN LATERAL (`+strings.Replace(fixedAICostGroupQuery, "$1", "o.upstream_model_id", 1)+`) fixed ON true
		CROSS JOIN LATERAL (SELECT count(*) FILTER (WHERE t.test_status='passed') AS passed,
			count(*) FILTER (WHERE t.test_status IN ('passed', 'failed')) AS total
			FROM public.model_tests t
			JOIN public.upstream_catalog_snapshots s ON s.id=o.upstream_snapshot_id
			WHERE t.offering_id=o.id AND t.evidence->>'credential_scope'=s.source_scope
			AND t.evidence->>'upstream_model_id'=o.upstream_model_id) checks
		WHERE o.upstream_snapshot_id IS NOT NULL
		ORDER BY o.public_model_id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]OperatorOffering, 0)
	for rows.Next() {
		var item OperatorOffering
		var description, unit, rule, maxPoints string
		var parameters, constraints []byte
		if err := rows.Scan(&item.OfferingID, &item.SourceSnapshotID, &item.PublicID, &item.ModelID, &item.Name,
			&item.Capability, &item.Status, &item.ListedOnly, &item.Available, &item.Version, &item.Rule,
			&item.Group, &item.FixedGroup, &item.PriceMultiplier, &item.AICostBilling, &item.LedgerOnly, &item.TextWireProtocol, &constraints, &item.ExecutionGroup, &item.TestPassed, &item.TestTotal, &item.UserInvocationVerified, &description, &parameters, &unit, &rule, &maxPoints); err != nil {
			return nil, err
		}
		if item.Available {
			_, item.Available = reviewedPublicModel(item.OfferingID, item.PublicID, item.Name,
				description, item.Capability, parameters, unit, rule, maxPoints)
			if item.Available {
				item.API = apiCapabilities(item.Capability, constraints)
			}
		}
		items = append(items, item)
	}
	return items, rows.Err()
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
)`

func (r pgCatalogRepository) setOfferingEnabled(ctx context.Context, operatorID, offeringID string, enabled bool, verify func(context.Context, string, string) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if enabled {
			available, err := activationAvailable(ctx, tx)
			if err != nil {
				return err
			}
			if !available {
				return ErrActivationMigrationRequired
			}
			return setOfferingActivatedTx(ctx, tx, operatorID, offeringID, verify)
		}
		return setOfferingEnabledTx(ctx, tx, operatorID, offeringID, enabled)
	})
}

// Only published offerings are listed as published. Legacy listing timestamps do not grant access.
const operatorListingStatus = `o.status`

var errActivationUnavailable = errors.New("offering activation requires current reviewed evidence")

func setOfferingEnabledTx(ctx context.Context, tx pgx.Tx, operatorID, offeringID string, enabled bool) error {
	var status, publicID, capability string
	var listedOnly bool
	err := tx.QueryRow(ctx, `SELECT status, public_model_id, capability, listed_at IS NOT NULL FROM public.model_offerings
			WHERE id=$1 AND upstream_snapshot_id IS NOT NULL FOR UPDATE`, offeringID).Scan(&status, &publicID, &capability, &listedOnly)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCatalogNotFound
	}
	if err != nil {
		return err
	}
	if !enabled {
		if status != "published" && !listedOnly {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE public.model_offerings SET status='unpublished', listed_at=NULL,
				updated_by=$2, updated_at=clock_timestamp() WHERE id=$1`, offeringID, operatorID)
		return err
	}
	if status == "retired" {
		return ErrOfferingUnavailable
	}
	if err := requireListingPrice(ctx, tx, offeringID); err != nil {
		return err
	}
	// Roll back the approval and publication together if activation fails.
	activation, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	err = activateReviewedOffering(ctx, activation, operatorID, offeringID, status, publicID, capability)
	if err == nil {
		return activation.Commit(ctx)
	}
	if rollbackErr := activation.Rollback(ctx); rollbackErr != nil {
		return rollbackErr
	}
	if errors.Is(err, errActivationUnavailable) {
		return ErrOfferingUnavailable
	}
	return err
}

func requireListingPrice(ctx context.Context, tx pgx.Tx, offeringID string) error {
	var unit string
	var ruleJSON []byte
	err := tx.QueryRow(ctx, `SELECT billing_unit, pricing_rule FROM public.price_versions
		WHERE offering_id=$1 AND retired_at IS NULL AND effective_at<=clock_timestamp() FOR SHARE`, offeringID).Scan(&unit, &ruleJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOfferingUnavailable
	}
	if err != nil {
		return err
	}
	var rule pricing.Rule
	if strictJSON(ruleJSON, &rule) != nil || hasDuplicateJSONKeys(ruleJSON) || string(rule.Unit) != unit {
		return ErrOfferingUnavailable
	}
	if err := validateListingRule(rule); err != nil {
		return ErrOfferingUnavailable
	}
	return nil
}

func activateReviewedOffering(ctx context.Context, tx pgx.Tx, operatorID, offeringID, status, publicID, capability string) error {
	if err := checkQuoteAvailability(ctx, tx); err != nil {
		if errors.Is(err, ErrReviewUnavailable) {
			return errActivationUnavailable
		}
		return err
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	readPublishedPrice := func(lock bool) error {
		if capability == "text" {
			_, _, err := ReadTextPrice(ctx, tx, publicID, now)
			return err
		}
		if lock {
			_, _, _, err := ReadReservationQuoteModel(ctx, tx, publicID, now)
			return err
		}
		_, _, _, err := readQuoteModel(ctx, tx, publicID, now)
		return err
	}
	if status == "published" {
		if err := readPublishedPrice(true); !errors.Is(err, ErrReviewUnavailable) {
			return err
		}
	}
	if err := recordPublicationEvidence(ctx, tx, operatorID, offeringID, now); err != nil {
		if errors.Is(err, ErrReviewConflict) {
			return errActivationUnavailable
		}
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE public.model_offerings SET status='published', listed_at=NULL,
			published_at=clock_timestamp(), updated_by=$2, updated_at=clock_timestamp() WHERE id=$1`, offeringID, operatorID)
	var dbError *pgconn.PgError
	if errors.As(err, &dbError) && dbError.Code == "P0001" && dbError.Routine == "exec_stmt_raise" &&
		dbError.Message == "model publication requires matching approved review and current evidence" {
		return errActivationUnavailable
	}
	if err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	err = readPublishedPrice(false)
	if errors.Is(err, ErrReviewUnavailable) {
		return errActivationUnavailable
	}
	return err
}

func (r pgCatalogRepository) activeOperator(ctx context.Context, operatorID string) (bool, error) {
	var active bool
	err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators
		WHERE id=$1 AND status='active')`, operatorID).Scan(&active)
	return active, err
}
