package models

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// Compare only public directory fields and advertised prices. Runtime execution
// evidence and platform price policies may change independently.
func xiaoxiaoNoticeFields(raw json.RawMessage, price XiaoxiaoPriceEvidence) map[string]json.RawMessage {
	var row map[string]json.RawMessage
	_ = json.Unmarshal(raw, &row)
	fields := map[string]json.RawMessage{}
	for _, key := range []string{"catalog_category", "description", "endpoint", "parameters", "pricing_cny"} {
		if value := row[key]; len(value) != 0 {
			fields[key] = value
		}
	}
	if price.RawPrice != "" || len(price.CatalogRates) > 0 {
		fields["pricing_cny"], _ = json.Marshal(struct {
			Raw   string                   `json:"raw_price,omitempty"`
			Rates []XiaoxiaoAdvertisedRate `json:"rates,omitempty"`
		}{price.RawPrice, price.CatalogRates})
	}
	return fields
}

func xiaoxiaoCatalogNotices(previous, current Snapshot, oldPrices, prices map[string]XiaoxiaoPriceEvidence) []CatalogModelChange {
	out := []CatalogModelChange{}
	for model, raw := range current.Models {
		old, existed := previous.Models[model]
		before := map[string]json.RawMessage{}
		if existed {
			before = xiaoxiaoNoticeFields(old, oldPrices[model])
		}
		after := xiaoxiaoNoticeFields(raw, prices[model])
		keys := map[string]bool{}
		for key := range before {
			keys[key] = true
		}
		for key := range after {
			keys[key] = true
		}
		fields := []CatalogFieldChange{}
		for key := range keys {
			if !equalCatalogJSON(before[key], after[key]) {
				fields = append(fields, CatalogFieldChange{Field: key, Before: before[key], After: after[key]})
			}
		}
		if existed && len(fields) == 0 {
			continue
		}
		sort.Slice(fields, func(i, j int) bool { return fields[i].Field < fields[j].Field })
		kind := "changed"
		if !existed {
			kind = "added"
		}
		out = append(out, CatalogModelChange{SourceScope: XiaoxiaoCatalogScope, Kind: kind, ModelID: model, Fields: fields})
	}
	// A complete accepted directory can omit a previously advertised model.
	// Report the upstream removal without changing any platform offering.
	for model, raw := range previous.Models {
		if _, exists := current.Models[model]; exists {
			continue
		}
		before := xiaoxiaoNoticeFields(raw, oldPrices[model])
		fields := make([]CatalogFieldChange, 0, len(before))
		for key, value := range before {
			fields = append(fields, CatalogFieldChange{Field: key, Before: value})
		}
		sort.Slice(fields, func(i, j int) bool { return fields[i].Field < fields[j].Field })
		out = append(out, CatalogModelChange{SourceScope: XiaoxiaoCatalogScope, Kind: "removed", ModelID: model, Fields: fields})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModelID < out[j].ModelID })
	return out
}

func xiaoxiaoChangeNoticesAvailable(ctx context.Context, db catalogSnapshotQueryer) (bool, error) {
	var available bool
	err := db.QueryRow(ctx, `SELECT to_regclass('public.xiaoxiao_catalog_change_notices') IS NOT NULL`).Scan(&available)
	return available, err
}

