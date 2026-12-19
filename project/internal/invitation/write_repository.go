package invitation

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type writeQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

type writeRepository struct{ q writeQueryer }

const bindCodeSQL = `SELECT id, owner_user_id FROM public.invite_codes WHERE code_hash=$1 AND status='active' FOR SHARE`

func (r writeRepository) lookupActiveCode(ctx context.Context, hash []byte, codeID, ownerID *string) error {
	return r.q.QueryRow(ctx, bindCodeSQL, hash).Scan(codeID, ownerID)
}

func (r writeRepository) insertBinding(ctx context.Context, invitedID, ownerID, codeID string) error {
	_, err := r.q.Exec(ctx, `INSERT INTO public.referral_bindings (invited_user_id, inviter_user_id, invite_code_id) VALUES ($1,$2,$3)`, invitedID, ownerID, codeID)
	return err
}

func (r writeRepository) insertCode(ctx context.Context, id, ownerID string, hash []byte, prefix string, note *string, createdAt *time.Time) error {
	return r.q.QueryRow(ctx, `INSERT INTO public.invite_codes(id,owner_user_id,code_hash,code_prefix,note) VALUES($1,$2,$3,$4,$5) RETURNING created_at`, id, ownerID, hash, prefix, note).Scan(createdAt)
}
