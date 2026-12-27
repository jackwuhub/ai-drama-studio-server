package models

import (
	"context"
	"encoding/json"
	"fmt"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

// AdoptPublishedXiaoxiaoReferences imports only previously authorized, saved
// reference terms. It never uses a fresh catalog quote to change a sale.
// The migration transaction owns the locks and the immutable price writes.
func AdoptPublishedXiaoxiaoReferences(ctx context.Context, tx pgx.Tx) (int, int, error) {
	rows, err := tx.Query(ctx, `SELECT o.id::text FROM public.model_offerings o
		JOIN public.model_current_configurations c ON c.offering_id=o.id
		JOIN public.price_versions p ON p.id=c.price_version_id AND p.offering_id=o.id
		WHERE o.status='published' AND p.upstream_reference->>'provider'='xiaoxiao'
		  AND p.upstream_reference->>'model_id'=o.upstream_model_id
		ORDER BY o.id FOR UPDATE OF o,c`)
	if err != nil {
		return 0, 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	updated, pending := 0, 0
	for _, id := range ids {
		current, err := ReadCurrentConfiguration(ctx, tx, id)
		if err != nil {
			return updated, pending, err
		}
		var source PriceSource
		if strictJSON(current.UpstreamReference, &source) != nil {
			return updated, pending, fmt.Errorf("%s: invalid saved price source", id)
		}
		if source.PlatformReferenceRule != nil || source.BillingMode != BillingXiaoxiaoStatement {
			continue
		}
		policy, err := readXiaoxiaoPolicyRecord(ctx, tx, id)
		if err != nil {
			return updated, pending, err
		}
		reference := matchingSavedXiaoxiaoReference(current, source, policy)
		if reference == nil {
			// Preserve the live price when historical evidence cannot prove
			// the original reference. An operator can review it later.
			pending++
			continue
		}
		source.PlatformReferenceRule = reference
		current.UpstreamReference, err = json.Marshal(source)
		if err != nil {
			return updated, pending, err
		}
		// The normal save trigger creates an immutable version with the same
		// sale rule. Execution, billing mode and historical versions are kept.
		if _, err := WriteCurrentConfiguration(ctx, tx, current.SavedBy, current.Revision, current); err != nil {
			return updated, pending, fmt.Errorf("%s: %w", id, err)
		}
		updated++
	}
	return updated, pending, nil
}

func matchingSavedXiaoxiaoReference(current CurrentConfiguration, source PriceSource, policy xiaoxiaoPolicyRecord) *pricing.Rule {
	if policy.mode != XiaoxiaoPriceFollow || policy.basis == nil ||
		source.BillingMode != BillingXiaoxiaoStatement || source.PlatformReferenceRule != nil {
		return nil
	}
	var sale pricing.Rule
	if strictJSON(current.PricingRule, &sale) != nil || string(sale.Unit) != current.BillingUnit {
		return nil
	}
	// Use the percentage frozen with the serving price, even if the live
	// policy has subsequently changed. Verify the complete sale rule.
	expected, ok := xiaoxiaoFollowRule(policy.basis.Rule, source.XiaoxiaoStatementMarkup)
	if !ok || !equalXiaoxiaoRules(expected, sale) {
		return nil
	}
	reference := policy.basis.Rule
	return &reference
}
