package models

import (
	"encoding/json"
	"testing"
)

func TestOperatorImageProbesUseWiredCapabilitiesWithoutPricing(t *testing.T) {
	for _, tc := range []struct {
		id, raw string
		want    []string
		wire    string
	}{
		{"test-dual", `{"model_name":"test-dual","model_type":"image","supported_endpoint_types":["image-generation","image-edit"]}`, []string{"image_generation", "image_edit"}, ""},
		{"test-edit", `{"model_name":"test-edit","model_type":"image","supported_endpoint_types":["image-edit"]}`, []string{"image_edit"}, ""},
		{"test-unknown", `{"model_name":"test-unknown","model_type":"image","supported_endpoint_types":["openai"]}`, nil, ""},
		{"gemini-3.1-flash-image-preview", `{"model_name":"gemini-3.1-flash-image-preview","model_type":"language","quota_type":1,"supported_endpoint_types":["gemini"]}`, []string{"image_generation", "image_edit"}, "gemini_generate_content"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			got, err := operatorImageProbes(tc.id, json.RawMessage(tc.raw))
			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("plans=%+v err=%v; want %v", got, err, tc.want)
			}
			for i, probe := range got {
				if probe.Validation.Capability != tc.want[i] || probe.WireProtocol != tc.wire || len(probe.ResultHosts) == 0 {
					t.Fatalf("unexpected plan %d: %+v", i, probe)
				}
			}
		})
	}
}
