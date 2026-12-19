package models

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

const publicReviewAvailabilityQuery = `SELECT to_regclass('public.model_publication_reviews') IS NOT NULL
	AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=3)`

const publishedReviewAvailabilityQuery = `SELECT to_regclass('public.model_publication_reviews') IS NOT NULL
	AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=3)`

type publicModelRow struct {
	offeringID       string
	modelID          string
	name             string
	description      string
	capability       string
	rawParameters    []byte
	unit             string
	rule             string
	maxPoints        string
	priceVersionRule []byte
	publishedAt      time.Time
	constraints      []byte
	legacyAlias      bool
	icon             string
}

type publicReadDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type readRepository struct{ db publicReadDB }

func (r readRepository) publicReviewAvailable(ctx context.Context) (bool, error) {
	var available bool
	if err := r.db.QueryRow(ctx, publicReviewAvailabilityQuery).Scan(&available); err != nil {
		return false, err
	}
	return available, nil
}

func (r readRepository) listPublic(ctx context.Context, now time.Time) ([]publicModelRow, error) {
	query, err := publicCatalogQueryWithPrice(ctx, r.db, true)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, query, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]publicModelRow, 0)
	for rows.Next() {
		var row publicModelRow
		if err := rows.Scan(&row.offeringID, &row.modelID, &row.name, &row.description,
			&row.capability, &row.rawParameters, &row.unit, &row.rule, &row.maxPoints, &row.priceVersionRule, &row.publishedAt, &row.constraints, &row.legacyAlias, &row.icon); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r readRepository) listPublishedReviewGaps(ctx context.Context, now time.Time, limit int) ([]ReviewGap, error) {
	rows, err := r.db.Query(ctx, publishedReviewQuery, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := make([]ReviewGap, 0)
	for rows.Next() {
		var gap ReviewGap
		var snapshot, published, capability, passed, evidence, price bool
		if err := rows.Scan(&gap.OfferingID, &gap.PublicModelID, &snapshot, &published, &capability, &passed, &evidence, &price); err != nil {
			return nil, err
		}
		gap.Missing = reviewMissing(snapshot, published, capability, passed, evidence, price)
		results = append(results, gap)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func (r readRepository) reviewMigrationAvailable(ctx context.Context) (bool, error) {
	var available bool
	err := r.db.QueryRow(ctx, publishedReviewAvailabilityQuery).Scan(&available)
	return available, err
}

func (r readRepository) activeOperator(ctx context.Context, operatorID string) (bool, error) {
	var active bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators
		WHERE id=$1 AND status='active')`, operatorID).Scan(&active)
	return active, err
}
