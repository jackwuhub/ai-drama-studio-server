package creatorinsights

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type repository struct{ q querier }

const keyOwnedSQL = `SELECT EXISTS (SELECT 1 FROM public.api_keys WHERE user_id=$1::uuid AND id=$2::uuid)`

func (r repository) keyOwned(ctx context.Context, owner, keyID string) (bool, error) {
	var owned bool
	err := r.q.QueryRow(ctx, keyOwnedSQL, owner, keyID).Scan(&owned)
	return owned, err
}

// Resolve against the offering registry once; filtering jobs/postings then
// uses the indexed UUID, not a hash expression on each historical row.
const resolveModelFilterSQL = `SELECT id::text FROM public.model_offerings
 WHERE encode(sha256(convert_to($1::uuid::text || ':' || id::text,'UTF8')),'hex')=$2`

func (r repository) resolveModelFilter(ctx context.Context, owner, selector string) (string, error) {
	var id string
	err := r.q.QueryRow(ctx, resolveModelFilterSQL, owner, selector).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// The API-only calls trend counts submissions (one per job), rather than
// individual upstream attempts, retries or observations.
const callDetailsSQL = `SELECT j.id::text,j.created_at,j.id::text,j.offering_id::text,
  k.alias,j.capability,j.status,''::text,''::text
FROM public.generation_jobs j
JOIN public.api_keys k ON k.id=j.api_key_id AND k.user_id=j.user_id
WHERE j.user_id=$1::uuid AND j.created_at >= $2::timestamptz AND j.created_at < $3::timestamptz
  AND j.created_at < statement_timestamp()
   AND ($4::uuid IS NULL OR j.offering_id=$4)
  AND ($5::uuid IS NULL OR j.api_key_id=$5)
  AND ($6::timestamptz IS NULL OR (j.created_at,j.id)<($6,$7::uuid))
ORDER BY j.created_at DESC,j.id DESC LIMIT $8`

// Amount is spend (+charge, -refund): the wallet balance effect is its
// opposite. Both deltas are required for a charge taken from a reserved hold.
// Match audit-backed refunds by successful refund event, job and ledger owner.
// Older/unlinked postings are legitimate wallet events; they contribute only
// to the unfiltered series and are never guessed into a job, key or model.
const pointDetailsSQL = `SELECT l.id::text,l.occurred_at,COALESCE(legacy.id,j.id)::text,COALESCE(legacy.offering_id,j.offering_id)::text,
  k.alias,COALESCE(legacy.capability,j.capability),COALESCE(legacy.status,j.status),
  CASE WHEN l.entry_type='generation_charge' OR (l.entry_type IN ('generation_statement_adjustment','generation_aicost_adjustment') AND l.delta_available+l.delta_reserved<0) THEN 'charge' ELSE 'refund' END,
  (-(l.delta_available+l.delta_reserved))::text
FROM public.wallet_ledger l
LEFT JOIN public.audit_events a ON l.entry_type='generation_refund' AND a.id=l.source_id
  AND a.action='generation.refunded' AND a.resource_type='generation_job' AND a.outcome='succeeded'
LEFT JOIN public.generation_jobs legacy ON l.entry_type='generation_charge' AND legacy.reservation_id=l.source_id AND legacy.user_id=l.user_id
LEFT JOIN public.xiaoxiao_billing_adjustments x ON l.entry_type='generation_statement_adjustment' AND x.id=l.source_id
LEFT JOIN public.generation_jobs j ON legacy.id IS NULL AND j.user_id=l.user_id
  AND j.id=CASE WHEN l.entry_type='generation_charge' THEN l.source_id WHEN l.entry_type='generation_statement_adjustment' THEN x.job_id
   WHEN l.entry_type='generation_aicost_adjustment' THEN (to_jsonb(l)->>'settled_ledger_job_id')::uuid ELSE a.resource_id END
  AND (l.entry_type IN ('generation_refund','generation_statement_adjustment','generation_aicost_adjustment') OR j.reservation_id IS NULL)
LEFT JOIN public.api_keys k ON k.id=COALESCE(legacy.api_key_id,j.api_key_id) AND k.user_id=l.user_id
WHERE l.user_id=$1::uuid AND l.occurred_at >= $2::timestamptz AND l.occurred_at < $3::timestamptz
  AND l.occurred_at < statement_timestamp()
  AND ((l.entry_type='generation_charge' AND l.delta_available+l.delta_reserved<0)
    OR (l.entry_type IN ('generation_statement_adjustment','generation_aicost_adjustment') AND l.delta_available+l.delta_reserved<0)
    OR (l.entry_type IN ('generation_refund','generation_statement_adjustment','generation_aicost_adjustment') AND l.delta_available+l.delta_reserved>0
      AND l.delta_available+l.delta_reserved<'NaN'::numeric))
   AND ($4::uuid IS NULL OR COALESCE(legacy.offering_id,j.offering_id)=$4)
  AND ($5::uuid IS NULL OR k.id=$5)
  AND ($6::timestamptz IS NULL OR (l.occurred_at,l.id)<($6,$7::uuid))
ORDER BY l.occurred_at DESC,l.id DESC LIMIT $8`

type detailRow struct {
	Detail
	rowID string
}

func (r repository) details(ctx context.Context, owner string, q DetailQuery, anchor cursorAnchor) ([]detailRow, error) {
	sql := callDetailsSQL
	if q.Kind == "points" {
		sql = pointDetailsSQL
	}
	var offering, key *string
	if q.OfferingID != "" {
		offering = &q.OfferingID
	}
	if q.KeyID != "" {
		key = &q.KeyID
	}
	rows, err := r.q.Query(ctx, sql, owner, q.Start, q.End, offering, key, anchor.at, anchor.id, q.Limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]detailRow, 0, q.Limit+1)
	for rows.Next() {
		item := detailRow{Detail: Detail{Kind: q.Kind}}
		var job, offeringID, alias, capability, status *string
		if err := rows.Scan(&item.rowID, &item.OccurredAt, &job, &offeringID, &alias, &capability, &status, &item.EntryType, &item.Points); err != nil {
			return nil, err
		}
		item.JobID, item.OfferingID, item.KeyAlias = deref(job), deref(offeringID), deref(alias)
		item.Type, item.Status = deref(capability), deref(status)
		item.OccurredAt = item.OccurredAt.UTC()
		items = append(items, item)
	}
	return items, rows.Err()
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
