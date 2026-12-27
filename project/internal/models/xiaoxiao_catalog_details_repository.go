package models

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Operator catalog evidence is independent of a published execution contract.
type XiaoxiaoCatalogDetails struct {
	Protocols  []string                    `json:"protocols"`
	Endpoints  []XiaoxiaoParameterEndpoint `json:"endpoints"`
	Parameters []XiaoxiaoParameterField    `json:"parameters"`
	Media      []XiaoxiaoParameterMedia    `json:"media"`
	RawPrice   string                      `json:"raw_price,omitempty"`
	Rates      []XiaoxiaoAdvertisedRate    `json:"rates,omitempty"`
}

func xiaoxiaoCatalogDetailsFromSnapshot(payload []byte, _ map[string]XiaoxiaoPriceEvidence) (map[string]*XiaoxiaoCatalogDetails, error) {
	var snapshot struct {
		Data struct {
			Models []json.RawMessage `json:"models"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return nil, err
	}
	result := make(map[string]*XiaoxiaoCatalogDetails, len(snapshot.Data.Models))
	for _, raw := range snapshot.Data.Models {
		var row struct {
			Model       string          `json:"model_name"`
			Provider    string          `json:"catalog_provider"`
			Category    string          `json:"catalog_category"`
			Description json.RawMessage `json:"description"`
		}
		if json.Unmarshal(raw, &row) != nil || row.Provider != "xiaoxiao" {
			continue
		}
		parameters, ok := ReadXiaoxiaoParameterEvidence(raw)
		if !ok {
			continue
		}
		detail := &XiaoxiaoCatalogDetails{Endpoints: parameters.Endpoints, Parameters: parameters.Parameters, Media: parameters.Media}
		for _, mode := range parameters.Modes {
			var protocol string
			switch mode {
			case "text":
				for _, endpoint := range parameters.Endpoints {
					switch endpoint.Path {
					case "/v1/chat/completions":
						protocol = "openai_chat"
					case "/v1/messages":
						protocol = "anthropic_messages"
					case "/v1/responses":
						protocol = "openai_responses"
					}
					if protocol != "" {
						detail.Protocols = append(detail.Protocols, protocol)
						protocol = ""
					}
				}
			case "image_generation":
				protocol = "openai_images"
			case "image_edit":
				protocol = "openai_image_edit"
			case "video_generation":
				protocol = "openai_videos"
			}
			if protocol != "" {
				detail.Protocols = append(detail.Protocols, protocol)
			}
		}

		result[row.Model] = detail
	}
	return result, nil
}

func readXiaoxiaoCatalogDetails(ctx context.Context, tx pgx.Tx) (map[string]*XiaoxiaoCatalogDetails, error) {
	var payload []byte
	err := tx.QueryRow(ctx, `SELECT payload FROM public.upstream_catalog_snapshots
		WHERE source_scope=$1 AND fetch_status='succeeded' AND catalog_version<>$2
		ORDER BY fetched_at DESC,id DESC LIMIT 1`, XiaoxiaoCatalogScope, manualCatalogVersion).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return xiaoxiaoCatalogDetailsFromSnapshot(payload, nil)
}
