package models

import (
	"encoding/json"
	"testing"
)

func TestXiaoxiaoTextWithoutPlatformCeiling(t *testing.T) {
	base := []byte(`{"text_wire_protocols":["openai_chat"],"platform_text_nonstream_only":true,"xiaoxiao_unlimited_text_output":true}`)
	spec := []byte(`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat","parameters":[{"name":"prompt","type":"text"}]}]}`)
	frozen, err := freezeTextConfiguration(base, 1, spec)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(frozen, &fields) != nil || fields["activation_max_output_tokens"] != nil {
		t.Fatalf("unexpected output ceiling: %s", frozen)
	}
	m := PublicModel{Capability: "text", API: apiCapabilities("text", frozen)}
	projectPublicCapabilities(&m, frozen, false)
	if m.MaxOutputTokens != 0 {
		t.Fatalf("unexpected public output ceiling: %d", m.MaxOutputTokens)
	}
	legacy := []byte(`{"text_wire_protocols":["openai_chat"],"platform_text_nonstream_only":true,"activation_max_output_tokens":4096}`)
	m = PublicModel{Capability: "text", API: apiCapabilities("text", legacy)}
	projectPublicCapabilities(&m, legacy, false)
	if m.MaxOutputTokens != 0 {
		t.Fatalf("legacy ceiling still advertised: %d", m.MaxOutputTokens)
	}
}
