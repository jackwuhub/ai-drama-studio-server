package apikey

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// writeQueryer is shared by the pool and caller-owned transactions. The
// repository owns SQL and projections; Service owns validation and policy.
type writeQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

type writeRepository struct{ q writeQueryer }

func (r writeRepository) updatePointsLimit(ctx context.Context, owner, key string, limit *string) (bool, error) {
	tag, err := r.q.Exec(ctx, `UPDATE public.api_keys SET points_limit=$3::numeric WHERE id=$1 AND user_id=$2 AND status<>'revoked'
		AND ($3::numeric IS NULL OR consumed_points+reserved_points<=$3::numeric)`, key, owner, limit)
	return tag.RowsAffected() == 1, err
}

func (r writeRepository) lockKeyForModels(ctx context.Context, owner, key string) (string, error) {
	var status string
	err := r.q.QueryRow(ctx, `SELECT status FROM public.api_keys WHERE id=$1 AND user_id=$2 FOR UPDATE`, key, owner).Scan(&status)
	return status, err
}

func (r writeRepository) updateModelAccessMode(ctx context.Context, owner, key, mode string) error {
	_, err := r.q.Exec(ctx, `UPDATE public.api_keys SET model_access_mode=$3 WHERE id=$1 AND user_id=$2`, key, owner, mode)
	return err
}

func (r writeRepository) removeUnselectedModels(ctx context.Context, key string, ids []string) error {
	_, err := r.q.Exec(ctx, `DELETE FROM public.api_key_allowed_models WHERE api_key_id=$1 AND NOT (offering_id::text=ANY($2::text[]))`, key, ids)
	return err
}

