package generation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/textstream"
)

func TestChatOnlyCapsOversizedValidTokenLimit(t *testing.T) {
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		body := map[string]json.RawMessage{field: json.RawMessage(`16384`)}
		clamped, err := constrainChatOutput(body, 4096, true)
		if err != nil || !clamped || string(body[field]) != "4096" || len(body) != 1 {
			t.Fatalf("wrong effective cap: %+v, %v", body, err)
		}
		body[field] = json.RawMessage(`13`)
		if clamped, err := constrainChatOutput(body, 4096, true); err != nil || clamped || string(body[field]) != "13" {
			t.Fatalf("smaller limit changed: %+v, %v", body, err)
		}
		body[field] = json.RawMessage(`0`)
		if _, err := constrainChatOutput(body, 4096, true); !errors.Is(err, ErrStoreInput) {
			t.Fatal("zero accepted")
		}
	}
	if _, err := constrainChatOutput(bridgeTestBody(t, `{"max_tokens":8192,"max_completion_tokens":10}`), 4096, true); !errors.Is(err, ErrStoreInput) {
		t.Fatal("conflicting fields accepted")
	}
}

func bridgeTestBody(t *testing.T, raw string) map[string]json.RawMessage {
	t.Helper()
	var out map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestChatBridgeInputUsesNativeShapeAndActivationLimit(t *testing.T) {
	const request = `{"model":"reviewed-upstream","messages":[{"role":"system","content":"instructions"},{"role":"developer","content":"constraints"},{"role":"user","content":[{"type":"text","text":"Hello"},{"type":"text","text":"!"}]},{"role":"assistant","content":"reply"},{"role":"user","content":"Next"}],"n":1,"stream":true,"stream_options":{"include_usage":true},"temperature":0.3,"top_p":0.8}`
	for _, tc := range []struct {
		wire, expected string
	}{
		{wireOpenAIResponses, `{"input":[{"role":"system","content":[{"type":"input_text","text":"instructions"}]},{"role":"developer","content":[{"type":"input_text","text":"constraints"}]},{"role":"user","content":[{"type":"input_text","text":"Hello"},{"type":"input_text","text":"!"}]},{"role":"assistant","content":"reply"},{"role":"user","content":[{"type":"input_text","text":"Next"}]}],"max_output_tokens":128,"model":"reviewed-upstream","store":false,"stream":true,"temperature":0.3,"top_p":0.8}`},
		{wireGeminiText, `{"contents":[{"role":"user","parts":[{"text":"Hello"},{"text":"!"}]},{"role":"model","parts":[{"text":"reply"}]},{"role":"user","parts":[{"text":"Next"}]}],"generationConfig":{"maxOutputTokens":128,"temperature":0.3,"topP":0.8},"model":"reviewed-upstream","stream":true,"systemInstruction":{"parts":[{"text":"instructions"},{"text":"constraints"}]}}`},
	} {
		t.Run(tc.wire, func(t *testing.T) {
			input := bridgeTestBody(t, request)
			if err := applyActivationTextLimit(input, 128); err != nil {
				t.Fatal(err)
			}
			w, out, err := prepareTextProtocol(TextOpenAI, tc.wire, input)
			got, _ := json.Marshal(out)
			if err != nil || !w.streaming || w.chatBridge != tc.wire || string(got) != tc.expected {
				t.Fatalf("wire=%+v err=%v got=%s", w, err, got)
			}
			input = bridgeTestBody(t, request)
			input["max_completion_tokens"] = json.RawMessage(`129`)
			if !errors.Is(applyActivationTextLimit(input, 128), ErrStoreInput) {
				t.Fatal("accepted a token limit above the frozen contract")
			}
			input["max_completion_tokens"] = json.RawMessage(`32`)
			if err := applyActivationTextLimit(input, 128); err != nil {
				t.Fatal(err)
			}
			_, out, err = prepareTextProtocol(TextOpenAI, tc.wire, input)
			got, _ = json.Marshal(out)
			if err != nil || !strings.Contains(string(got), `:32`) {
				t.Fatalf("did not preserve max_completion_tokens: %s %v", got, err)
			}
		})
	}
}

func TestChatBridgeRejectsUnsupportedInputRatherThanDroppingIt(t *testing.T) {
	const request = `{"model":"mapped","stream":true,"messages":[{"role":"user","content":"hello"}]}`
	for _, raw := range []string{
		`"tools":[{}]`, `"tool_choice":"none"`, `"functions":[]`, `"response_format":{"type":"json_object"}`,
		`"reasoning_effort":"low"`, `"modalities":["text"]`, `"store":false`, `"logprobs":false`, `"stop":"x"`,
		`"max_tokens":2,"max_completion_tokens":3`, `"max_tokens":null`, `"n":2`, `"temperature":null`, `"top_p":2`,
		`"stream_options":{"include_usage":null}`, `"stream_options":{"include_usage":true,"include_usage":false}`, `"stream_options":{"include_obfuscation":true}`,
	} {
		for _, wire := range []string{wireOpenAIResponses, wireGeminiText} {
			if _, _, err := prepareTextProtocol(TextOpenAI, wire, bridgeTestBody(t, request[:len(request)-1]+","+raw+"}")); !errors.Is(err, ErrStoreInput) {
				t.Errorf("%s accepted %s (%v)", wire, raw, err)
			}
		}
	}
	for _, raw := range []string{
		`[{"role":"user","name":"other","content":"hi"}]`, `[{"role":"tool","content":"hi"}]`, `[{"role":"assistant","content":null}]`,
		`[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid"}}]}]`,
		`[{"role":"user","content":[{"type":"text","text":"hi","text":"bye"}]}]`,
	} {
		for _, wire := range []string{wireOpenAIResponses, wireGeminiText} {
			body := bridgeTestBody(t, request)
			body["messages"] = json.RawMessage(raw)
			if _, _, err := prepareTextProtocol(TextOpenAI, wire, body); !errors.Is(err, ErrStoreInput) {
				t.Errorf("%s accepted %s (%v)", wire, raw, err)
			}
		}
	}
	body := bridgeTestBody(t, request)
	body["messages"] = json.RawMessage(`[{"role":"user","content":"hello"},{"role":"system","content":"late"}]`)
	if _, _, err := prepareTextProtocol(TextOpenAI, wireGeminiText, body); !errors.Is(err, ErrStoreInput) {
		t.Errorf("late system instruction moved ahead of user message: %v", err)
	}
}

func TestChatBridgeProjectsNativeJSONAndSSE(t *testing.T) {
	const resp = `{"object":"response","id":"private","status":"completed","output":[{"type":"reasoning","summary":[{"text":"private"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello\n\nevent: spoof"}]}]}`
	const gen = `{"modelVersion":"private","candidates":[{"content":{"role":"model","parts":[{"text":"private","thought":true},{"text":"hello\n\nevent: spoof","thoughtSignature":"private"}]},"finishReason":"MAX_TOKENS"}]}`
	usage := &textstream.Usage{PromptTokens: 4, CompletionTokens: 2, TotalTokens: 6, Raw: json.RawMessage(`{"prompt_tokens_details":{"cached_tokens":1},"private":"must not leak"}`)}
	for _, tc := range []struct {
		name, wire, finish string
		stream             bool
		frames             []string
	}{
		{"responses JSON", wireOpenAIResponses, "stop", false, []string{resp}},
		{"gemini JSON", wireGeminiText, "length", false, []string{gen}},
		{"responses SSE", wireOpenAIResponses, "stop", true, []string{
			"id: private\r\nevent: response.output_text.delta\r\ndata: {\"type\":\"response.output_text.delta\",\r\ndata: \"output_index\":1,\"content_index\":0,\"delta\":\"hello\\n\\nevent: spoof\"}\r\n\r\n",
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + resp + "}\n\n",
		}},
		{"responses snapshot SSE", wireOpenAIResponses, "stop", true, []string{
			"data: {\"type\":\"response.completed\",\"response\":" + resp + "}\n\n",
		}},
		{"gemini SSE", wireGeminiText, "length", true, []string{"id: private\ndata: " + gen + "\n\n", "data: {\"usageMetadata\":{}}\n\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			var upstreamFinished bool
			native := func(_ context.Context, _ []byte, stream bool, emit func([]byte) error) (textstream.Result, error) {
				if stream != tc.stream {
					t.Fatalf("stream mismatch")
				}
				for _, frame := range tc.frames {
					if err := emit([]byte(frame)); err != nil {
						t.Fatal(err)
					}
				}
				upstreamFinished = true
				return textstream.Result{Complete: true, RequestID: "evidence", Usage: usage}, nil
			}
			result, err := bridgeChatOutput(native, tc.wire, tc.stream)(t.Context(), nil, func(frame []byte) error {
				if !upstreamFinished && (strings.Contains(string(frame), `[DONE]`) || strings.Contains(string(frame), `"finish_reason":"`)) {
					t.Fatal("published successful terminal before native completion")
				}
				out.Write(frame)
				return nil
			})
			got := out.String()
			if err != nil || !result.Complete || result.RequestID != "evidence" || result.Usage != usage || strings.Contains(got, "private") ||
				!strings.Contains(got, `"role":"assistant"`) || strings.Count(got, `hello\n\nevent: spoof`) != 1 || strings.Contains(got, "\nevent: spoof") ||
				!strings.Contains(got, `"finish_reason":"`+tc.finish+`"`) || !strings.Contains(got, `"total_tokens":6`) || !strings.Contains(got, `"cached_tokens":1`) ||
				(tc.stream && !strings.HasSuffix(got, "data: [DONE]\n\n")) || (!tc.stream && !json.Valid([]byte(got))) {
				t.Fatalf("result %+v err %v output %s", result, err, got)
			}
		})
	}
}

func TestChatBridgeContinuesEvidenceButNeverSignalsSuccessOnBadOutput(t *testing.T) {
	for _, tc := range []struct {
		name, wire, frame string
		transportErr      error
		wantErr           error
	}{
		{"unsupported response output", wireOpenAIResponses, `{"type":"response.function_call_arguments.delta","delta":"untrusted"}`, nil, ErrTextProtocolOutput},
		{"mixed gemini output", wireGeminiText, `{"candidates":[{"content":{"parts":[{"text":"not delivered"},{"functionCall":{"name":"lookup"}}]},"finishReason":"STOP"}]}`, nil, ErrTextProtocolOutput},
		{"multiple gemini candidates", wireGeminiText, `{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}]}`, nil, ErrTextProtocolOutput},
		{"truncated gemini", wireGeminiText, `{"candidates":[{"content":{"parts":[{"text":"partial"}]}}]}`, textstream.ErrResponse, textstream.ErrResponse},
		{"native complete but unprojectable", wireGeminiText, `{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL"}]}`, nil, ErrTextProtocolOutput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var called int
			var out strings.Builder
			native := func(_ context.Context, _ []byte, _ bool, emit func([]byte) error) (textstream.Result, error) {
				called++
				if err := emit([]byte("data: " + tc.frame + "\n\n")); err != nil {
					t.Fatalf("bridge cut off upstream evidence: %v", err)
				}
				return textstream.Result{Complete: tc.transportErr == nil, RequestID: "evidence"}, tc.transportErr
			}
			result, err := bridgeChatOutput(native, tc.wire, true)(t.Context(), nil, func(frame []byte) error {
				out.Write(frame)
				return nil
			})
			if !errors.Is(err, tc.wantErr) || result.Complete != (tc.transportErr == nil) || result.RequestID != "evidence" || called != 1 ||
				strings.Contains(out.String(), "[DONE]") || strings.Contains(out.String(), `"finish_reason":"`) || strings.Contains(out.String(), "not delivered") {
				t.Fatalf("result %+v err %v calls %d output %s", result, err, called, out.String())
			}
		})
	}
}

