package models

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPublishedParameterProjectionRequiresSafeMatchingContractFields(t *testing.T) {
	var params map[string]any
	if err := json.Unmarshal([]byte(`{"size":{"values":["1024x1024"],"default":"1024x1024","note":"not for this surface"},"quality":"high","unsupported":"hidden","n":1}`), &params); err != nil {
		t.Fatal(err)
	}
	frozen := []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{"size":{"values":["1024x1024"]},"quality":{"values":["low"]},"n":{"minimum":1,"maximum":1}}}}`)
	item := PublicModel{Capability: "image_generation", Price: PublicPrice{Unit: "request"}, API: apiCapabilities("image_generation", frozen), Parameters: params}
	projectPublicCapabilities(&item, frozen, false)
	got, err := json.Marshal(item.Parameters)
	if err != nil || string(got) != `{"n":1,"size":{"default":"1024x1024","values":["1024x1024"]}}` {
		t.Fatalf("unsafe, unsupported or missing settings: %s %v", got, err)
	}
}

func TestPublishedParametersDoNotPromiseIncompatibleVideoSeconds(t *testing.T) {
	frozen := []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{"count":{"minimum":1,"maximum":1},"resolution":{"values":["720p"]}}},"raw_video_sources":{"images":2,"audios":1}}`)
	item := PublicModel{Capability: "video_generation", Price: PublicPrice{Unit: "request"}, API: apiCapabilities("video_generation", frozen),
		Parameters: map[string]any{"count": map[string]any{"minimum": float64(5), "maximum": float64(15)}, "resolution": "720p", "aspect_ratio": "1:1"}}
	projectPublicCapabilities(&item, frozen, false)
	got, err := json.Marshal(item.Parameters)
	if err != nil || string(got) != `{}` || len(item.API) != 0 {
		t.Fatalf("unexpected video projection: %s %#v %v", got, item.API, err)
	}
	compatible := []byte(strings.ReplaceAll(string(frozen), `"minimum":1,"maximum":1`, `"minimum":5,"maximum":15`))
	item.API = apiCapabilities("video_generation", compatible)
	item.Parameters = map[string]any{"count": map[string]any{"minimum": float64(5), "maximum": float64(15)}, "resolution": "720p", "aspect_ratio": "1:1"}
	projectPublicCapabilities(&item, compatible, false)
	got, err = json.Marshal(item.Parameters)
	if err != nil || string(got) != `{"reference_image":true,"resolution":"720p","seconds":{"maximum":15,"minimum":5,"required":true}}` || len(item.API) != 1 || item.API[0].MediaInputs["audios"] != 1 {
		t.Fatalf("compatible route was not advertised: %s %#v %v", got, item.API, err)
	}
	if got := apiCapabilities("video_generation", []byte(`{"raw_video_sources":{"videos":999}}`)); len(got) != 0 {
		t.Fatalf("non-executable route advertised: %#v", got)
	}
}

func TestPublishedTextLimitAndStreamingAreFromFrozenWireOnly(t *testing.T) {
	frozen := []byte(`{"activation_max_output_tokens":4096,"text_wire_protocols":["openai_chat"],"aicost_billing":{"group":"not for the public"}}`)
	item := PublicModel{Capability: "text", API: apiCapabilities("text", frozen), Parameters: map[string]any{"stream": true, "max_tokens": 9000}}
	projectPublicCapabilities(&item, frozen, false)
	got, err := json.Marshal(item)
	if err != nil || item.MaxOutputTokens != 4096 || len(item.Parameters) != 1 || item.Parameters["stream"] != true || len(item.API) != 2 || item.API[1].Streaming || strings.Contains(string(got), "not for the public") {
		t.Fatalf("unexpected text projection: %s %v", got, err)
	}
}

func TestPublishedTextTemperatureIsPerNativeProtocol(t *testing.T) {
	frozen := []byte(`{"platform_text_config_version":1,"activation_max_output_tokens":4096,"text_wire_protocols":["openai_chat","gemini_generate_content"],"platform_text_temperature":{"openai_chat":{"minimum":0.2,"maximum":0.8,"required":true},"gemini_generate_content":{"maximum":1,"default":0.7}}}`)
	item := PublicModel{Capability: "text", API: apiCapabilities("text", frozen)}
	projectPublicCapabilities(&item, frozen, false)
	if len(item.API) != 3 || item.API[0].Temperature == nil || !item.API[0].Temperature.Required ||
		item.API[1].Temperature == nil || item.API[1].Temperature.Default == nil || *item.API[1].Temperature.Default != 0.7 {
		t.Fatalf("incorrect protocol temperature projection: %+v", item.API)
	}
}
