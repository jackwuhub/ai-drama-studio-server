package models

import (
	"bytes"
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ProjectSavedPlatformConfigurations is used by migration 124. It reads the
// saved specifications and prices, and changes only their execution projection
// and editor revision. The caller owns the transaction.
func ProjectSavedPlatformConfigurations(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT o.id::text,o.capability,COALESCE(o.channel_scope,s.source_scope,''),o.upstream_model_id
		FROM public.model_offerings o JOIN public.model_current_configurations c ON c.offering_id=o.id
		LEFT JOIN public.model_source_receipts s ON s.id=o.upstream_snapshot_id
		WHERE o.status='published' AND c.specification->>'platform_owned'='true' ORDER BY o.id FOR UPDATE OF o,c`)
	if err != nil {
		return err
	}
	var candidates []activationCandidate
	for rows.Next() {
		var c activationCandidate
		if err := rows.Scan(&c.OfferingID, &c.Capability, &c.Scope, &c.UpstreamModel); err != nil {
			rows.Close()
			return err
		}
		candidates = append(candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range candidates {
		current, err := ReadCurrentConfiguration(ctx, tx, c.OfferingID)
		if err != nil {
			return err
		}
		// Unpriced legacy offerings have no executable price to project.
		// Preserve their existing configuration until an operator sets a price.
		if !hasPlatformPrice(current.PricingRule) {
			continue
		}
		source, err := savedPlatformPriceSource(current.UpstreamReference)
		if err != nil {
			return fmt.Errorf("%s: invalid saved price source", c.OfferingID)
		}
		p, err := preparePlatformExecution(c, current, current, source)
		if err != nil {
			return fmt.Errorf("%s: %w", c.OfferingID, err)
		}
		_, err = tx.Exec(ctx, `UPDATE public.model_current_configurations SET
			endpoint_type=$2,execution_constraints=$3::jsonb,public_parameters=$4::jsonb,
			public_price_rule=NULLIF($5,''),max_points=NULLIF($6,'')::numeric,
			revision=revision+1,config_token=gen_random_uuid(),updated_at=clock_timestamp()
			WHERE offering_id=$1`, c.OfferingID, p.Activation.Endpoint, p.Activation.Constraints, p.params, p.publicRule, p.Activation.MaxPoints)
		if err != nil {
			return fmt.Errorf("%s: %w", c.OfferingID, err)
		}
	}
	return nil
}

func hasPlatformPrice(raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) != 0 && !bytes.Equal(raw, []byte("null"))
}

func savedPlatformPriceSource(raw []byte) (PriceSource, error) {
	var source PriceSource
	raw = bytes.TrimSpace(raw)
	// Fixed platform prices may have no upstream reference.
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return source, nil
	}
	err := strictJSON(raw, &source)
	return source, err
}

// Platform-owned specifications are populated from the saved editor data.
// Supplier catalog descriptions do not determine the selected parameters.
