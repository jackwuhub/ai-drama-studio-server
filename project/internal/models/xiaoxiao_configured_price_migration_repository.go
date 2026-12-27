package models

import (
	"context"
	"encoding/json"
	"fmt"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

// AdoptXiaoxiaoConfiguredPrices retains the complete saved platform tariff,
// including its dimensions and additions. Only future admissions change.
func AdoptXiaoxiaoConfiguredPrices(ctx context.Context, tx pgx.Tx) (int, error) {
	if err := LockXiaoxiaoOperatorPricing(ctx, tx); err != nil {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT o.id::text,o.upstream_model_id,o.capability,o.status
		FROM public.model_offerings o JOIN public.model_current_configurations c ON c.offering_id=o.id
		JOIN public.price_versions p ON p.id=c.price_version_id AND p.offering_id=o.id
		WHERE o.channel_scope='channel:xiaoxiao' AND p.upstream_reference->>'billing_mode'='xiaoxiao_statement'
		AND o.status IN ('published','draft','unpublished') ORDER BY o.id FOR UPDATE OF o,c`)
	if err != nil {
		return 0, err
	}
	type target struct{ id, model, capability, status string }
	var targets []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.model, &t.capability, &t.status); err != nil {
			rows.Close()
			return 0, err
		}
		targets = append(targets, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	updated := 0
	for _, t := range targets {
		current, err := ReadCurrentConfiguration(ctx, tx, t.id)
		if err != nil {
			return updated, err
		}
		// Unpublished legacy templates need an operator to save the platform
		// configuration first. They must not be published with statement pricing.
		if !platformOwnedSpecification(current.Specification) {
			if t.status == "published" {
				return updated, fmt.Errorf("%s: published configuration is not platform owned", t.id)
			}
			continue
		}
		var sale pricing.Rule
		if strictJSON(current.PricingRule, &sale) != nil || validateListingRule(sale) != nil {
			return updated, fmt.Errorf("%s: invalid saved platform price", t.id)
		}
		var source PriceSource
		if strictJSON(current.UpstreamReference, &source) != nil {
			return updated, fmt.Errorf("%s: invalid saved price source", t.id)
		}
		if _, valid := source.XiaoxiaoStatementPercent(); !valid {
			return updated, fmt.Errorf("%s: invalid statement terms", t.id)
		}
		// The platform rule is used for the hold and provisional charge.
		// The statement remains authoritative for final settlement.
		source.XiaoxiaoCatalogVideoRates, source.XiaoxiaoCatalogVideoTariffs = nil, nil
		source.XiaoxiaoCatalogTokenTiers = nil
		source.PlatformConfiguredSettlement = true
		next := current
		next.UpstreamReference, err = json.Marshal(source)
		if err == nil {
			next, err = PrepareEditableConfiguration(ctx, tx, current, next, true)
		}
		if err != nil {
			return updated, fmt.Errorf("%s: prepare configured price: %v", t.id, err)
		}
		saved, err := WriteCurrentConfiguration(ctx, tx, current.SavedBy, current.Revision, next)
		if err != nil {
			return updated, fmt.Errorf("%s: save configured price: %w", t.id, err)
		}
		policy, err := readXiaoxiaoPolicyRecord(ctx, tx, t.id)
		if err != nil {
			return updated, err
		}
		policy.basis = nil
		if err := writeXiaoxiaoPolicyRecord(ctx, tx, saved, policy.mode, policy); err != nil {
			return updated, fmt.Errorf("%s: save pricing policy: %w", t.id, err)
		}
		updated++
	}
	return updated, nil
}
