package models

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// removePlatformTextTemperature removes the editable parameter and its ordering
// entries without changing unrelated capability settings.
func removePlatformTextTemperature(raw []byte) ([]byte, bool, error) {
	var doc map[string]json.RawMessage
	var caps []map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(doc["capabilities"], &caps) != nil {
		return raw, false, nil
	}
	changed := false
	for _, cap := range caps {
		var params []map[string]json.RawMessage
		if json.Unmarshal(cap["parameters"], &params) != nil {
			continue
		}
		kept := make([]map[string]json.RawMessage, 0, len(params))
		for _, param := range params {
			var name string
			_ = json.Unmarshal(param["name"], &name)
			if name == "temperature" {
				changed = true
				continue
			}
			kept = append(kept, param)
		}
		if len(kept) != len(params) {
			cap["parameters"], _ = json.Marshal(kept)
			var order []string
			if json.Unmarshal(cap["field_order"], &order) == nil {
				filtered := make([]string, 0, len(order))
				for _, field := range order {
					if field != "temperature" {
						filtered = append(filtered, field)
					}
				}
				cap["field_order"], _ = json.Marshal(filtered)
			}
		}
	}
	if !changed {
		return raw, false, nil
	}
	doc["capabilities"], _ = json.Marshal(caps)
	out, err := json.Marshal(doc)
	return out, true, err
}

// RemoveSavedPlatformTextTemperature changes current configurations only.
// Existing jobs keep their frozen execution and price snapshots.
func RemoveSavedPlatformTextTemperature(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `SELECT c.offering_id::text FROM public.model_current_configurations c
		JOIN public.model_offerings o ON o.id=c.offering_id
		WHERE o.capability='text' AND c.specification->>'platform_owned'='true'
		AND jsonb_path_exists(c.specification,'$.capabilities[*].parameters[*] ? (@.name == "temperature")')
		ORDER BY c.offering_id FOR UPDATE OF o,c`)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	for i, id := range ids {
		current, err := ReadCurrentConfiguration(ctx, tx, id)
		if err != nil {
			return i, err
		}
		next := current
		next.Specification, _, err = removePlatformTextTemperature(current.Specification)
		if err == nil {
			next, err = PrepareEditableConfiguration(ctx, tx, current, next, true)
		}
		if err != nil {
			return i, fmt.Errorf("%s: remove temperature: %w", id, err)
		}
		if _, err = WriteCurrentConfiguration(ctx, tx, current.SavedBy, current.Revision, next); err != nil {
			return i, fmt.Errorf("%s: save configuration: %w", id, err)
		}
	}
	return len(ids), nil
}
