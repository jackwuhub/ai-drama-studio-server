package jobs

import (
	"context"
	"errors"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

// XiaoxiaoCostTarget binds panel evidence to the original dispatch. It is not
// an API projection and never includes user content or credentials.
type XiaoxiaoCostTarget struct {
	Xiaoxiao  bool   `json:"-"`
	Conflict  bool   `json:"-"`
	RequestID string `json:"-"`
	TaskID    string `json:"-"`
	ModelID   string `json:"-"`
}

// Use the original call's provider, scope, model and IDs, never the current
// offering or a job-only ID. A nonempty job mirror with no matching call ID,
// a multicall job, or a reused task ID makes the target ambiguous.
const xiaoxiaoCostTargetSQL = `SELECT
 COALESCE(c.provider='xiaoxiao' AND c.credential_scope=$2,false),
 COALESCE((NULLIF(j.upstream_request_id,'') IS NOT NULL AND j.upstream_request_id IS DISTINCT FROM c.upstream_request_id)
 OR (NULLIF(j.upstream_task_id,'') IS NOT NULL AND j.upstream_task_id IS DISTINCT FROM c.upstream_task_id)
 OR EXISTS (SELECT 1 FROM public.upstream_calls other WHERE other.job_id=j.id AND other.sequence_no<>1)
 OR (NULLIF(c.upstream_task_id,'') IS NOT NULL AND EXISTS (
   SELECT 1 FROM public.upstream_calls other WHERE other.id<>c.id AND other.provider=c.provider
   AND other.credential_scope=c.credential_scope AND other.upstream_task_id=c.upstream_task_id)),false),
 COALESCE(c.upstream_request_id,''),COALESCE(c.upstream_task_id,''),COALESCE(c.upstream_model_id,'')
 FROM public.generation_jobs j LEFT JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE j.id=$1::uuid`

func (r readRepository) xiaoxiaoCostTarget(ctx context.Context, id string) (XiaoxiaoCostTarget, error) {
	var target XiaoxiaoCostTarget
	err := r.q.QueryRow(ctx, xiaoxiaoCostTargetSQL, id, models.XiaoxiaoCatalogScope).Scan(
		&target.Xiaoxiao, &target.Conflict, &target.RequestID, &target.TaskID, &target.ModelID)
	return target, err
}

// XiaoxiaoCostTarget reads only stored identifiers for an operator session.
func (s *Service) XiaoxiaoCostTarget(ctx context.Context, id string) (XiaoxiaoCostTarget, error) {
	if !validID(id) || !s.Available() {
		return XiaoxiaoCostTarget{}, ErrInvalid
	}
	target, err := (readRepository{q: s.reader()}).xiaoxiaoCostTarget(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return XiaoxiaoCostTarget{}, ErrNotFound
	}
	return target, err
}