type chatBridgeTestUpstream struct {
	TextUpstream // Unselected methods must not be called.
	called       []string
}

func (u *chatBridgeTestUpstream) Responses(_ context.Context, _ []byte, _ bool, emit func([]byte) error) (textstream.Result, error) {
	u.called = append(u.called, wireOpenAIResponses)
	err := emit([]byte(`{"object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}`))
	return textstream.Result{Complete: err == nil}, err
}

func (u *chatBridgeTestUpstream) Gemini(_ context.Context, _ []byte, _ bool, emit func([]byte) error) (textstream.Result, error) {
	u.called = append(u.called, wireGeminiText)
	err := emit([]byte(`{"promptFeedback":{"blockReason":"SAFETY","blockReasonMessage":"private"}}`))
	return textstream.Result{Complete: err == nil}, err
}

func TestChatBridgeDispatchCallsExactlyOneFrozenNativeEndpoint(t *testing.T) {
	for _, tc := range []struct{ wire, finish string }{
		{wireOpenAIResponses, "length"}, {wireGeminiText, "content_filter"},
	} {
		upstream := &chatBridgeTestUpstream{}
		body := bridgeTestBody(t, `{"model":"mapped","stream":false,"messages":[{"role":"user","content":"hello"}]}`)
		w, converted, err := prepareTextProtocol(TextOpenAI, tc.wire, body)
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(converted)
		fallback := func(context.Context, []byte, func([]byte) error) (textstream.Result, error) {
			t.Fatal("attempted fallback dispatch")
			return textstream.Result{}, nil
		}
		var out strings.Builder
		r, err := w.stream(upstream, fallback)(t.Context(), payload, func(frame []byte) error {
			out.Write(frame)
			return nil
		})
		if err != nil || !r.Complete || len(upstream.called) != 1 || upstream.called[0] != tc.wire ||
			!strings.Contains(out.String(), `"finish_reason":"`+tc.finish+`"`) || strings.Contains(out.String(), "private") {
			t.Fatalf("wire=%s calls=%v result=%+v err=%v payload=%s output=%s", tc.wire, upstream.called, r, err, payload, out.String())
		}
	}
}
