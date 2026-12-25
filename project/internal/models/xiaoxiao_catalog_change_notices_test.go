package models

import (
	"encoding/json"
	"testing"
)

func TestDecodeXiaoxiaoNoticeSnapshotWithSpaces(t *testing.T) {
	const payload = `{"data":{"models":[{"model_name":"Gemini Omni 1.2 Flash","catalog_provider":"xiaoxiao"},{"model_name":"sd2.0-fast满血","catalog_provider":"xiaoxiao"}]}}`
	snapshot, err := decodeXiaoxiaoNoticeSnapshot([]byte(payload))
	if err != nil || len(snapshot.Models) != 2 || snapshot.Models["Gemini Omni 1.2 Flash"] == nil {
		t.Fatalf("cannot decode Xiaoxiao catalog: %v", err)
	}
	if _, err := decodeXiaoxiaoNoticeSnapshot([]byte(`{"data":{"models":[{"model_name":"other","catalog_provider":"other"}]}}`)); err == nil {
		t.Fatal("accepted a different provider")
	}
}

func TestXiaoxiaoCatalogNoticesComparePublicFieldsAndPrices(t *testing.T) {
	row := func(category, description, parameters string) json.RawMessage {
		raw, err := json.Marshal(map[string]any{"catalog_category": category, "description": description, "parameters": parameters,
			"xiaoxiao_execution_basis": "internal"})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before := Snapshot{Models: map[string]json.RawMessage{
		"same": row("chat", "same", "p"), "price": row("chat", "same", "p"),
		"params": row("video", "old", "p"), "removed": row("image", "old", "p"),
	}}
	after := Snapshot{Models: map[string]json.RawMessage{
		"same": row("chat", "same", "p"), "price": row("chat", "same", "p"),
		"params": row("video", "new", "q"), "new": row("image", "new", "p"),
	}}
	oldPrices := map[string]XiaoxiaoPriceEvidence{"price": {RawPrice: "1"}, "same": {RawPrice: "2"}}
	prices := map[string]XiaoxiaoPriceEvidence{"price": {RawPrice: "3"}, "same": {RawPrice: "2", ExecutionProtocol: "changed"}}
	notices := xiaoxiaoCatalogNotices(before, after, oldPrices, prices)
	if len(notices) != 4 {
		t.Fatalf("unexpected notices: %+v", notices)
	}
	if notices[0].ModelID != "new" || notices[0].Kind != "added" || notices[0].SourceScope != XiaoxiaoCatalogScope {
		t.Fatalf("missing new model: %+v", notices[0])
	}
	if notices[1].ModelID != "params" || len(notices[1].Fields) != 2 {
		t.Fatalf("missing parameter changes: %+v", notices[1])
	}
	if notices[2].ModelID != "price" || len(notices[2].Fields) != 1 || notices[2].Fields[0].Field != "pricing_cny" ||
		equalCatalogJSON(notices[2].Fields[0].Before, notices[2].Fields[0].After) {
		t.Fatalf("missing price change: %+v", notices[2])
	}
	if notices[3].ModelID != "removed" || notices[3].Kind != "removed" || len(notices[3].Fields) == 0 {
		t.Fatalf("missing removed model: %+v", notices[3])
	}
	for _, field := range notices[3].Fields {
		if field.Before == nil || field.After != nil {
			t.Fatalf("invalid removal field: %+v", field)
		}
	}
}
