package models

import (
	"encoding/json"

	"os"
	"sort"
	"testing"
	"time"
)

// Replays the same catalog projection and rate conversion used by the operator
// list. The optional capture is kept outside the repository.
func TestXiaoxiaoCatalogDisplayAudit(t *testing.T) {
	t.Run("archive", func(t *testing.T) {
		raw, err := os.ReadFile("../../../xiaoxiao-model-catalog.json")
		if os.IsNotExist(err) {
			t.Skip("local catalog archive not present")
		}
		if err != nil {
			t.Fatal(err)
		}
		var archive struct {
			API json.RawMessage `json:"catalog_api"`
		}
		if err := json.Unmarshal(raw, &archive); err != nil {
			t.Fatal(err)
		}
		auditXiaoxiaoDisplay(t, archive.API, raw, 88)
	})
	t.Run("latest_local_review", func(t *testing.T) {
		raw, err := os.ReadFile("../../.local/catalog-review-current.json")
		if os.IsNotExist(err) {
			t.Skip("local review capture not present")
		}
		if err != nil {
			t.Fatal(err)
		}
		var rows map[string]struct {
			Source json.RawMessage `json:"source"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			t.Fatal(err)
		}
		sources := make([]json.RawMessage, 0, len(rows))
		for _, row := range rows {
			sources = append(sources, row.Source)
		}
		api, err := json.Marshal(map[string]any{"currency": "CNY", "count": len(sources), "data": sources})
		if err != nil {
			t.Fatal(err)
		}
		auditXiaoxiaoDisplay(t, api, api, len(rows))
	})
}

func auditXiaoxiaoDisplay(t *testing.T, api, raw []byte, expected int) {
	t.Helper()
	snapshot, err := ImportXiaoxiaoSnapshot(api, XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	prices, err := ParseXiaoxiaoPriceEvidence(raw)
	if err != nil {
		t.Fatal(err)
	}
	details, err := xiaoxiaoCatalogDetailsFromSnapshot(snapshot.Payload, prices)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Models) != expected {
		t.Fatalf("models=%d expected=%d", len(snapshot.Models), expected)
	}
	ids := make([]string, 0, len(snapshot.Models))
	for id := range snapshot.Models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var protocol, parameters, rawPrice, rate, estimates int
	var export []map[string]any
	for _, id := range ids {
		d := details[id]
		if d == nil {
			t.Errorf("MISSING %s: entire detail", id)
			continue
		}
		if len(d.Protocols) > 0 {
			protocol++
		} else {
			t.Errorf("MISSING %s: protocol", id)
		}
		if len(d.Parameters) > 0 {
			parameters++
		} else {
			t.Errorf("MISSING %s: parameters", id)
		}
		if d.RawPrice != "" {
			rawPrice++
		} else {
			t.Errorf("MISSING %s: raw price", id)
		}
		if len(d.Rates) > 0 {
			rate++
		} else {
			t.Errorf("MISSING %s: parsed rate (reason=%s)", id, prices[id].Reason)
		}
		p := prices[id]
		if len(XiaoxiaoCatalogRateEstimates(p, "10")) == 0 {
			p.CatalogRates = d.Rates
		}
		if len(XiaoxiaoCatalogRateEstimates(p, "10")) > 0 {
			estimates++
			category := "text"
			for _, mode := range d.Protocols {
				if mode == "openai_videos" {
					category = "video_generation"
					break
				}
				if mode == "openai_images" || mode == "openai_image_edit" {
					category = "image_generation"
				}
			}
			export = append(export, map[string]any{"id": id, "capability": category, "credential_scope": XiaoxiaoCatalogScope,
				"status": "draft", "xiaoxiao_markup_percent": "10", "xiaoxiao_catalog_rate_estimates": XiaoxiaoCatalogRateEstimates(p, "10")})
		} else {
			t.Errorf("MISSING %s: markup estimate (reason=%s)", id, p.Reason)
		}
	}
	if protocol != expected || parameters != expected || rawPrice != expected || rate != expected || estimates != expected {
		t.Error("catalog display gaps found")
	}
	if path := os.Getenv("XIAOXIAO_AUDIT_EXPORT"); path != "" && expected != 88 {
		encoded, err := json.Marshal(export)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, encoded, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("TOTAL %d; protocol=%d parameters=%d raw_price=%d parsed_rates=%d markup_estimates=%d", len(ids), protocol, parameters, rawPrice, rate, estimates)
}
