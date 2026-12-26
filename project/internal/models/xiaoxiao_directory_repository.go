package models

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ObserveXiaoxiaoDirectory records reference changes for operators. It never
// modifies offerings, configurations, price policies, or price versions.
func (s CatalogStore) ObserveXiaoxiaoDirectory(ctx context.Context, id string, current Snapshot, raw []byte) error {
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return ErrCatalogStorage
	}
	if !validCatalogUUID(id) || current.SourceScope != XiaoxiaoCatalogScope || current.FetchedAt.IsZero() {
		return ErrCatalogInput
	}
	verified, err := ImportXiaoxiaoSnapshot(raw, XiaoxiaoCatalogScope, current.FetchedAt)
	if err != nil || !equalCatalogJSON(verified.Payload, current.Payload) {
		return ErrCatalogInput
	}
	references, err := xiaoxiaoDirectoryReferences(raw)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(references)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockCatalogScope(ctx, tx, XiaoxiaoCatalogScope); err != nil {
			return err
		}
		var matches bool
		if err := tx.QueryRow(ctx, `SELECT payload=$2::jsonb FROM public.upstream_catalog_snapshots
			WHERE id=$1 AND source_scope=$3 AND fetch_status='succeeded'`, id, current.Payload, XiaoxiaoCatalogScope).Scan(&matches); err != nil || !matches {
			return ErrCatalogInput
		}
		var previousPayload []byte
		var previousAt time.Time
		err := tx.QueryRow(ctx, `SELECT o.reference_fields,o.observed_at FROM public.xiaoxiao_directory_observations o
			WHERE o.singleton=true`).Scan(&previousPayload, &previousAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !previousAt.IsZero() && !current.FetchedAt.After(previousAt) {
			return nil
		}
		if len(previousPayload) != 0 {
			var previous Snapshot
			if err := json.Unmarshal(previousPayload, &previous.Models); err != nil {
				return err
			}
			changes := xiaoxiaoCatalogNotices(previous, Snapshot{Models: references}, nil, nil)
			var sequence int64
			if err := tx.QueryRow(ctx, `SELECT GREATEST(
				COALESCE((SELECT max(sequence_no) FROM public.xiaoxiao_catalog_change_notices),0),
				COALESCE((SELECT sequence_no FROM public.xiaoxiao_catalog_price_observation WHERE singleton=true),0))+1`).Scan(&sequence); err != nil {
				return err
			}
			for _, change := range changes {
				fields, err := json.Marshal(change.Fields)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO public.xiaoxiao_catalog_change_notices
					(sequence_no,snapshot_id,model_id,kind,fields,observed_at) VALUES ($1,$2,$3,$4,$5::jsonb,$6)`,
					sequence, id, change.ModelID, change.Kind, fields, current.FetchedAt); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO public.xiaoxiao_directory_observations(singleton,snapshot_id,observed_at,reference_fields)
			VALUES(true,$1,$2,$3::jsonb) ON CONFLICT(singleton) DO UPDATE SET snapshot_id=EXCLUDED.snapshot_id,
			observed_at=EXCLUDED.observed_at,reference_fields=EXCLUDED.reference_fields`, id, current.FetchedAt, encoded)
		return err
	})
}

// Keep only the public text used for comparison. These fields never become
// executable model settings or platform prices.
func xiaoxiaoDirectoryReferences(raw []byte) (map[string]json.RawMessage, error) {
	var envelope struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || len(envelope.Data) == 0 {
		return nil, ErrCatalogInput
	}
	out := make(map[string]json.RawMessage, len(envelope.Data))
	for _, row := range envelope.Data {
		var id string
		if json.Unmarshal(row["id"], &id) != nil || id == "" {
			return nil, ErrCatalogInput
		}
		fields := map[string]json.RawMessage{}
		for _, key := range []string{"description", "endpoint", "parameters", "pricing_cny"} {
			if value := row[key]; len(value) > 0 {
				fields[key] = value
			}
		}
		fields["catalog_category"] = row["category"]
		out[id], _ = json.Marshal(fields)
	}
	return out, nil
}
