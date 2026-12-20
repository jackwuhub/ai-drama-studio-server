package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
)

// OperatorImageProbe is a test-only dispatch configuration. It does not
// create an offering, assess a price, or satisfy publication requirements.
type OperatorImageProbe struct {
	Validation   ValidationContract
	ResultHosts  []string
	WireProtocol string
}

func ReadOperatorImageProbes(ctx context.Context, tx pgx.Tx, modelID string) ([]OperatorImageProbe, error) {
	if !validIdentifier(modelID, 160) {
		return nil, ErrCatalogInput
	}
	const query = `WITH latest AS (
		SELECT payload FROM public.upstream_catalog_snapshots
		WHERE source_scope=$1 AND fetch_status='succeeded' AND catalog_version IS DISTINCT FROM $3
		ORDER BY fetched_at DESC,id DESC LIMIT 1
	) SELECT item FROM latest, jsonb_array_elements(latest.payload #> '{data,models}') AS models(item)
	WHERE item->>'model_name'=$2 LIMIT 2`
	rows, err := tx.Query(ctx, query, AICostPrimaryScope, modelID, ManualCatalogVersion)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	items, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
	if err != nil {
		return nil, ErrCatalogStorage
	}
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) != 1 {
		return nil, ErrReviewUnavailable
	}
	return operatorImageProbes(modelID, items[0])
}

func operatorImageProbes(id string, raw json.RawMessage) ([]OperatorImageProbe, error) {
	var spec aicostModelSpec
	if json.Unmarshal(raw, &spec) != nil || spec.ID != id {
		return nil, ErrCatalogStorage
	}
	if spec.catalogType() != "image" {
		return nil, nil
	}
	var out []OperatorImageProbe
	for _, entry := range [...]struct{ mode, capability string }{
		{"text_to_image", "image_generation"}, {"image_to_image", "image_edit"},
	} {
		if !slices.Contains(spec.catalogModes(), entry.mode) {
			continue
		}
		contract, _, params, err := imageConfiguration(spec, entry.capability)
		if errors.Is(err, ErrActivationConfiguration) {
			continue
		}
		if err != nil {
			return nil, err
		}
		hosts, _ := contract["result_hosts"].([]string)
		wire, _ := contract["image_wire_protocol"].(string)
		out = append(out, OperatorImageProbe{Validation: ValidationContract{Capability: entry.capability, Parameters: params}, ResultHosts: hosts, WireProtocol: wire})
	}
	return out, nil
}
