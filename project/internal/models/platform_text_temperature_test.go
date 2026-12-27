package models

import (
	"encoding/json"
	"testing"
)

func TestRemovePlatformTextTemperature(t *testing.T) {
	raw := []byte(`{"platform_owned":true,"capabilities":[{"id":"text_chat","parameters":[{"name":"prompt","type":"text"},{"name":"temperature","type":"number","maximum":2}],"field_order":["prompt","temperature"]}]}`)
	out, changed, err := removePlatformTextTemperature(raw)
	if err != nil || !changed {
		t.Fatalf("remove: %v %t", err, changed)
	}
	var doc struct {
		Capabilities []struct {
			Parameters []struct{ Name string }
			FieldOrder []string `json:"field_order"`
		}
	}
	if err = json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	c := doc.Capabilities[0]
	if len(c.Parameters) != 1 || c.Parameters[0].Name != "prompt" || len(c.FieldOrder) != 1 || c.FieldOrder[0] != "prompt" {
		t.Fatalf("unexpected result %s", out)
	}
	_, changed, err = removePlatformTextTemperature(out)
	if changed || err != nil {
		t.Fatal("removal must be idempotent")
	}
}
