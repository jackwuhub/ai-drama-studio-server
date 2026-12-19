package models

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// eligibilityRepository reads the persisted evidence gate through the exact
// Queryer supplied by the caller; key writes can pass their transaction so the
// final eligibility statement observes that transaction's database snapshot.
type eligibilityRepository struct{ db EligibilityReader }

const reviewAvailabilityQuery = `SELECT to_regclass('public.model_publication_reviews') IS NOT NULL
	AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=3)`

func (r eligibilityRepository) available(ctx context.Context) (bool, error) {
	var available bool
	err := r.db.QueryRow(ctx, reviewAvailabilityQuery).Scan(&available)
	return available, err
}

func (r eligibilityRepository) publicRows(ctx context.Context, now time.Time) (pgx.Rows, error) {
	query, err := publicCatalogQuery(ctx, r.db)
	if err != nil {
		return nil, err
	}
	return r.db.Query(ctx, query, now)
}
