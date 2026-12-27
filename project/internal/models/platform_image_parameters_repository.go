package models

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
)

func platformImageParameter(name string) bool {
	switch name {
	case "prompt", "size", "resolution", "aspect_ratio":
		return true
	default:
		return false
	}
}

// NormalizePlatformImageParameters applies the image editor's parameter set.
// The separately supported image batch count remains part of the contract.
func NormalizePlatformImageParameters(raw []byte) ([]byte, bool, error) {
	var doc map[string]json.RawMessage
	var capabilities []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(doc["capabilities"], &capabilities); err != nil {
		return nil, false, err
	}
	changed := false
	for _, capability := range capabilities {
		var id string
		_ = json.Unmarshal(capability["id"], &id)
		if id != "image_generation" && id != "image_edit" {
			continue
		}
		var fields []map[string]json.RawMessage
		if len(capability["parameters"]) == 0 {
			continue
		}
		if err := json.Unmarshal(capability["parameters"], &fields); err != nil {
			return nil, false, err
		}
		removed := make(map[string]bool)
		fields = slices.DeleteFunc(fields, func(field map[string]json.RawMessage) bool {
			var name string
			_ = json.Unmarshal(field["name"], &name)
			if platformImageParameter(name) || name == "count" {
				return false
			}
			removed[name] = true
			return true
		})
		if len(removed) == 0 {
			continue
		}
		changed = true
		capability["parameters"], _ = json.Marshal(fields)
		var order []string
		if json.Unmarshal(capability["field_order"], &order) == nil {
			order = slices.DeleteFunc(order, func(name string) bool { return removed[name] })
			capability["field_order"], _ = json.Marshal(order)
		}
		var rules []json.RawMessage
		if json.Unmarshal(capability["rules"], &rules) == nil {
			rules = slices.DeleteFunc(rules, func(raw json.RawMessage) bool {
				var rule struct{ Fields []string }
				_ = json.Unmarshal(raw, &rule)
				return slices.ContainsFunc(rule.Fields, func(name string) bool { return removed[name] })
			})
			capability["rules"], _ = json.Marshal(rules)
		}
	}
	if !changed {
		return raw, false, nil
	}
	doc["capabilities"], _ = json.Marshal(capabilities)
	result, err := json.Marshal(doc)
	return result, true, err
}

// RemoveSavedPlatformImageParameters rebuilds only current published image
// configurations. Existing jobs retain their frozen parameters and prices.
func RemoveSavedPlatformImageParameters(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `SELECT o.id::text FROM public.model_offerings o
		JOIN public.model_current_configurations c ON c.offering_id=o.id
		WHERE o.status='published' AND o.capability IN ('image_generation','image_edit')
		AND c.specification->>'platform_owned'='true'
		ORDER BY o.id FOR UPDATE OF o,c`)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, id := range ids {
		current, err := ReadCurrentConfiguration(ctx, tx, id)
		if err != nil {
			return updated, err
		}
		specification, changed, err := NormalizePlatformImageParameters(current.Specification)
		if err != nil {
			return updated, fmt.Errorf("%s: normalize image parameters: %w", id, err)
		}
		if !changed {
			continue
		}
		next := current
		next.Specification = specification
		next, err = PrepareEditableConfiguration(ctx, tx, current, next, true)
		if err != nil {
			return updated, fmt.Errorf("%s: compile image configuration: %w", id, err)
		}
		if _, err := WriteCurrentConfiguration(ctx, tx, current.SavedBy, current.Revision, next); err != nil {
			return updated, fmt.Errorf("%s: save image configuration: %w", id, err)
		}
		updated++
	}
	return updated, nil
}
