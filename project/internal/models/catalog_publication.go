package models

import "context"

// PublishedCatalogModels resolves the exact upstream IDs within one channel.
func (s CatalogStore) PublishedCatalogModels(ctx context.Context, scope string, ids []string) (map[string]bool, error) {
	result := make(map[string]bool)
	if len(ids) == 0 {
		return result, nil
	}
	r, ok := s.repository.(pgCatalogRepository)
	if !ok {
		return nil, ErrCatalogStorage
	}
	rows, err := r.pool.Query(ctx, `SELECT DISTINCT upstream_model_id FROM public.model_offerings
		WHERE channel_scope=$1 AND status='published' AND upstream_model_id=ANY($2::text[])`, scope, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = true
	}
	return result, rows.Err()
}

func (s CatalogStore) markPublished(ctx context.Context, scope string, changes []CatalogModelChange) error {
	ids := make([]string, 0, len(changes))
	for _, c := range changes {
		ids = append(ids, c.ModelID)
	}
	published, err := s.PublishedCatalogModels(ctx, scope, ids)
	if err != nil {
		return err
	}
	for i := range changes {
		changes[i].Published = published[changes[i].ModelID]
	}
	return nil
}
