package invitation

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Queryer is the narrow read dependency shared by pools and transactions.
type Queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type readRepository struct{ q Queryer }

func (r readRepository) listCodes(ctx context.Context, ownerID string, c pageCursor, count int) ([]Code, error) {
	rows, err := r.q.Query(ctx, `SELECT c.id,c.code_prefix,c.note,c.status,c.created_at,
	 (SELECT count(*) FROM public.referral_bindings r WHERE r.invite_code_id=c.id)
	 FROM public.invite_codes c WHERE c.owner_user_id=$1 AND (c.created_at,c.id) < ($2,$3::uuid)
	 ORDER BY c.created_at DESC,c.id DESC LIMIT $4`, ownerID, c.At, c.ID, count)
	if err != nil {
		return nil, fmt.Errorf("list invitation codes: %w", err)
	}
	defer rows.Close()
	items := make([]Code, 0, count)
	for rows.Next() {
		var item Code
		if err = rows.Scan(&item.ID, &item.Prefix, &item.Note, &item.Status, &item.CreatedAt, &item.InvitedCount); err != nil {
			return items, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r readRepository) listReferrals(ctx context.Context, ownerID string, c pageCursor, count int) ([]Referral, error) {
	rows, err := r.q.Query(ctx, `SELECT u.id,u.account,r.bound_at FROM public.referral_bindings r JOIN public.users u ON u.id=r.invited_user_id
	 WHERE r.inviter_user_id=$1 AND (r.bound_at,r.invited_user_id)<($2,$3::uuid)
	 ORDER BY r.bound_at DESC,r.invited_user_id DESC LIMIT $4`, ownerID, c.At, c.ID, count)
	if err != nil {
		return nil, fmt.Errorf("list direct referrals: %w", err)
	}
	defer rows.Close()
	items := make([]Referral, 0, count)
	for rows.Next() {
		var item Referral
		if err = rows.Scan(&item.UserID, &item.Account, &item.BoundAt); err != nil {
			return items, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r readRepository) listAdminReferrals(ctx context.Context, account string, from, to *time.Time, c pageCursor, count int) ([]AdminReferral, error) {
	rows, err := r.q.Query(ctx, `SELECT p.id,p.account,u.id,u.account,r.bound_at FROM public.referral_bindings r
	 JOIN public.users p ON p.id=r.inviter_user_id JOIN public.users u ON u.id=r.invited_user_id
	 WHERE ($1='' OR p.account_normalized=lower($1)) AND ($2::timestamptz IS NULL OR r.bound_at >= $2)
	 AND ($3::timestamptz IS NULL OR r.bound_at < $3)
	 AND (r.bound_at,r.invited_user_id)<($4,$5::uuid)
	 ORDER BY r.bound_at DESC,r.invited_user_id DESC LIMIT $6`, account, from, to, c.At, c.ID, count)
	if err != nil {
		return nil, fmt.Errorf("list admin referrals: %w", err)
	}
	defer rows.Close()
	items := make([]AdminReferral, 0, count)
	for rows.Next() {
		var item AdminReferral
		if err = rows.Scan(&item.UpstreamUserID, &item.UpstreamAccount, &item.DownstreamUserID, &item.DownstreamAccount, &item.BoundAt); err != nil {
			return items, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
