package generation

import (
	"encoding/json"
	"errors"
	"testing"

	"ai-drama-studio-server/internal/textstream"
)

func TestXiaoxiaoProductionChatStreamingAdmission(t *testing.T) {
	for _, tc := range []struct {
		model, stream, extra string
		statement            bool
		want                 error
	}{
		{"gpt-6.2-sol", "true", "", true, nil},
		{"gpt-6.2-sol", "false", "", true, nil},
		{"gpt-6.2-sol", "true", "", false, ErrModelStreamingUnavailable},
		{"other", "true", "", true, ErrModelStreamingUnavailable},
		{"gpt-6.2-sol", "true", `,"tools":[],"store":false,"future_option":true`, true, nil},
		{"gpt-6.2-sol", "true", `,"store":true`, true, ErrStoreInput},
	} {
		var body map[string]json.RawMessage
		if err := json.Unmarshal([]byte(`{"model":"`+tc.model+`","stream":`+tc.stream+`,"messages":[{"role":"user","content":"hi"}]`+tc.extra+`}`), &body); err != nil {
			t.Fatal(err)
		}
		wire, body, err := prepareTextProtocol(TextOpenAI, "", body)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateXiaoxiaoProductionChat(tc.model, TextOpenAI, wire, tc.statement, body); !errors.Is(err, tc.want) {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}

func TestCanonicalTextDispatchPrefersNativeWireWithoutWideningSupport(t *testing.T) {
	for _, tt := range []struct {
		wires    []string
		protocol TextProtocol
		want     string
		denied   bool
	}{
		{[]string{wireOpenAIChat, wireAnthropic, wireOpenAIResponses, wireGeminiText}, TextAnthropic, wireAnthropic, false},
		{[]string{wireOpenAIChat, wireAnthropic, wireOpenAIResponses, wireGeminiText}, TextOpenAI, "", false},
		{[]string{wireOpenAIChat, wireOpenAIResponses}, TextResponses, wireOpenAIResponses, false},
		{[]string{wireOpenAIChat, wireGeminiText}, TextGemini, wireGeminiText, false},
		{[]string{wireGeminiText}, TextOpenAI, wireGeminiText, false},
		{[]string{wireGeminiText, wireOpenAIResponses}, TextOpenAI, wireOpenAIResponses, false},
		{[]string{wireGeminiText, wireOpenAIResponses, wireAnthropic}, TextOpenAI, wireAnthropic, false},
		{[]string{wireOpenAIResponses}, "", "", true},
		{[]string{wireAnthropic}, TextResponses, "", true},
		{[]string{wireAnthropic}, TextOpenAI, wireAnthropic, false},
		{[]string{wireOpenAIChat}, TextAnthropic, "", false},
	} {
		wire, err := (dispatchContract{TextWireProtocols: tt.wires}).textWire(tt.protocol)
		if wire != tt.want || (err != nil) != tt.denied || (tt.denied && !errors.Is(err, ErrAdmission)) {
			t.Fatalf("wires %v with %s = %s/%v; want %s, denied=%t", tt.wires, tt.protocol, wire, err, tt.want, tt.denied)
		}
	}
}

func TestPublishedTextProtocolDoesNotUseLegacyBridge(t *testing.T) {
	contract := dispatchContract{TextWireProtocols: []string{wireOpenAIResponses}, PlatformTextVersion: 2}
	if _, err := contract.textWire(TextOpenAI); !errors.Is(err, ErrAdmission) {
		t.Fatalf("unadvertised Chat allowed: %v", err)
	}
	if wire, err := contract.textWire(TextResponses); err != nil || wire != wireOpenAIResponses {
		t.Fatalf("advertised Responses = %s, %v", wire, err)
	}
}

func TestTextProtocolDispatchUsesFrozenTransport(t *testing.T) {
	for _, tc := range []struct {
		name, upstream, body string
		protocol             TextProtocol
		chat, anthropic      bool
		wantErr              error
	}{
		{"native chat", "", `{"model":"mapped","stream":true,"messages":[{"role":"user","content":[{"type":"image_url"}]}],"tools":[{}],"stream_options":{"include_usage":false,"include_obfuscation":true}}`, TextOpenAI, true, false, nil},
		{"native anthropic", "anthropic_messages", `{"model":"mapped","stream":false,"max_tokens":32,"messages":[{"role":"user","content":[{"type":"image"}]}],"tools":[{}]}`, TextAnthropic, false, true, nil},
		{"cross anthropic non-stream", "", `{"model":"mapped","stream":false,"max_tokens":32,"system":"help","messages":[{"role":"user","content":"hi"}],"stop_sequences":["bye"]}`, TextAnthropic, false, false, nil},
		{"cross anthropic stream denied", "", `{"model":"mapped","stream":true,"max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`, TextAnthropic, false, false, ErrProtocolStreaming},
		{"cross anthropic tools denied", "", `{"model":"mapped","stream":false,"max_tokens":32,"messages":[{"role":"user","content":"hi"}],"tools":[{}]}`, TextAnthropic, false, false, ErrStoreInput},
		{"cross openai stream", "anthropic_messages", `{"model":"mapped","stream":true,"max_completion_tokens":32,"messages":[{"role":"user","content":"hi"}],"n":1}`, TextOpenAI, false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]json.RawMessage
			_ = json.Unmarshal([]byte(tc.body), &body)
			wire, out, err := prepareTextProtocol(tc.protocol, tc.upstream, body)
			if !errors.Is(err, tc.wantErr) || wire.nativeChat != tc.chat || wire.nativeAnthropic != tc.anthropic {
				t.Fatalf("wire=%+v, err=%v", wire, err)
			}
			if err != nil {
				return
			}
			if (tc.chat || tc.anthropic) && string(out["tools"]) != `[{}]` {
				t.Fatalf("native fields lost: %+v", out)
			}
			if tc.chat && string(out["stream_options"]) != `{"include_obfuscation":true,"include_usage":true}` {
				t.Fatalf("stream options lost: %s", out["stream_options"])
			}
			if !tc.chat && !tc.anthropic {
				payload, _ := json.Marshal(out)
				if textstream.ValidateMessages(payload) != nil {
					t.Fatalf("invalid cross-protocol payload: %s", payload)
				}
				if tc.protocol == TextAnthropic && (string(out["stop"]) != `["bye"]` || string(out["messages"]) != `[{"content":"help","role":"system"},{"role":"user","content":"hi"}]`) {
					t.Fatalf("cross stop/system not preserved: %s", payload)
				}
			}
		})
	}
}

