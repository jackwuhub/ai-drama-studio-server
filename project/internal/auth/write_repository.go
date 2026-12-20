package auth

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// writeQueryer is implemented by both the pool and pgx.Tx. The caller chooses
// the transaction boundary; no repository method starts or commits one.
type writeQueryer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type writeRepository struct{ q writeQueryer }

const (
	registerUserSQL      = `INSERT INTO users(id,account,account_normalized,password_hash) VALUES($1::uuid,$2::varchar,lower($2::varchar),$3::text) RETURNING status,created_at`
	walletInsertSQL      = `INSERT INTO wallets(user_id) VALUES($1)`
	createOperatorSQL    = `INSERT INTO operators(id,account,account_normalized,password_hash,created_by) VALUES($1::uuid,$2::varchar,lower($2::varchar),$3::text,$4::uuid) RETURNING status,created_at`
	bootstrapOperatorSQL = `INSERT INTO operators(id,account,account_normalized,password_hash) VALUES($1::uuid,$2::varchar,lower($2::varchar),$3::text) RETURNING status,created_at`
	bootstrapLockSQL     = `SELECT pg_advisory_xact_lock(16768401)`
	bootstrapExistsSQL   = `SELECT EXISTS(SELECT 1 FROM operators)`
	renameOperatorSQL    = `UPDATE operators SET account=$2::varchar,account_normalized=lower($2::varchar),updated_at=clock_timestamp() WHERE id=$1::uuid`
	userIssueSQL         = `INSERT INTO user_sessions(id,user_id,refresh_token_hash,token_family_id,expires_at)
		SELECT $1,id,$3,$4,clock_timestamp()+interval '30 days' FROM users WHERE id=$2 AND status='active' FOR SHARE`
	nativeUserIssueSQL = `INSERT INTO user_sessions(id,user_id,refresh_token_hash,token_family_id,expires_at)
		SELECT $1,id,$3,$4,'infinity'::timestamptz FROM users WHERE id=$2 AND status='active' FOR SHARE`
	operatorIssueSQL = `INSERT INTO operator_sessions(id,operator_id,refresh_token_hash,token_family_id,expires_at)
		SELECT $1,id,$3,$4,clock_timestamp()+interval '30 days' FROM operators WHERE id=$2 AND status='active' FOR SHARE`
	userRefreshLockSQL         = `SELECT s.id::text,s.user_id::text,s.token_family_id::text,s.revoked_at,s.expires_at,a.status FROM user_sessions s JOIN users a ON a.id=s.user_id WHERE s.refresh_token_hash=$1 FOR UPDATE OF s`
	operatorRefreshLockSQL     = `SELECT s.id::text,s.operator_id::text,s.token_family_id::text,s.revoked_at,s.expires_at,a.status FROM operator_sessions s JOIN operators a ON a.id=s.operator_id WHERE s.refresh_token_hash=$1 FOR UPDATE OF s`
	userRefreshOwnerSQL        = `SELECT a.status FROM users a JOIN user_sessions s ON a.id=s.user_id WHERE s.refresh_token_hash=$1 FOR UPDATE OF a`
	operatorRefreshOwnerSQL    = `SELECT a.status FROM operators a JOIN operator_sessions s ON a.id=s.operator_id WHERE s.refresh_token_hash=$1 FOR UPDATE OF a`
	userFamilyRevokeSQL        = `UPDATE user_sessions SET revoked_at=clock_timestamp() WHERE token_family_id=$1 AND revoked_at IS NULL`
	operatorFamilyRevokeSQL    = `UPDATE operator_sessions SET revoked_at=clock_timestamp() WHERE token_family_id=$1 AND revoked_at IS NULL`
	userOldRevokeSQL           = `UPDATE user_sessions SET revoked_at=clock_timestamp(),last_used_at=clock_timestamp() WHERE id=$1`
	operatorOldRevokeSQL       = `UPDATE operator_sessions SET revoked_at=clock_timestamp(),last_used_at=clock_timestamp() WHERE id=$1`
	userRotateSQL              = `INSERT INTO user_sessions(id,user_id,refresh_token_hash,token_family_id,expires_at) VALUES($1,$2,$3,$4,$5)`
	operatorRotateSQL          = `INSERT INTO operator_sessions(id,operator_id,refresh_token_hash,token_family_id,expires_at) VALUES($1,$2,$3,$4,$5)`
	userRefreshIdentitySQL     = `SELECT account,status,created_at FROM users WHERE id=$1`
	operatorRefreshIdentitySQL = `SELECT account,status,created_at FROM operators WHERE id=$1`
	userLogoutSQL              = `UPDATE user_sessions SET revoked_at=clock_timestamp() WHERE id=$1 AND refresh_token_hash=$2 AND revoked_at IS NULL`
	operatorLogoutSQL          = `UPDATE operator_sessions SET revoked_at=clock_timestamp() WHERE id=$1 AND refresh_token_hash=$2 AND revoked_at IS NULL`
	userPasswordLockSQL        = `SELECT password_hash FROM users WHERE id=$1 FOR UPDATE`
	operatorPasswordLockSQL    = `SELECT password_hash FROM operators WHERE id=$1 FOR UPDATE`
	userPasswordUpdateSQL      = `UPDATE users SET password_hash=$2,password_changed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`
	operatorPasswordUpdateSQL  = `UPDATE operators SET password_hash=$2,password_changed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`
	userPasswordRevokeSQL      = `UPDATE user_sessions SET revoked_at=clock_timestamp() WHERE user_id=$1 AND revoked_at IS NULL`
	operatorPasswordRevokeSQL  = `UPDATE operator_sessions SET revoked_at=clock_timestamp() WHERE operator_id=$1 AND revoked_at IS NULL`
)

