package activation

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Queryer permits the same read repository to use a pool, transaction, or test double.
type Queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type readRepository struct {
	q      Queryer
	keys   *codeKeys
	masked bool
}

const membershipSQL = `SELECT u.status = 'active', e.continuous_expires_at,
		COALESCE(clock_timestamp() < e.continuous_expires_at, false),
		(SELECT count(*) FROM public.activation_redemptions r WHERE r.user_id = u.id)
		FROM public.users u LEFT JOIN public.user_activation_entitlements e ON e.user_id = u.id
		WHERE u.id = $1`

const activeOperatorSQL = `SELECT status = 'active' FROM public.operators WHERE id=$1`

func (r readRepository) membership(ctx context.Context, userID string) (bool, *time.Time, bool, int64, error) {
	rows, err := r.q.Query(ctx, membershipSQL, userID)
	if err != nil {
		return false, nil, false, 0, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, nil, false, 0, err
		}
		return false, nil, false, 0, pgx.ErrNoRows
	}
	var active, entitled bool
	var expiry *time.Time
	var count int64
	if err := rows.Scan(&active, &expiry, &entitled, &count); err != nil {
		return false, nil, false, 0, err
	}
	return active, expiry, entitled, count, rows.Err()
}

func (r readRepository) activeOperator(ctx context.Context, operatorID string) (bool, error) {
	rows, err := r.q.Query(ctx, activeOperatorSQL, operatorID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, err
		}
		return false, pgx.ErrNoRows
	}
	var active bool
	if err := rows.Scan(&active); err != nil {
		return false, err
	}
	return active, rows.Err()
}

const offsetHistorySQL = `SELECT r.id, r.activation_code_id, c.code_prefix, c.duration_option,
		r.user_id, r.queue_position, r.redeemed_at, r.effective_at, r.expires_at
		FROM public.activation_redemptions r JOIN public.activation_codes c ON c.id=r.activation_code_id
		WHERE r.user_id=$1 ORDER BY r.queue_position DESC LIMIT $2 OFFSET $3`

const codesProjectionSQL = `SELECT c.id, c.code_prefix, c.duration_option, c.status, c.intended_user_id,
		r.user_id, r.redeemed_at, c.created_at,
		c.code_ciphertext FROM public.activation_codes c
		LEFT JOIN public.activation_redemptions r ON r.activation_code_id=c.id
		`

const offsetCodesSQL = codesProjectionSQL + `
		ORDER BY c.created_at DESC, c.id DESC LIMIT $1 OFFSET $2`

const cursorHistorySQL = `SELECT r.id, r.activation_code_id, c.code_prefix, c.duration_option,
		r.user_id, r.queue_position, r.redeemed_at, r.effective_at, r.expires_at
		FROM public.activation_redemptions r JOIN public.activation_codes c ON c.id=r.activation_code_id
		WHERE r.user_id=$1 AND ($2::integer IS NULL OR (r.queue_position,r.id)<($2::integer,$3::uuid))
		ORDER BY r.queue_position DESC, r.id DESC LIMIT $4`

const cursorCodesSQL = codesProjectionSQL + `
		WHERE ($1::timestamptz IS NULL OR (c.created_at,c.id)<($1::timestamptz,$2::uuid))
		ORDER BY c.created_at DESC, c.id DESC LIMIT $3`

const maskedCursorCodesSQL = `SELECT c.id, c.code_prefix, c.duration_option, c.status, c.intended_user_id,
		r.user_id, r.redeemed_at, c.created_at, NULL::bytea FROM public.activation_codes c
		LEFT JOIN public.activation_redemptions r ON r.activation_code_id=c.id
		WHERE ($1::timestamptz IS NULL OR (c.created_at,c.id)<($1::timestamptz,$2::uuid))
		ORDER BY c.created_at DESC, c.id DESC LIMIT $3`

func (r readRepository) history(ctx context.Context, userID string, limit, offset int) ([]Redemption, error) {
	rows, err := r.q.Query(ctx, offsetHistorySQL, userID, limit, offset)
	if err != nil {
		return nil, err
	}
	return scanRedemptions(rows)
}

// historyAfter and codesAfter return one extra row for Service's page trimming.
func (r readRepository) historyAfter(ctx context.Context, userID string, position int, id string, limit int) ([]Redemption, error) {
	var afterPosition, afterID any
	if id != "" {
		afterPosition, afterID = position, id
	}
	rows, err := r.q.Query(ctx, cursorHistorySQL, userID, afterPosition, afterID, limit+1)
	if err != nil {
		return nil, err
	}
	return scanRedemptions(rows)
}

func (r readRepository) operatorCodes(ctx context.Context, limit, offset int) ([]CodeRecord, error) {
	rows, err := r.q.Query(ctx, offsetCodesSQL, limit, offset)
	if err != nil {
		return nil, err
	}
	return r.scanCodes(rows)
}

func (r readRepository) visitCodes(ctx context.Context, limit int, emit func(CodeRecord) error) error {
	return r.visitCodesFiltered(ctx, "all", limit, emit)
}

func (r readRepository) visitCodesFiltered(ctx context.Context, status string, limit int, emit func(CodeRecord) error) error {
	rows, err := r.q.Query(ctx, codesProjectionSQL+`WHERE ($2='all' OR c.status=$2) ORDER BY c.created_at DESC, c.id DESC LIMIT $1`, limit, status)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		record, err := r.scanCode(rows)
		if err != nil {
			return err
		}
		if err := emit(record); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (r readRepository) codesAfter(ctx context.Context, created time.Time, id string, limit int) ([]CodeRecord, error) {
	var afterCreated, afterID any
	if id != "" {
		afterCreated, afterID = created, id
	}
	query := cursorCodesSQL
	if r.masked {
		query = maskedCursorCodesSQL
	}
	rows, err := r.q.Query(ctx, query, afterCreated, afterID, limit+1)
	if err != nil {
		return nil, err
	}
	return r.scanCodes(rows)
}

func scanRedemptions(rows pgx.Rows) ([]Redemption, error) {
	defer rows.Close()
	result := make([]Redemption, 0)
	for rows.Next() {
		var record Redemption
		var duration string
		if err := rows.Scan(&record.ID, &record.CodeID, &record.CodePrefix, &duration, &record.UserID,
			&record.QueuePosition, &record.RedeemedAt, &record.EffectiveAt, &record.ExpiresAt); err != nil {
			return nil, err
		}
		record.Duration = Duration(duration)
		result = append(result, record)
	}
	return result, rows.Err()
}

func (r readRepository) scanCodes(rows pgx.Rows) ([]CodeRecord, error) {
	defer rows.Close()
	result := make([]CodeRecord, 0)
	for rows.Next() {
		record, err := r.scanCode(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, record)
	}
	return result, rows.Err()
}

func (r readRepository) scanCode(rows pgx.Rows) (CodeRecord, error) {
	var record CodeRecord
	var duration string
	var ciphertext []byte
	if err := rows.Scan(&record.ID, &record.Prefix, &duration, &record.Status, &record.IntendedUserID,
		&record.RedeemedUserID, &record.RedeemedAt, &record.CreatedAt, &ciphertext); err != nil {
		return CodeRecord{}, err
	}
	if len(ciphertext) != 0 {
		code, err := r.keys.open(record.ID, ciphertext)
		if err != nil {
			return CodeRecord{}, err
		}
		record.Code = code
	}
	record.Duration = Duration(duration)
	return record, nil
}
