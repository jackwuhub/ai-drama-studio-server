package jobs

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type resultRepository struct {
	q ResultRowQuerier
}

func (repo resultRepository) lookup(ctx context.Context, jobID, userID string) pgx.Row {
	return repo.q.QueryRow(ctx, resultLookupSQL, jobID, userID)
}

func (repo resultRepository) lookupMedia(ctx context.Context, jobID, userID string) pgx.Row {
	return repo.q.QueryRow(ctx, resultLookupMediaSQL, jobID, userID)
}
