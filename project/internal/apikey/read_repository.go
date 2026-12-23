package apikey

import (
	"context"
	"time"

	"ai-drama-studio-server/internal/wallet"
)

// readRepository owns only the SQL projections and scanning of API key reads.
// Its Queryer can be the pool or the caller's transaction for JobSummaries.
type readRepository struct{ q Queryer }

func (r readRepository) modelConfiguration(ctx context.Context, owner, key string) (ModelConfiguration, error) {
	var config ModelConfiguration
	err := r.q.QueryRow(ctx, `SELECT k.model_access_mode, ARRAY(SELECT a.offering_id::text FROM public.api_key_allowed_models a WHERE a.api_key_id=k.id ORDER BY a.offering_id)
		FROM public.api_keys k JOIN public.users u ON u.id=k.user_id WHERE k.id=$1 AND k.user_id=$2 AND u.status='active'`, key, owner).Scan(&config.ModelAccessMode, &config.AllowedOfferingIDs)
	return config, err
}

func (r readRepository) recoverableSecret(ctx context.Context, owner, id string) ([]byte, error) {
	var value []byte
	err := r.q.QueryRow(ctx, `SELECT k.secret_ciphertext FROM public.api_keys k JOIN public.users u ON u.id=k.user_id
		WHERE k.id=$1 AND k.user_id=$2 AND k.status<>'revoked' AND u.status='active' AND k.secret_ciphertext IS NOT NULL`, id, owner).Scan(&value)
	return value, err
}

const listSQL = `SELECT k.id,k.alias,k.key_prefix,k.points_limit::text,k.consumed_points::text,k.reserved_points::text,k.status,k.expires_at,k.created_at,k.model_access_mode,(SELECT count(*) FROM api_key_allowed_models a WHERE a.api_key_id=k.id),
 COALESCE((SELECT sum(` + wallet.EffectiveGenerationChargeSQL + `-j.refunded_points) FROM generation_jobs j
 JOIN wallet_ledger l ON l.entry_type='generation_charge' AND l.source_id=COALESCE(j.reservation_id,j.id) AND l.user_id=j.user_id
 WHERE j.api_key_id=k.id AND l.occurred_at >= $2 AND l.occurred_at < $3),0)::numeric(20,6)::text
 FROM api_keys k WHERE k.user_id=$1 ORDER BY k.created_at DESC,k.id DESC`

func (r readRepository) list(ctx context.Context, userID string, monthStart, nextMonth time.Time) ([]Summary, error) {
	rows, err := r.q.Query(ctx, listSQL, userID, monthStart, nextMonth)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Summary{}
	for rows.Next() {
		var v Summary
		if err = rows.Scan(&v.ID, &v.Alias, &v.Prefix, &v.PointsLimit, &v.ConsumedPoints, &v.ReservedPoints, &v.Status, &v.ExpiresAt, &v.CreatedAt, &v.ModelAccessMode, &v.AllowedModelsCount, &v.ConsumedThisMonth); err != nil {
			return nil, err
		}
		v.UserID = userID
		items = append(items, v)
	}
	return items, rows.Err()
}

const usageOwnerSQL = `SELECT EXISTS(SELECT 1 FROM api_keys WHERE user_id=$1 AND id=$2)`

func (r readRepository) usageOwner(ctx context.Context, userID, keyID string) (bool, error) {
	var exists bool
	err := r.q.QueryRow(ctx, usageOwnerSQL, userID, keyID).Scan(&exists)
	return exists, err
}

const usageSQL = `SELECT j.offering_id::text,count(*)::bigint,COALESCE(sum(` + wallet.EffectiveGenerationChargeSQL + `),0)::numeric(20,6)::text,COALESCE(sum(j.refunded_points),0)::numeric(20,6)::text FROM generation_jobs j WHERE j.user_id=$1 AND j.api_key_id=$2 GROUP BY j.offering_id ORDER BY j.offering_id`

func (r readRepository) usage(ctx context.Context, userID, keyID string) ([]ModelUsage, error) {
	rows, err := r.q.Query(ctx, usageSQL, userID, keyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ModelUsage{}
	for rows.Next() {
		var v ModelUsage
		if err = rows.Scan(&v.OfferingID, &v.Jobs, &v.ChargedPoints, &v.RefundedPoints); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}

var allowedOfferingsSQL = `SELECT m.id::text FROM api_keys k JOIN users u ON u.id=k.user_id
	CROSS JOIN model_offerings m WHERE k.id=$1 AND k.user_id=$2 AND k.status='active' AND u.status='active'
	AND (k.expires_at IS NULL OR k.expires_at>clock_timestamp()) AND m.status='published'
	AND ` + ModelAccessPredicateSQL("m.id") + ` ORDER BY m.id`

func (r readRepository) allowedOfferings(ctx context.Context, userID, keyID string) ([]string, error) {
	rows, err := r.q.Query(ctx, allowedOfferingsSQL, keyID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Ownership is checked separately before querying jobs, without requiring an
// active/unexpired key: revoked and expired keys retain their historical jobs.
const jobSummariesOwnerSQL = `SELECT EXISTS(SELECT 1 FROM public.api_keys WHERE user_id=$1::uuid AND id=$2::uuid)`

const jobSummariesSQL = `SELECT j.id::text,j.offering_id::text,j.capability,j.status,j.created_at,` + wallet.EffectiveGenerationChargeSQL + `::text,j.refunded_points::text
 FROM public.generation_jobs j
WHERE j.user_id=$1::uuid AND j.api_key_id=$2::uuid
AND ($3::timestamptz IS NULL OR (j.created_at,j.id)<($3::timestamptz,$4::uuid))
ORDER BY j.created_at DESC,j.id DESC LIMIT $5`

func (r readRepository) checkJobSummaryOwner(ctx context.Context, userID, keyID string) (bool, error) {
	var exists bool
	err := r.q.QueryRow(ctx, jobSummariesOwnerSQL, userID, keyID).Scan(&exists)
	return exists, err
}

func (r readRepository) jobSummaries(ctx context.Context, userID, keyID string, createdAt *time.Time, id *string, limit int) ([]JobSummary, error) {
	rows, err := r.q.Query(ctx, jobSummariesSQL, userID, keyID, createdAt, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []JobSummary{}
	for rows.Next() {
		var v JobSummary
		if err := rows.Scan(&v.ID, &v.OfferingID, &v.Type, &v.Status, &v.CreatedAt, &v.ChargedPoints, &v.RefundedPoints); err != nil {
			return nil, err
		}
		items = append(items, v)
	}
	return items, rows.Err()
}