func (r writeRepository) recoveryAvailable(ctx context.Context) (bool, error) {
	var exists bool
	err := r.q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid='public.api_keys'::regclass AND attname='secret_ciphertext' AND NOT attisdropped)`).Scan(&exists)
	return exists, err
}

func (r writeRepository) saveSecret(ctx context.Context, owner, id string, sealed []byte) error {
	_, err := r.q.Exec(ctx, `UPDATE public.api_keys SET secret_ciphertext=$3 WHERE user_id=$1 AND id=$2`, owner, id, sealed)
	return err
}

func nilWriteQueryer(q writeQueryer) bool {
	if q == nil {
		return true
	}
	v := reflect.ValueOf(q)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

// ModelAccessPredicateSQL takes a trusted SQL UUID expression and assumes the
// API key is aliased as k. Model eligibility and key status are separate checks.
func ModelAccessPredicateSQL(offeringSQL string) string {
	return `(k.model_access_mode='all' OR (k.model_access_mode='allowlist' AND EXISTS(
		SELECT 1 FROM public.api_key_allowed_models a WHERE a.api_key_id=k.id AND a.offering_id=` + offeringSQL + `)))`
}

const (
	lockUserSQL           = `SELECT status FROM users WHERE id=$1 FOR UPDATE`
	countKeysSQL          = `SELECT count(*) FROM api_keys WHERE user_id=$1 AND status <> 'revoked' AND (expires_at IS NULL OR expires_at > clock_timestamp())`
	insertKeySQL          = `INSERT INTO api_keys(id,user_id,alias,key_prefix,secret_hash,points_limit,expires_at,model_access_mode) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING created_at`
	insertAllowedModelSQL = `INSERT INTO api_key_allowed_models(api_key_id,offering_id) VALUES($1,$2)`
	authenticateSQL       = `SELECT k.id,k.user_id,k.alias,k.key_prefix,k.points_limit::text,k.consumed_points::text,k.reserved_points::text,k.status,k.expires_at,k.created_at,k.model_access_mode FROM api_keys k JOIN users u ON u.id=k.user_id WHERE k.secret_hash=$1 AND u.status='active'`
	updateLastUsedSQL     = `UPDATE api_keys SET last_used_at=clock_timestamp() WHERE id=$1`
	softDeleteSQL         = `UPDATE api_keys SET status='revoked',revoked_at=clock_timestamp() WHERE user_id=$1 AND id=$2 AND status <> 'revoked'`
	statusTransitionSQL   = `UPDATE api_keys SET status=$3 WHERE user_id=$1 AND id=$2 AND status=$4 AND (expires_at IS NULL OR expires_at>clock_timestamp())`
	settleSQL             = `UPDATE api_keys SET reserved_points=reserved_points-$3::numeric,consumed_points=consumed_points+$4::numeric WHERE id=$1 AND user_id=$2 AND reserved_points >= $3::numeric`
	releaseSQL            = `UPDATE api_keys SET reserved_points=reserved_points-$3::numeric WHERE id=$1 AND user_id=$2 AND reserved_points >= $3::numeric`
)

var (
	authorizeModelSQL = `WITH eligible(id) AS (` + models.EligibilitySQL + `)
		SELECT EXISTS(SELECT 1 FROM api_keys k JOIN users u ON u.id=k.user_id
		WHERE k.id=$2 AND k.user_id=$3 AND k.status='active'
		AND (k.expires_at IS NULL OR k.expires_at>clock_timestamp()) AND u.status='active'
		AND EXISTS(SELECT 1 FROM eligible e WHERE e.id=$4::uuid::text) AND ` + ModelAccessPredicateSQL("$4::uuid") + `)`
	reserveSQL = `WITH eligible(id) AS (` + models.EligibilitySQL + `)
		UPDATE api_keys k SET reserved_points=k.reserved_points+$5::numeric
		WHERE k.id=$2 AND k.user_id=$3 AND k.status='active'
		AND (k.expires_at IS NULL OR k.expires_at>clock_timestamp())
		AND EXISTS(SELECT 1 FROM users u WHERE u.id=k.user_id AND u.status='active')
		AND (k.points_limit IS NULL OR k.consumed_points+k.reserved_points+$5::numeric<=k.points_limit)
		AND EXISTS(SELECT 1 FROM eligible e WHERE e.id=$4::uuid::text) AND ` + ModelAccessPredicateSQL("$4::uuid")
)

func (r writeRepository) lockUser(ctx context.Context, userID string) (string, error) {
	var status string
	err := r.q.QueryRow(ctx, lockUserSQL, userID).Scan(&status)
	return status, err
}

func (r writeRepository) countKeys(ctx context.Context, userID string) (int, error) {
	var count int
	err := r.q.QueryRow(ctx, countKeysSQL, userID).Scan(&count)
	return count, err
}

func (r writeRepository) insertKey(ctx context.Context, key Key, digest [32]byte) (time.Time, error) {
	var createdAt time.Time
	err := r.q.QueryRow(ctx, insertKeySQL, key.ID, key.UserID, key.Alias, key.Prefix, digest[:], key.PointsLimit, key.ExpiresAt, key.ModelAccessMode).Scan(&createdAt)
	return createdAt, err
}

func (r writeRepository) insertAllowedModel(ctx context.Context, keyID, offeringID string) error {
	_, err := r.q.Exec(ctx, insertAllowedModelSQL, keyID, offeringID)
	return err
}

func (r writeRepository) authenticate(ctx context.Context, digest [32]byte) (Key, error) {
	var k Key
	err := r.q.QueryRow(ctx, authenticateSQL, digest[:]).Scan(&k.ID, &k.UserID, &k.Alias, &k.Prefix, &k.PointsLimit, &k.ConsumedPoints, &k.ReservedPoints, &k.Status, &k.ExpiresAt, &k.CreatedAt, &k.ModelAccessMode)
	return k, err
}

func (r writeRepository) updateLastUsed(ctx context.Context, id string) error {
	_, err := r.q.Exec(ctx, updateLastUsedSQL, id)
	return err
}

func (r writeRepository) authorizeModel(ctx context.Context, now time.Time, keyID, userID, offeringID string) (bool, error) {
	var allowed bool
	eligible, err := models.CurrentEligibilitySQL(ctx, r.q)
	if err != nil {
		return false, err
	}
	err = r.q.QueryRow(ctx, strings.Replace(authorizeModelSQL, models.EligibilitySQL, eligible, 1), now, keyID, userID, offeringID).Scan(&allowed)
	return allowed, err
}

func (r writeRepository) setStatus(ctx context.Context, userID, keyID, from, to string) (int64, error) {
	tag, err := r.q.Exec(ctx, statusTransitionSQL, userID, keyID, to, from)
	return tag.RowsAffected(), err
}

func (r writeRepository) softDelete(ctx context.Context, userID, keyID string) (int64, error) {
	tag, err := r.q.Exec(ctx, softDeleteSQL, userID, keyID)
	return tag.RowsAffected(), err
}

func (r writeRepository) reserve(ctx context.Context, now time.Time, keyID, userID, offeringID, amount string) (int64, error) {
	// Lock before reading assignments so a concurrent configuration update
	// cannot leave this statement evaluating an old allowlist after it waits.
	if _, err := r.lockKeyForModels(ctx, userID, keyID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	eligible, err := models.CurrentEligibilitySQL(ctx, r.q)
	if err != nil {
		return 0, err
	}
	tag, err := r.q.Exec(ctx, strings.Replace(reserveSQL, models.EligibilitySQL, eligible, 1), now, keyID, userID, offeringID, amount)
	return tag.RowsAffected(), err
}

func (r writeRepository) chargePostpay(ctx context.Context, keyID, userID, charged string) (int64, error) {
	tag, err := r.q.Exec(ctx, `UPDATE public.api_keys SET consumed_points=consumed_points+$3::text::numeric
		WHERE id=$1 AND user_id=$2 AND (points_limit IS NULL OR consumed_points+reserved_points+$3::text::numeric<=points_limit)`, keyID, userID, charged)
	return tag.RowsAffected(), err
}

func (r writeRepository) chargeAcceptedXiaoxiao(ctx context.Context, keyID, userID, charged string) (int64, error) {
	// Reuse the settled-liability allowance. It is not part of the admission
	// budget and the database shrinks it as usage or reservations are released.
	tag, err := r.q.Exec(ctx, `UPDATE public.api_keys SET consumed_points=consumed_points+$3::text::numeric,
		settled_ledger_limit_overage=CASE WHEN points_limit IS NULL THEN 0
		ELSE GREATEST(0,consumed_points+reserved_points+$3::text::numeric-points_limit) END
		WHERE id=$1 AND user_id=$2`, keyID, userID, charged)
	return tag.RowsAffected(), err
}

func (r writeRepository) settle(ctx context.Context, keyID, userID, reserved, charged string) (int64, error) {
	tag, err := r.q.Exec(ctx, settleSQL, keyID, userID, reserved, charged)
	return tag.RowsAffected(), err
}

func (r writeRepository) release(ctx context.Context, keyID, userID, reserved string) (int64, error) {
	tag, err := r.q.Exec(ctx, releaseSQL, keyID, userID, reserved)
	return tag.RowsAffected(), err
}