func TestResponsesInputAndFrozenWire(t *testing.T) {
	valid := `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]},{"type":"function_call_output","call_id":"call_test","output":"sunny"}],"tools":[{"type":"function","name":"weather"}],"stream":true,"store":false,"new_sampling_option":0.1}`
	var body map[string]json.RawMessage
	_ = json.Unmarshal([]byte(valid), &body)
	if err := validateResponsesInput(body); err != nil {
		t.Fatal(err)
	}
	if err := applyResponsesLimit(body, 250); err != nil || string(body["max_output_tokens"]) != "250" {
		t.Fatalf("failed to apply frozen output limit: %s %v", body["max_output_tokens"], err)
	}
	if err := applyResponsesLimit(body, 249); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("ignored frozen output limit: %v", err)
	}
	if dispatch, _, err := prepareTextProtocol(TextResponses, wireOpenAIResponses, body); err != nil || !dispatch.nativeResponses || !dispatch.streaming {
		t.Fatalf("native Responses not selected: %+v %v", dispatch, err)
	}
	if got := string(body["new_sampling_option"]); got != "0.1" {
		t.Fatalf("native extension was not preserved: %s", got)
	}
	for _, tc := range []struct {
		p TextProtocol
		w string
	}{{TextAnthropic, wireOpenAIResponses}, {TextResponses, ""}, {TextResponses, "anthropic_messages"}} {
		if _, _, err := prepareTextProtocol(tc.p, tc.w, body); !errors.Is(err, ErrAdmission) {
			t.Fatalf("unexpected protocol fallback: %+v %v", tc, err)
		}
	}
	for _, input := range []string{
		`{"input":"x","stream":false,"store":true}`,
		`{"input":"x","stream":false,"background":true}`,
		`{"input":"x","stream":false,"previous_response_id":"resp_other"}`,
		`{"input":"x","stream":false,"previousResponseId":"resp_other"}`,
		`{"input":"x","stream":false,"Tools":[{"type":"file_search"}]}`,
		`{"input":[{"type":"item_reference","id":"msg_other"}],"stream":false}`,
		`{"input":[{"role":"user","content":[{"type":"input_file","file_id":"file_other"}]}],"stream":false}`,
		`{"input":"x","stream":false,"tools":[{"type":"file_search","vector_store_ids":["vs_other"]}]}`,
	} {
		body = nil
		_ = json.Unmarshal([]byte(input), &body)
		if err := validateResponsesInput(body); !errors.Is(err, ErrStoreInput) {
			t.Fatalf("accepted unintended state: %s, %v", input, err)
		}
	}
}

