package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type XiaoxiaoModelIDs struct {
	Changes    []CatalogModelChange `json:"-"`
	IDs        []string             `json:"model_ids"`
	Added      []string             `json:"added_ids"`
	Removed    []string             `json:"removed_ids"`
	Categories map[string]string    `json:"model_categories,omitempty"`
}

func (s CatalogStore) ReadXiaoxiaoModelIDs(ctx context.Context) (XiaoxiaoModelIDs, error) {
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return XiaoxiaoModelIDs{}, ErrCatalogStorage
	}
	var result XiaoxiaoModelIDs
	var ids, added, removed []byte
	err := r.pool.QueryRow(ctx, `SELECT model_ids,added_ids,removed_ids FROM public.xiaoxiao_model_id_observations
		ORDER BY observed_at DESC,id DESC LIMIT 1`).Scan(&ids, &added, &removed)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if json.Unmarshal(ids, &result.IDs) != nil || json.Unmarshal(added, &result.Added) != nil || json.Unmarshal(removed, &result.Removed) != nil {
		return result, ErrCatalogStorage
	}
	// Return only the category from the last successful discovery, and only
	// for IDs in the current picker snapshot. Never import model settings.
	var categories map[string]string
	err = r.pool.QueryRow(ctx, `SELECT COALESCE(jsonb_object_agg(m.key,
		CASE m.value->>'category' WHEN 'chat' THEN 'text' ELSE m.value->>'category' END), '{}'::jsonb)
		FROM public.xiaoxiao_upstream_catalog_observations o CROSS JOIN LATERAL jsonb_each(o.models) m
		WHERE o.singleton=true AND m.key=ANY($1::text[]) AND m.value->>'category' IN ('chat','text','image','video')`, result.IDs).Scan(&categories)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
			return result, nil // An older database may only have the ID cache.
		}
		return result, err
	}
	result.Categories = categories
	return result, nil
}

// Observe only credential-visible IDs. No capability or price is imported.
func (s CatalogStore) ObserveXiaoxiaoModelIDs(ctx context.Context, ids []string) (XiaoxiaoModelIDs, error) {
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil || len(ids) == 0 || len(ids) > 10000 {
		return XiaoxiaoModelIDs{}, ErrCatalogInput
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	for i, id := range ids {
		if strings.TrimSpace(id) != id || id == "" || len(id) > 256 || i > 0 && ids[i-1] == id {
			return XiaoxiaoModelIDs{}, ErrCatalogInput
		}
	}
	result := XiaoxiaoModelIDs{IDs: ids, Added: []string{}, Removed: []string{}}
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockCatalogScope(ctx, tx, XiaoxiaoCatalogScope); err != nil {
			return err
		}
		return observeXiaoxiaoModelIDsTx(ctx, tx, &result)
	})
	return result, err
}

// The caller holds the catalog scope lock and owns the transaction.
func observeXiaoxiaoModelIDsTx(ctx context.Context, tx pgx.Tx, result *XiaoxiaoModelIDs) error {
	var previous []string
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT model_ids FROM public.xiaoxiao_model_id_observations ORDER BY observed_at DESC,id DESC LIMIT 1`).Scan(&raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if len(raw) > 0 && json.Unmarshal(raw, &previous) != nil {
		return ErrCatalogStorage
	}
	if previous != nil {
		for _, id := range result.IDs {
			if !slices.Contains(previous, id) {
				result.Added = append(result.Added, id)
			}
		}
		for _, id := range previous {
			if !slices.Contains(result.IDs, id) {
				result.Removed = append(result.Removed, id)
			}
		}
	}
	if len(result.Added) == 0 && len(result.Removed) == 0 && previous != nil {
		return nil
	}
	return replaceXiaoxiaoModelIDsTx(ctx, tx, *result)
}

func replaceXiaoxiaoModelIDsTx(ctx context.Context, tx pgx.Tx, result XiaoxiaoModelIDs) error {
	a, _ := json.Marshal(result.IDs)
	b, _ := json.Marshal(result.Added)
	c, _ := json.Marshal(result.Removed)
	if _, err := tx.Exec(ctx, `DELETE FROM public.xiaoxiao_model_id_observations`); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO public.xiaoxiao_model_id_observations(model_ids,added_ids,removed_ids) VALUES ($1,$2,$3)`, a, b, c)
	return err
}
