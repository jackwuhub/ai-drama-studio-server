package models

import (
	"context"
	"encoding/json"
	"fmt"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

// SeparatePlatformModelConfiguration converts current published settings only.
// Existing job snapshots and immutable price versions remain available to settle
// previously admitted work. No supplier catalog or price is read.
func SeparatePlatformModelConfiguration(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `SELECT o.id::text FROM public.model_offerings o
		JOIN public.model_current_configurations c ON c.offering_id=o.id
		WHERE o.status='published' AND c.specification->>'platform_owned'='true'
		ORDER BY o.id FOR UPDATE OF o,c`)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	for i, id := range ids {
		current, err := ReadCurrentConfiguration(ctx, tx, id)
		if err != nil {
			return i, err
		}
		var rule pricing.Rule
		if json.Unmarshal(current.PricingRule, &rule) != nil {
			return i, fmt.Errorf("%s: missing platform price", id)
		}
		next, err := PrepareEditableConfiguration(ctx, tx, current, current, true)
		if err != nil {
			return i, fmt.Errorf("%s: compile platform settings: %w", id, err)
		}
		if _, err := WriteCurrentConfiguration(ctx, tx, current.SavedBy, current.Revision, next); err != nil {
			return i, fmt.Errorf("%s: save platform settings: %w", id, err)
		}
	}
	return len(ids), nil
}