func (r writeRepository) register(ctx context.Context, id, account, hash string) (Identity, error) {
	i := Identity{ID: id, Account: account}
	err := r.q.QueryRow(ctx, registerUserSQL, id, account, hash).Scan(&i.Status, &i.CreatedAt)
	return i, err
}
func (r writeRepository) wallet(ctx context.Context, id string) error {
	_, err := r.q.Exec(ctx, walletInsertSQL, id)
	return err
}
func (r writeRepository) issue(ctx context.Context, domain Domain, sid, id string, digest []byte, family string, web bool) error {
	var sql string
	switch domain {
	case User:
		sql = userIssueSQL
		if !web {
			sql = nativeUserIssueSQL
		}
	case Operator:
		sql = operatorIssueSQL
	default:
		return ErrUnauthorized
	}
	tag, err := r.q.Exec(ctx, sql, sid, id, digest, family)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrUnauthorized
	}
	return err
}

type refreshSession struct {
	sid, id, family, status string
	revoked                 *time.Time
	expiry                  pgtype.Timestamptz
}

func (r writeRepository) refreshLock(ctx context.Context, domain Domain, digest []byte) (refreshSession, error) {
	var sql string
	switch domain {
	case User:
		sql = userRefreshLockSQL
	case Operator:
		sql = operatorRefreshLockSQL
	default:
		return refreshSession{}, ErrUnauthorized
	}
	var s refreshSession
	err := r.q.QueryRow(ctx, sql, digest).Scan(&s.sid, &s.id, &s.family, &s.revoked, &s.expiry, &s.status)
	return s, err
}
func (r writeRepository) refreshOwner(ctx context.Context, domain Domain, digest []byte) error {
	var sql string
	switch domain {
	case User:
		sql = userRefreshOwnerSQL
	case Operator:
		sql = operatorRefreshOwnerSQL
	default:
		return ErrUnauthorized
	}
	var status string
	if err := r.q.QueryRow(ctx, sql, digest).Scan(&status); err != nil {
		return sessionLookupError(err)
	}
	if status != "active" {
		return ErrUnauthorized
	}
	return nil
}
func (r writeRepository) revokeFamily(ctx context.Context, domain Domain, family string) error {
	var sql string
	switch domain {
	case User:
		sql = userFamilyRevokeSQL
	case Operator:
		sql = operatorFamilyRevokeSQL
	default:
		return ErrUnauthorized
	}
	_, err := r.q.Exec(ctx, sql, family)
	return err
}
func (r writeRepository) revokeOld(ctx context.Context, domain Domain, sid string) error {
	var sql string
	switch domain {
	case User:
		sql = userOldRevokeSQL
	case Operator:
		sql = operatorOldRevokeSQL
	default:
		return ErrUnauthorized
	}
	_, err := r.q.Exec(ctx, sql, sid)
	return err
}
func (r writeRepository) rotate(ctx context.Context, domain Domain, sid, id string, digest []byte, family string, expiry pgtype.Timestamptz) error {
	var sql string
	switch domain {
	case User:
		sql = userRotateSQL
	case Operator:
		sql = operatorRotateSQL
	default:
		return ErrUnauthorized
	}
	_, err := r.q.Exec(ctx, sql, sid, id, digest, family, expiry)
	return err
}
func (r writeRepository) refreshIdentity(ctx context.Context, domain Domain, id string) (Identity, error) {
	var sql string
	switch domain {
	case User:
		sql = userRefreshIdentitySQL
	case Operator:
		sql = operatorRefreshIdentitySQL
	default:
		return Identity{}, ErrUnauthorized
	}
	i := Identity{ID: id}
	err := r.q.QueryRow(ctx, sql, id).Scan(&i.Account, &i.Status, &i.CreatedAt)
	return i, err
}
func (r writeRepository) logout(ctx context.Context, domain Domain, sid string, digest []byte) (pgconn.CommandTag, error) {
	var sql string
	switch domain {
	case User:
		sql = userLogoutSQL
	case Operator:
		sql = operatorLogoutSQL
	default:
		return pgconn.CommandTag{}, ErrUnauthorized
	}
	return r.q.Exec(ctx, sql, sid, digest)
}
func (r writeRepository) passwordLock(ctx context.Context, domain Domain, id string) (string, error) {
	var sql string
	switch domain {
	case User:
		sql = userPasswordLockSQL
	case Operator:
		sql = operatorPasswordLockSQL
	default:
		return "", ErrUnauthorized
	}
	var hash string
	err := r.q.QueryRow(ctx, sql, id).Scan(&hash)
	return hash, err
}
func (r writeRepository) passwordUpdate(ctx context.Context, domain Domain, id, hash string) error {
	var sql string
	switch domain {
	case User:
		sql = userPasswordUpdateSQL
	case Operator:
		sql = operatorPasswordUpdateSQL
	default:
		return ErrUnauthorized
	}
	_, err := r.q.Exec(ctx, sql, id, hash)
	return err
}
func (r writeRepository) passwordRevoke(ctx context.Context, domain Domain, id string) error {
	var sql string
	switch domain {
	case User:
		sql = userPasswordRevokeSQL
	case Operator:
		sql = operatorPasswordRevokeSQL
	default:
		return ErrUnauthorized
	}
	_, err := r.q.Exec(ctx, sql, id)
	return err
}
func (r writeRepository) rename(ctx context.Context, id, account string) error {
	_, err := r.q.Exec(ctx, renameOperatorSQL, id, account)
	return err
}
func (r writeRepository) createOperator(ctx context.Context, id, account, hash, creator string) (Identity, error) {
	i := Identity{ID: id, Account: account}
	err := r.q.QueryRow(ctx, createOperatorSQL, id, account, hash, creator).Scan(&i.Status, &i.CreatedAt)
	return i, err
}
func (r writeRepository) bootstrapLock(ctx context.Context) error {
	_, err := r.q.Exec(ctx, bootstrapLockSQL)
	return err
}
func (r writeRepository) bootstrapExists(ctx context.Context) (bool, error) {
	var exists bool
	err := r.q.QueryRow(ctx, bootstrapExistsSQL).Scan(&exists)
	return exists, err
}
func (r writeRepository) bootstrapOperator(ctx context.Context, id, account, hash string) (Identity, error) {
	i := Identity{ID: id, Account: account}
	err := r.q.QueryRow(ctx, bootstrapOperatorSQL, id, account, hash).Scan(&i.Status, &i.CreatedAt)
	return i, err
}

func lockOperatorStatuses(ctx context.Context, q readQueryer, actorID, targetID string) (map[string]string, error) {
	rows, err := q.Query(ctx, `SELECT id::text,status FROM operators WHERE id IN ($1,$2) ORDER BY id FOR UPDATE`, actorID, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	statuses := make(map[string]string, 2)
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			return nil, err
		}
		statuses[id] = status
	}
	return statuses, rows.Err()
}

func (r writeRepository) disableOperator(ctx context.Context, id string) error {
	_, err := r.q.Exec(ctx, `UPDATE operators SET status='disabled',updated_at=clock_timestamp() WHERE id=$1`, id)
	return err
}
