package auth

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// readQueryer is deliberately limited to non-transactional reads. Queries that
// lock rows (including Refresh's FOR UPDATE) remain with the write transaction.
type readQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type readRepository struct{ q readQueryer }

const (
	userLoginSQL        = `SELECT id::text,account,status,created_at,password_hash FROM users WHERE account_normalized=lower($1)`
	operatorLoginSQL    = `SELECT id::text,account,status,created_at,password_hash FROM operators WHERE account_normalized=lower($1)`
	userSessionSQL      = `SELECT s.revoked_at IS NULL AND s.expires_at>clock_timestamp() AND a.status='active' FROM user_sessions s JOIN users a ON a.id=s.user_id WHERE s.id=$1 AND s.user_id=$2`
	operatorSessionSQL  = `SELECT s.revoked_at IS NULL AND s.expires_at>clock_timestamp() AND a.status='active' FROM operator_sessions s JOIN operators a ON a.id=s.operator_id WHERE s.id=$1 AND s.operator_id=$2`
	userFamilySQL       = `SELECT EXISTS(SELECT 1 FROM user_sessions s JOIN users a ON a.id=s.user_id WHERE s.token_family_id=$1 AND s.user_id=$2 AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp() AND a.status='active')`
	operatorFamilySQL   = `SELECT EXISTS(SELECT 1 FROM operator_sessions s JOIN operators a ON a.id=s.operator_id WHERE s.token_family_id=$1 AND s.operator_id=$2 AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp() AND a.status='active')`
	userIdentitySQL     = `SELECT id::text,account,status,created_at FROM users WHERE id=$1`
	operatorIdentitySQL = `SELECT id::text,account,status,created_at FROM operators WHERE id=$1`
	operatorsSQL        = `SELECT id::text,account,status,created_at FROM operators ORDER BY created_at DESC,id DESC`
)

func (r readRepository) login(ctx context.Context, domain Domain, account string) (Identity, string, error) {
	var query string
	switch domain {
	case User:
		query = userLoginSQL
	case Operator:
		query = operatorLoginSQL
	default:
		return Identity{}, "", ErrUnauthorized
	}
	var i Identity
	var hash string
	err := r.q.QueryRow(ctx, query, account).Scan(&i.ID, &i.Account, &i.Status, &i.CreatedAt, &hash)
	return i, hash, err
}

func (r readRepository) activeSession(ctx context.Context, domain Domain, sid, id string) (bool, error) {
	var query string
	switch domain {
	case User:
		query = userSessionSQL
	case Operator:
		query = operatorSessionSQL
	default:
		return false, ErrUnauthorized
	}
	var valid bool
	err := r.q.QueryRow(ctx, query, sid, id).Scan(&valid)
	return valid, err
}

func (r readRepository) activeFamily(ctx context.Context, domain Domain, family, id string) (bool, error) {
	var query string
	switch domain {
	case User:
		query = userFamilySQL
	case Operator:
		query = operatorFamilySQL
	default:
		return false, ErrUnauthorized
	}
	var valid bool
	err := r.q.QueryRow(ctx, query, family, id).Scan(&valid)
	return valid, err
}

func (r readRepository) identity(ctx context.Context, domain Domain, id string) (Identity, error) {
	var query string
	switch domain {
	case User:
		query = userIdentitySQL
	case Operator:
		query = operatorIdentitySQL
	default:
		return Identity{}, ErrUnauthorized
	}
	var i Identity
	err := r.q.QueryRow(ctx, query, id).Scan(&i.ID, &i.Account, &i.Status, &i.CreatedAt)
	return i, err
}

func (r readRepository) operators(ctx context.Context) ([]Identity, error) {
	rows, err := r.q.Query(ctx, operatorsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Identity, 0)
	for rows.Next() {
		var i Identity
		if err = rows.Scan(&i.ID, &i.Account, &i.Status, &i.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}
