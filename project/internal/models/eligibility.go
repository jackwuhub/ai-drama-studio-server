package models

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// EligibilityReader works with either a pool or a transaction. Key creation
// and reservation must check the same persisted review as the public catalog.
type EligibilityReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// EligibilitySQL is the catalog's complete persisted evidence predicate. It
// can be embedded in an authorization statement so a final write rechecks
// eligibility in the same PostgreSQL statement snapshot.
// This legacy fallback cannot authorize new platform-owned AICost channels.
const EligibilitySQL = publicModelColumns + publicModelEligibility + ` AND r.credential_scope<>'` + AICostCatalogScope + `'` + publicModelOrder

// EligibleIDs returns only requested offering UUIDs whose current evidence is
// sufficient for the public catalog. It deliberately reuses the public query
// and its Go-side validation, rather than treating published as an approval.
// A missing review migration fails closed, even if offerings are published.
func EligibleIDs(ctx context.Context, db EligibilityReader, requested []string, now time.Time) (map[string]bool, error) {
	eligible := make(map[string]bool)
	if db == nil || now.IsZero() {
		return eligible, ErrReviewUnavailable
	}
	repo := eligibilityRepository{db: db}
	available, err := repo.available(ctx)
	if err != nil {
		return eligible, ErrReviewUnavailable
	}
	if !available {
		return eligible, ErrReviewUnavailable
	}
	wanted := make(map[string]bool, len(requested))
	for _, id := range requested {
		wanted[id] = true
	}
	rows, err := repo.publicRows(ctx, now, requested)
	if err != nil {
		return eligible, ErrReviewUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var offeringID, modelID, name, description, capability, unit, rule, maxPoints string
		var parameters, constraints []byte
		var priceRule, tieredSource []byte
		var publishedAt time.Time
		var legacyAlias bool
		var icon, upstreamModel string
		var publicOverride *string
		if err := rows.Scan(&offeringID, &modelID, &name, &description, &capability,
			&parameters, &unit, &rule, &maxPoints, &priceRule, &publishedAt, &constraints, &legacyAlias, &icon, &upstreamModel, &tieredSource, &publicOverride); err != nil {
			return nil, ErrReviewUnavailable
		}
		if len(requested) == 0 || wanted[offeringID] {
			if _, ok := reviewedPublicModelWithUpscale(offeringID, modelID, name, description, capability, parameters, unit, rule, maxPoints,
				resolvedPublicUpscale(upstreamModel, constraints)); ok {
				eligible[offeringID] = true
			}
		}
	}
	if rows.Err() != nil {
		return nil, ErrReviewUnavailable
	}
	return eligible, nil
}
