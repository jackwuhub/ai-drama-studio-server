package models

import (
	"encoding/json"
	"testing"
)

func TestXiaoxiaoUpstreamNoticesOnlyTrackCatalogAndPrices(t *testing.T) {
	before := map[string]map[string]json.RawMessage{
		"metadata": {"parameters": json.RawMessage(`{"size":1}`), "pricing_cny": json.RawMessage(`1`)},
		"price":    {"description": json.RawMessage(`"old"`), "pricing_cny": json.RawMessage(`1`)},
		"removed":  {"pricing_cny": json.RawMessage(`1`)},
	}
	after := map[string]map[string]json.RawMessage{
		"metadata": {"parameters": json.RawMessage(`{"size":2}`), "pricing_cny": json.RawMessage(`1`)},
		"price":    {"description": json.RawMessage(`"new"`), "pricing_cny": json.RawMessage(`2`)},
		"added":    {"pricing_cny": json.RawMessage(`3`)},
	}
	changes := diffXiaoxiaoUpstreamModels(before, after)
	if len(changes) != 3 || changes[0].Kind != "added" || changes[1].ModelID != "price" ||
		changes[1].Kind != "changed" || len(changes[1].Fields) != 1 ||
		changes[1].Fields[0].Field != "pricing_cny" || changes[2].Kind != "removed" {
		t.Fatalf("unexpected notices: %+v", changes)
	}
}
