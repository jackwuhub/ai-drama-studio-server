package models

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

const publicReviewAvailabilityQuery = `SELECT to_regclass('public.model_publication_reviews') IS NOT NULL
	AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=3)`

const publishedReviewAvailabilityQuery = `SELECT to_regclass('public.model_publication_reviews') IS NOT NULL
	AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=3)`

type publicModelRow struct {
	offeringID       string
	modelID          string
	name             string
	description      string
	capability       string
	rawParameters    []byte
	unit             string
	rule             string
	maxPoints        string
	priceVersionRule []byte
	tieredSource     []byte
	publishedAt      time.Time
	constraints      []byte
	legacyAlias      bool
	icon             string
	upstreamModel    string
	publicOverride   *string
}

type publicReadDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type readRepository struct {
	db           publicReadDB
	xiaoxiaoOnly bool
}

const publicCallNamesAvailableSQL = `SELECT to_regprocedure('public.model_public_call_name(text)') IS NOT NULL AND to_regprocedure('public.resolve_model_public_call_name(text)') IS NOT NULL`

func (r readRepository) publicCallNamesAvailable(ctx context.Context) (bool, error) {
	if r.db == nil {
		return false, nil
	}
	var enabled bool
	err := r.db.QueryRow(ctx, publicCallNamesAvailableSQL).Scan(&enabled)
	return enabled, err
}

func (r readRepository) resolveCallName(ctx context.Context, name string) (string, error) {
	var result string
	err := r.db.QueryRow(ctx, `SELECT public.resolve_model_public_call_name($1)`, name).Scan(&result)
	return result, err
}

func (r readRepository) publicCallNames(ctx context.Context, ids []string) (map[string]string, error) {
	return r.readPublicCallNames(ctx, `SELECT id, public.model_public_call_name(id) FROM (SELECT DISTINCT unnest($1::text[]) AS id) models`, ids)
}

const offeringCallNamesAvailableSQL = `SELECT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=72)`

const offeringIDByCallNameSQL = `SELECT n.offering_id::text FROM public.model_public_call_names n WHERE n.call_name=$1`

// The exact registered name is the only external lookup key. Read the legacy
// fingerprint input alongside the UUID, never resolve requests by that input.
const acceptedModelSQL = `SELECT o.id::text,public.offering_legacy_model_key(o.id),n.call_name,
	o.upstream_model_id,COALESCE(o.channel_scope,s.source_scope,'')
	FROM public.model_public_call_names n JOIN public.model_offerings o ON o.id=n.offering_id
	LEFT JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
	WHERE n.call_name=$1`

func (r readRepository) resolveAcceptedModel(ctx context.Context, name string) (target AcceptedModel, rawModel, scope string, err error) {
	err = r.db.QueryRow(ctx, acceptedModelSQL, name).Scan(&target.OfferingID, &target.LegacyID, &target.CallName, &rawModel, &scope)
	return
}

func (r readRepository) offeringIDByCallName(ctx context.Context, name string) (string, error) {
	var offeringID string
	err := r.db.QueryRow(ctx, offeringIDByCallNameSQL, name).Scan(&offeringID)
	return offeringID, err
}

const offeringCallNamesSQL = `SELECT offering_id::text, call_name FROM public.model_public_call_names
	WHERE offering_id=ANY(($1::text[])::uuid[]) AND is_primary`

const legacyOfferingCallNamesSQL = `SELECT id::text, public.model_public_call_name(public.offering_legacy_model_key(id)) FROM public.model_offerings
	WHERE id=ANY(($1::text[])::uuid[])`

const preCallNamesOfferingSQL = `SELECT id::text, public.offering_legacy_model_key(id) FROM public.model_offerings
	WHERE id=ANY(($1::text[])::uuid[])`

func (r readRepository) offeringCallNamesAvailable(ctx context.Context) (bool, error) {
	var available bool
	err := r.db.QueryRow(ctx, offeringCallNamesAvailableSQL).Scan(&available)
	return available, err
}

func (r readRepository) readPublicCallNames(ctx context.Context, query string, ids []string) (map[string]string, error) {
	rows, err := r.db.Query(ctx, query, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]string, len(ids))
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		result[id] = name
	}
	return result, rows.Err()
}

func (r readRepository) publicReviewAvailable(ctx context.Context) (bool, error) {
	var available bool
	if err := r.db.QueryRow(ctx, publicReviewAvailabilityQuery).Scan(&available); err != nil {
		return false, err
	}
	return available, nil
}

const publicOfferingIDFilter = ` AND o.id=($2::text)::uuid`
const legacyPublicModelIDFilter = ` AND o.id=public.offering_id_for_legacy_model_key($2)`

// Resolve registered names (including aliases) in the same snapshot as
// offering eligibility. Internal IDs are not candidates in this predicate.
const publicCallNameFilter = ` AND o.id=(SELECT n.offering_id FROM public.model_public_call_names n WHERE n.call_name=$2)`

func (r readRepository) listPublic(ctx context.Context, now time.Time, filter, input string) ([]publicModelRow, error) {
	predicate := filter
	if r.xiaoxiaoOnly {
		predicate += xiaoxiaoRuntimeScopeSQL(ctx, `o.channel_scope`)
	}
	// User-facing reads never fall back to an activation or review snapshot.
	query := currentConfigurationPublicQuery(ctx, true) + ` AND c.specification->>'platform_owned'='true'` + predicate + publicModelOrder
	args := []any{now}
	if filter != "" {
		args = append(args, input)
	}
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]publicModelRow, 0)
	for rows.Next() {
		var row publicModelRow
		if err := rows.Scan(&row.offeringID, &row.modelID, &row.name, &row.description,
			&row.capability, &row.rawParameters, &row.unit, &row.rule, &row.maxPoints, &row.priceVersionRule, &row.publishedAt, &row.constraints, &row.legacyAlias, &row.icon, &row.upstreamModel, &row.tieredSource, &row.publicOverride); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r readRepository) listPublishedReviewGaps(ctx context.Context, now time.Time, limit int) ([]ReviewGap, error) {
	rows, err := r.db.Query(ctx, publishedReviewQuery, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := make([]ReviewGap, 0)
	for rows.Next() {
		var gap ReviewGap
		var snapshot, published, capability, passed, evidence, price bool
		if err := rows.Scan(&gap.OfferingID, &gap.PublicModelID, &snapshot, &published, &capability, &passed, &evidence, &price); err != nil {
			return nil, err
		}
		gap.Missing = reviewMissing(snapshot, published, capability, passed, evidence, price)
		results = append(results, gap)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func (r readRepository) reviewMigrationAvailable(ctx context.Context) (bool, error) {
	var available bool
	err := r.db.QueryRow(ctx, publishedReviewAvailabilityQuery).Scan(&available)
	return available, err
}

func (r readRepository) activeOperator(ctx context.Context, operatorID string) (bool, error) {
	var active bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators
		WHERE id=$1 AND status='active')`, operatorID).Scan(&active)
	return active, err
}
