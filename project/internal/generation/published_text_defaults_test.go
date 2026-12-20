package generation

import (
	"encoding/json"
	"testing"
)

func TestPublishedTextDefaultPreservesExplicitRequestsAndProtocolFields(t *testing.T) {
	for _, tc := range []struct {
		protocol    TextProtocol
		input, want string
	}{
		{TextOpenAI, `{}`, `{"max_tokens":64}`},
		{TextOpenAI, `{"max_completion_tokens":90}`, `{"max_completion_tokens":90}`},
		{TextResponses, `{}`, `{"max_output_tokens":64}`},
		{TextResponses, `{"max_output_tokens":null}`, `{"max_output_tokens":null}`},
		{TextGemini, `{"generationConfig":{"temperature":0.3}}`, `{"generationConfig":{"maxOutputTokens":64,"temperature":0.3}}`},
		{TextAnthropic, `{}`, `{"max_tokens":64}`},
	} {
		var body map[string]json.RawMessage
		if err := json.Unmarshal([]byte(tc.input), &body); err != nil {
			t.Fatal(err)
		}
		if err := applyPublishedTextDefault(tc.protocol, body, 64); err != nil {
			t.Fatal(err)
		}
		got, _ := json.Marshal(body)
		if string(got) != tc.want {
			t.Fatalf("%s input %s: %s", tc.protocol, tc.input, got)
		}
	}
	body := map[string]json.RawMessage{"max_output_tokens": json.RawMessage("192")}
	if err := applyPublishedTextDefault(TextResponses, body, 64); err != nil {
		t.Fatal(err)
	}
	if err := applyResponsesLimit(body, 128); err == nil {
		t.Fatal("explicit over-limit value was hidden by default")
	}
}