func TestGeminiInputAndFrozenWire(t *testing.T) {
	valid := `{"contents":[{"role":"user","parts":[{"text":"Describe"},{"inlineData":{"mimeType":"image/png","data":"AA=="}}]},{"role":"model","parts":[{"functionCall":{"name":"lookup"},"thoughtSignature":"opaque"}]}],"tools":[{"functionDeclarations":[{"name":"lookup"}]}],"generationConfig":{"temperature":0.3,"thinkingConfig":{"thinkingLevel":"HIGH"}},"stream":true}`
	var body map[string]json.RawMessage
	_ = json.Unmarshal([]byte(valid), &body)
	if err := validateGeminiInput(body); err != nil {
		t.Fatal(err)
	}
	if err := applyGeminiLimit(body, 406); err != nil || string(body["generationConfig"]) != `{"maxOutputTokens":406,"temperature":0.3,"thinkingConfig":{"thinkingLevel":"HIGH"}}` {
		t.Fatalf("failed to apply ceiling without overwriting config: %s %v", body["generationConfig"], err)
	}
	if err := applyGeminiLimit(body, 405); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("ignored gemini output ceiling: %v", err)
	}
	for _, tc := range []struct {
		p TextProtocol
		w string
	}{{TextGemini, ""}, {TextGemini, wireOpenAIResponses}} {
		if _, _, err := prepareTextProtocol(tc.p, tc.w, body); !errors.Is(err, ErrAdmission) {
			t.Fatalf("unexpected protocol fallback: %+v %v", tc, err)
		}
	}
	if wire, _, err := prepareTextProtocol(TextGemini, wireGeminiText, body); err != nil || !wire.nativeGemini || !wire.streaming {
		t.Fatalf("unexpected native Gemini wire: %+v %v", wire, err)
	}
	for _, raw := range []string{
		`{"contents":[{"parts":[{"fileData":{"fileUri":"files/other"}}]}],"stream":false}`,
		`{"contents":[{"parts":[{"text":"x"}]}],"stream":false,"cachedContent":"cachedContents/other"}`,
		`{"contents":[{"parts":[{"text":"x"}]}],"stream":false,"tools":[{"googleSearch":{}}]}`,
		`{"contents":[{"parts":[{"text":"x"}]}],"stream":false,"generationConfig":{"max_output_tokens":1000}}`,
		`{"contents":[{"parts":[{"text":"x"}]}],"stream":false,"generationConfig":{"responseModalities":["IMAGE"]}}`,
	} {
		body = nil
		_ = json.Unmarshal([]byte(raw), &body)
		if err := validateGeminiInput(body); !errors.Is(err, ErrStoreInput) {
			t.Fatalf("accepted unintended Gemini request: %s (%v)", raw, err)
		}
	}
}

func TestGeminiTopLevelNativeExtensionsKeepResourceBoundary(t *testing.T) {
	for _, tc := range []struct {
		extension string
		ok        bool
	}{
		{`"newStatelessOption":{"level":"medium"}`, true},
		{`"cached_content":"cachedContents/shared"`, false},
		{`"Tools":[{"googleSearch":{}}]`, false},
	} {
		var body map[string]json.RawMessage
		err := json.Unmarshal([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"stream":false,`+tc.extension+`}`), &body)
		if err != nil || (validateGeminiInput(body) == nil) != tc.ok {
			t.Fatalf("unexpected validation for %s", tc.extension)
		}
	}
}
