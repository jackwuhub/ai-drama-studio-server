package tempassets

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

type statusReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func JobStates(db statusReader) JobState {
	return func(ctx context.Context, job string) (string, error) {
		var state string
		err := db.QueryRow(ctx, "SELECT status FROM public.generation_jobs WHERE id=$1", job).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return "missing", nil
		}
		if err != nil {
			return "", ErrUnavailable
		}
		return state, nil
	}
}
