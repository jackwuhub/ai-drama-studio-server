package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

type XiaoxiaoModelIDs struct {
	IDs     []string `json:"model_ids"`
	Added   []string `json:"added_ids"`
	Removed []string `json:"removed_ids"`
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
			for _, id := range ids {
				if !slices.Contains(previous, id) {
					result.Added = append(result.Added, id)
				}
			}
			for _, id := range previous {
				if !slices.Contains(ids, id) {
					result.Removed = append(result.Removed, id)
				}
			}
		}
		a, _ := json.Marshal(result.IDs)
		b, _ := json.Marshal(result.Added)
		c, _ := json.Marshal(result.Removed)
		_, err = tx.Exec(ctx, `INSERT INTO public.xiaoxiao_model_id_observations(model_ids,added_ids,removed_ids) VALUES ($1,$2,$3)`, a, b, c)
		return err
	})
	return result, err
}
