package contract

import (
	"encoding/json"
	"testing"
)

func TestStreamingChatDSHRequestShape(t *testing.T) {
	const base = `"model":"gpt-6.2-sol","stream":true,"stream_options":{"include_usage":true},"max_completion_tokens":128,"messages":[{"role":"system","content":"Test instructions"},{"role":"user","content":[{"type":"text","text":"Hello"}]}]`
	const store = `,"store":false`
	const tools = `,"tools":[{"type":"function","function":{"name":"synthetic_tool","parameters":{"type":"object"}}}]`
	for _, tc := range []struct {
		name  string
		extra string
		valid bool
	}{
		{"pure text", "", true},
		{"DSH shape", store + tools + `,"future_sampling":{"factor":0.8}`, true},
		{"store alone", store, true},
		{"tools alone", tools, true},
		{"persistent storage is not forwarded", `,"store":true`, false},
		{"routing override is not forwarded", `,"base_url":"https://example.invalid"`, false},
		{"hosted resources are not forwarded", `,"file_ids":["file-example"]`, false},
		{"hosted tools are not forwarded", `,"tools":[{"type":"file_search","file_ids":["file-example"]}]`, false},
		{"opaque tool schemas can use reserved words", `,"tools":[{"type":"function","function":{"parameters":{"properties":{"file_id":{"type":"string"}}}}}]`, true},
		{"multiple choices remain unsupported", `,"n":2`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]json.RawMessage
			if err := json.Unmarshal([]byte("{"+base+tc.extra+"}"), &body); err != nil {
				t.Fatal(err)
			}
			if got := ValidStreamingChatRequest(body); got != tc.valid {
				t.Fatalf("ValidStreamingChatRequest = %t, want %t", got, tc.valid)
			}
		})
	}
}

func TestChatToolHistory(t *testing.T) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"model":"gpt-6.2-sol","stream":false,"messages":[{"role":"assistant","content":null,"tool_calls":[{"id":"call_test","type":"function","function":{"name":"synthetic_tool","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_test","content":"result"}]}`), &body); err != nil {
		t.Fatal(err)
	}
	if !ValidChatRequest(body) {
		t.Fatal("tool history rejected")
	}
	body["messages"] = json.RawMessage(`[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid"}}]}]`)
	if ValidChatRequest(body) {
		t.Fatal("remote media unexpectedly accepted")
	}
}

func TestChatAcceptsCallerOutputLengthAboveFormerPlatformCeiling(t *testing.T) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"model":"gpt-6.2-sol","stream":true,"stream_options":{"include_usage":true},"max_tokens":65536,"messages":[{"role":"user","content":"hello"}]}`), &body); err != nil {
		t.Fatal(err)
	}
	if !ValidStreamingChatRequest(body) {
		t.Fatal("caller output length was rejected")
	}
	body["max_completion_tokens"] = json.RawMessage("8192")
	if ValidStreamingChatRequest(body) {
		t.Fatal("conflicting output limits were accepted")
	}
}