// Called under the catalog scope lock before replacing the accepted price
// observation. The first observation establishes a baseline.
func recordXiaoxiaoCatalogNotices(ctx context.Context, tx pgx.Tx, current Snapshot, prices map[string]XiaoxiaoPriceEvidence, snapshotID string) error {
	available, err := xiaoxiaoChangeNoticesAvailable(ctx, tx)
	if err != nil || !available {
		return err
	}
	var sequence int64
	var previousPrices, previousPayload []byte
	err = tx.QueryRow(ctx, `SELECT o.sequence_no,o.evidence,s.payload
		FROM public.xiaoxiao_catalog_price_observation o
		JOIN public.upstream_catalog_snapshots s ON s.id=o.snapshot_id
		WHERE o.singleton=true AND o.observed_at<$1`, current.FetchedAt.Truncate(time.Microsecond)).Scan(&sequence, &previousPrices, &previousPayload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	previous, err := decodeXiaoxiaoNoticeSnapshot(previousPayload)
	if err != nil {
		return err
	}
	var oldPrices map[string]XiaoxiaoPriceEvidence
	if err := json.Unmarshal(previousPrices, &oldPrices); err != nil {
		return err
	}
	for _, change := range xiaoxiaoCatalogNotices(previous, current, oldPrices, prices) {
		fields, err := json.Marshal(change.Fields)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO public.xiaoxiao_catalog_change_notices
			(sequence_no,snapshot_id,model_id,kind,fields,observed_at) VALUES ($1,$2,$3,$4,$5::jsonb,$6)
			ON CONFLICT (sequence_no,model_id) DO NOTHING`, sequence+1, snapshotID, change.ModelID, change.Kind, fields, current.FetchedAt); err != nil {
			return err
		}
	}
	return nil
}

// Xiaoxiao catalog names may contain spaces. The AICost index deliberately
// rejects them, so using it here would prevent every subsequent price
// observation from being stored when the previous catalog has such a name.
func decodeXiaoxiaoNoticeSnapshot(payload []byte) (Snapshot, error) {
	data, err := decodeAICostCatalogData(payload)
	if err != nil {
		return Snapshot{}, err
	}
	for _, raw := range data.Models {
		var row struct {
			Provider string `json:"catalog_provider"`
		}
		if json.Unmarshal(raw, &row) != nil || row.Provider != "xiaoxiao" {
			return Snapshot{}, ErrCatalogStorage
		}
	}
	models, err := indexProviderCatalogModels(data.Models, true)
	return Snapshot{Models: models}, err
}

func readXiaoxiaoCatalogNotices(ctx context.Context, tx pgx.Tx) ([]CatalogModelChange, error) {
	available, err := xiaoxiaoChangeNoticesAvailable(ctx, tx)
	if err != nil || !available {
		return []CatalogModelChange{}, err
	}
	rows, err := tx.Query(ctx, `SELECT id::text,snapshot_id::text,model_id,kind,fields,observed_at
		FROM public.xiaoxiao_catalog_change_notices WHERE acknowledged_at IS NULL
		ORDER BY observed_at DESC,model_id,id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (CatalogModelChange, error) {
		change := CatalogModelChange{SourceScope: XiaoxiaoCatalogScope}
		err := row.Scan(&change.ID, &change.SnapshotID, &change.ModelID, &change.Kind, &change.Fields, &change.ObservedAt)
		return change, err
	})
}

func acknowledgeXiaoxiaoCatalogNotice(ctx context.Context, r pgCatalogRepository, operator, id string) error {
	available, err := xiaoxiaoChangeNoticesAvailable(ctx, r.pool)
	if err != nil {
		return err
	}
	if !available {
		return r.acknowledgeCatalogSyncNotice(ctx, operator, id, XiaoxiaoCatalogScope)
	}
	var exists bool
	err = r.pool.QueryRow(ctx, `WITH acknowledged AS (
		UPDATE public.xiaoxiao_catalog_change_notices SET acknowledged_at=clock_timestamp(),acknowledged_by=$2
		WHERE id=$1 AND acknowledged_at IS NULL RETURNING id
	), audit AS (
		INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome)
		SELECT gen_random_uuid(),'operator',$2,'model.catalog_change_acknowledged','model_catalog_change',id,'succeeded' FROM acknowledged
	) SELECT EXISTS(SELECT 1 FROM public.xiaoxiao_catalog_change_notices WHERE id=$1)`, id, operator).Scan(&exists)
	if err == nil && !exists {
		return r.acknowledgeCatalogSyncNotice(ctx, operator, id, XiaoxiaoCatalogScope)
	}
	return err
}
