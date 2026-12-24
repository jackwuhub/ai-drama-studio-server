package models

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// ReadXiaoxiaoImageProbeCatalog returns an exact row from an offering's bound
// snapshot, or the latest successful catalog for a first-save candidate. It
// does not grant publication or replace a frozen dispatch receipt.
func ReadXiaoxiaoImageProbeCatalog(ctx context.Context, db pgx.Tx, model, offering string) (json.RawMessage, error) {
	return readXiaoxiaoProbeCatalog(ctx, db, model, offering)
}

// ReadXiaoxiaoVideoProbeCatalog retrieves an exact row for diagnostics. The
// caller must still prove the executable video contract independently.
func ReadXiaoxiaoVideoProbeCatalog(ctx context.Context, db pgx.Tx, model, offering string) (json.RawMessage, error) {
	return readXiaoxiaoProbeCatalog(ctx, db, model, offering)
}

func readXiaoxiaoProbeCatalog(ctx context.Context, db pgx.Tx, model, offering string) (json.RawMessage, error) {
	var raw json.RawMessage
	var err error
	if offering != "" {
		err = db.QueryRow(ctx, `SELECT (SELECT item FROM jsonb_array_elements(s.payload#>'{data,models}') item WHERE item->>'model_name'=$2)
			FROM public.model_offerings o JOIN public.upstream_catalog_snapshots s ON s.id=o.upstream_snapshot_id
			WHERE o.id=$3::uuid AND o.upstream_model_id=$2 AND o.channel_scope=$1 AND o.status<>'retired'
			AND s.source_scope=$1 AND s.fetch_status='succeeded'`, XiaoxiaoCatalogScope, model, offering).Scan(&raw)
	} else {
		err = db.QueryRow(ctx, `WITH latest AS (SELECT payload FROM public.upstream_catalog_snapshots
			WHERE source_scope=$1 AND fetch_status='succeeded' AND catalog_version IS DISTINCT FROM $3
			ORDER BY fetched_at DESC,id DESC LIMIT 1)
			SELECT (SELECT item FROM jsonb_array_elements(latest.payload#>'{data,models}') item WHERE item->>'model_name'=$2) FROM latest`,
			XiaoxiaoCatalogScope, model, manualCatalogVersion).Scan(&raw)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return raw, nil
}
