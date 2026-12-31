package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"time"

	"ai-drama-studio-server/internal/xiaoxiaocatalog"
	"github.com/jackc/pgx/v5"
)

// Only these upstream discovery fields are cached for upstream-to-upstream
// review. They are never used to build or change platform configurations.
var xiaoxiaoObservedFields = []string{"category", "endpoint", "currency", "billing_mode", "description", "parameters", "pricing_cny"}

func xiaoxiaoObservedModels(ids []string, raw []byte) (map[string]map[string]json.RawMessage, error) {
	catalog, err := xiaoxiaocatalog.Parse(raw)
	if err != nil || len(ids) == 0 || len(ids) > 10000 {
		return nil, ErrCatalogInput
	}
	visible := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !xiaoxiaocatalog.ValidModelID(id) || visible[id] {
			return nil, ErrCatalogInput
		}
		visible[id] = true
	}
	models := make(map[string]map[string]json.RawMessage, len(ids))
	for _, model := range catalog.Data {
		if !visible[model.ID] {
			continue // The public catalog may include models outside this credential's scope.
		}
		if model.Currency == "" {
			model.Currency = catalog.Currency
		}
		encoded, err := json.Marshal(model)
		if err != nil {
			return nil, ErrCatalogInput
		}
		var all map[string]json.RawMessage
		if json.Unmarshal(encoded, &all) != nil {
			return nil, ErrCatalogInput
		}
		fields := make(map[string]json.RawMessage, len(xiaoxiaoObservedFields))
		for _, name := range xiaoxiaoObservedFields {
			if value, exists := all[name]; exists {
				fields[name] = value
			}
		}
		models[model.ID] = fields
	}
	return models, nil
}

func diffXiaoxiaoUpstreamModels(before, after map[string]map[string]json.RawMessage) []CatalogModelChange {
	ids := make([]string, 0, len(before)+len(after))
	for id := range before {
		ids = append(ids, id)
	}
	for id := range after {
		if _, exists := before[id]; !exists {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	changes := make([]CatalogModelChange, 0)
	for _, id := range ids {
		old, existed := before[id]
		next, remains := after[id]
		kind := "changed"
		if !existed {
			kind = "added"
		}
		if !remains {
			kind = "removed"
		}
		fields := make([]CatalogFieldChange, 0)
		// Other metadata remains in the baseline without generating notices.
		if !equalCatalogJSON(old["pricing_cny"], next["pricing_cny"]) {
			fields = append(fields, CatalogFieldChange{Field: "pricing_cny", Before: old["pricing_cny"], After: next["pricing_cny"]})
		}
		if kind != "changed" || len(fields) > 0 {
			changes = append(changes, CatalogModelChange{SourceScope: XiaoxiaoCatalogScope, ModelID: id, Kind: kind, Fields: fields})
		}
	}
	return changes
}

// ObserveXiaoxiaoUpstreamCatalog stores the official credential-visible IDs
// and the intersection with the latest official metadata as separate views.
// The first observation establishes the baseline.
// startedAt is captured before fetching so a slow overlapping sync cannot
// roll back a newer observation.
func (s CatalogStore) ObserveXiaoxiaoUpstreamCatalog(ctx context.Context, ids []string, raw []byte, startedAt time.Time) (XiaoxiaoModelIDs, error) {
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return XiaoxiaoModelIDs{}, ErrCatalogStorage
	}
	models, err := xiaoxiaoObservedModels(ids, raw)
	if err != nil {
		return XiaoxiaoModelIDs{}, err
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	result := XiaoxiaoModelIDs{IDs: ids, Added: []string{}, Removed: []string{}}
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockCatalogScope(ctx, tx, XiaoxiaoCatalogScope); err != nil {
			return err
		}
		var previousRaw []byte
		var previousAt time.Time
		err := tx.QueryRow(ctx, `SELECT models,observed_at FROM public.xiaoxiao_upstream_catalog_observations WHERE singleton=true`).Scan(&previousRaw, &previousAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		startedAt = startedAt.Truncate(time.Microsecond)
		if !startedAt.After(previousAt) {
			return ErrCatalogSnapshotStale
		}
		var previous map[string]map[string]json.RawMessage
		if len(previousRaw) > 0 && json.Unmarshal(previousRaw, &previous) != nil {
			return ErrCatalogStorage
		}
		if previous != nil {
			for _, change := range diffXiaoxiaoUpstreamModels(previous, models) {
				result.Changes = append(result.Changes, change)
				switch change.Kind {
				case "added":
					result.Added = append(result.Added, change.ModelID)
				case "removed":
					result.Removed = append(result.Removed, change.ModelID)
				}
				fields, _ := json.Marshal(change.Fields)
				if _, err := tx.Exec(ctx, `INSERT INTO public.xiaoxiao_upstream_change_notices(model_id,kind,fields,observed_at) VALUES ($1,$2,$3::jsonb,$4)`, change.ModelID, change.Kind, fields, startedAt); err != nil {
					return err
				}
			}
		}
		if err := replaceXiaoxiaoModelIDsTx(ctx, tx, result); err != nil {
			return err
		}
		encoded, _ := json.Marshal(models)
		_, err = tx.Exec(ctx, `INSERT INTO public.xiaoxiao_upstream_catalog_observations(singleton,models,observed_at) VALUES (true,$1::jsonb,$2)
			ON CONFLICT(singleton) DO UPDATE SET models=EXCLUDED.models,observed_at=EXCLUDED.observed_at`, encoded, startedAt)
		return err
	})
	return result, err
}

func readXiaoxiaoUpstreamNotices(ctx context.Context, tx pgx.Tx) ([]CatalogModelChange, error) {
	rows, err := tx.Query(ctx, `SELECT id::text,model_id,kind,fields,observed_at FROM public.xiaoxiao_upstream_change_notices
		WHERE acknowledged_at IS NULL AND
		  (kind IN ('added','removed') OR (kind='changed' AND fields @> '[{"field":"pricing_cny"}]'::jsonb))
		ORDER BY observed_at DESC,model_id,id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (CatalogModelChange, error) {
		change := CatalogModelChange{SourceScope: XiaoxiaoCatalogScope}
		err := row.Scan(&change.ID, &change.ModelID, &change.Kind, &change.Fields, &change.ObservedAt)
		return change, err
	})
}

func acknowledgeXiaoxiaoUpstreamNotice(ctx context.Context, r pgCatalogRepository, operator, id string) error {
	var exists bool
	err := r.pool.QueryRow(ctx, `WITH acknowledged AS (
		UPDATE public.xiaoxiao_upstream_change_notices SET acknowledged_at=clock_timestamp(),acknowledged_by=$2
		WHERE id=$1 AND acknowledged_at IS NULL RETURNING id
	), audit AS (
		INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome)
		SELECT gen_random_uuid(),'operator',$2,'model.catalog_change_acknowledged','model_catalog_change',id,'succeeded' FROM acknowledged
	) SELECT EXISTS(SELECT 1 FROM public.xiaoxiao_upstream_change_notices WHERE id=$1)`, id, operator).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return r.acknowledgeCatalogSyncNotice(ctx, operator, id, XiaoxiaoCatalogScope)
	}
	return nil
}
