package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/requestlimit"
	"github.com/gin-gonic/gin"
)

type protocolAuthFunc func(context.Context, string) (apikey.Key, error)

func (f protocolAuthFunc) Authenticate(ctx context.Context, key string) (apikey.Key, error) {
	return f(ctx, key)
}

type protocolSubmitFunc func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error)

func (f protocolSubmitFunc) Submit(ctx context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
	return f(ctx, req, emit)
}

var gatewayTestKey = "sk-" + strings.Repeat("A", 43)

func TestChatManifestHeadersBeforeJSONAndSSE(t *testing.T) {
	for _, streamed := range []bool{false, true} {
		r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
			req.TextSkillManifest(map[string]string{
				"X-Skill-Manifest": "encoded", "X-Skill-Manifest-Sha256": strings.Repeat("a", 64),
			})
			if streamed {
				if err := emit([]byte("data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"media_render\"}}]}\n\n")); err != nil {
					t.Fatal(err)
				}
				if err := emit([]byte("data: [DONE]\n\n")); err != nil {
					t.Fatal(err)
				}
			} else if err := emit([]byte(`{"object":"chat.completion","choices":[{"message":{"role":"assistant","content":"media_render"}}]}`)); err != nil {
				t.Fatal(err)
			}
			return generation.SubmitResult{Status: "succeeded"}, nil
		})
		body := `{"model":"public-model","stream":false,"messages":[{"role":"user","content":"hi"}],"skill":{"stage":"entities","option_ids":["art.guofeng-3d"]}}`
		if streamed {
			body = strings.Replace(body, `"stream":false`, `"stream":true`, 1)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", body))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "media_render") || w.Result().Header.Get("X-Skill-Manifest") != "encoded" ||
			w.Result().Header.Get("X-Skill-Manifest-Sha256") != strings.Repeat("a", 64) {
			t.Fatalf("stream=%v status=%d headers=%v body=%s", streamed, w.Code, w.Result().Header, w.Body)
		}
	}
}

func protocolTestRouter(t *testing.T, f protocolSubmitFunc) *gin.Engine {
	t.Helper()
	r := gin.New()
	RegisterTextProtocolRoutes(r, f, protocolAuthFunc(func(_ context.Context, secret string) (apikey.Key, error) {
		if secret != gatewayTestKey {
			return apikey.Key{}, apikey.ErrNotFound
		}
		return apikey.Key{ID: "key", UserID: "owner"}, nil
	}))
	return r
}

func protocolTestRequest(path, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if path == "/v1/messages" {
		req.Header.Set("X-Api-Key", gatewayTestKey)
		req.Header.Set("Anthropic-Version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+gatewayTestKey)
	}
	return req
}

const chatRequest = `{"model":"public-model","stream":true,"messages":[{"role":"user","content":"hi"}]}`
const messagesRequest = `{"model":"public-model","max_tokens":16,"stream":true,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}]}`

func TestUnavailableChatStreamingReturns400NotModelNotFound(t *testing.T) {
	r := protocolTestRouter(t, func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error) {
		return generation.SubmitResult{}, generation.ErrModelStreamingUnavailable
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", chatRequest))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"streaming_unavailable"`) || w.Header().Get("Request-Id") == "" {
		t.Fatalf("unexpected error: %d %s", w.Code, w.Body)
	}
}

func TestPendingUsageIsNotReportedAsQuotaExhaustion(t *testing.T) {
	r := protocolTestRouter(t, func(_ context.Context, _ generation.SubmitRequest, _ func([]byte) error) (generation.SubmitResult, error) {
		return generation.SubmitResult{}, generation.ErrPriorUsagePending
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", chatRequest))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"prior_usage_pending"`) || strings.Contains(w.Body.String(), `"insufficient_quota"`) {
		t.Fatalf("unexpected result: %d %s", w.Code, w.Body)
	}
}

func TestUnavailableXiaoxiaoBillingTermsAreNotAnInputError(t *testing.T) {
	err := generation.ErrXiaoxiaoBillingTermsUnavailable
	status, code, message := generationErrorDetails(err)
	if status != http.StatusServiceUnavailable || code != "MODEL_BILLING_UNAVAILABLE" || !strings.Contains(message, "联系运营") {
		t.Fatalf("unexpected browser error: %d %s %s", status, code, message)
	}
	r := protocolTestRouter(t, func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error) {
		return generation.SubmitResult{}, err
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", chatRequest))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"model_billing_unavailable"`) ||
		!strings.Contains(w.Body.String(), "Contact the platform operator") || strings.Contains(w.Body.String(), "reference tariff") {
		t.Fatalf("unexpected protocol error: %d %s", w.Code, w.Body)
	}
}

func TestChatAdapterReportsRejectedField(t *testing.T) {
	r := protocolTestRouter(t, func(_ context.Context, _ generation.SubmitRequest, _ func([]byte) error) (generation.SubmitResult, error) {
		return generation.SubmitResult{}, &generation.TextParameterError{Param: "tools", Message: "Tool calling is not supported by this adapter."}
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", chatRequest))
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"param":"tools"`) || !strings.Contains(w.Body.String(), "Tool calling is not supported") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestChatReturnsSanitizedUpstreamErrorAndNeverLeaksCredentials(t *testing.T) {
	r := protocolTestRouter(t, func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error) {
		return generation.SubmitResult{JobID: "job", Status: "submit_unknown", UpstreamHTTPStatus: http.StatusBadRequest,
			UpstreamErrorBody: []byte(`{"error":{"code":"invalid_image","message":"Unsupported image detail value","param":"messages"},"debug":"private"}`)}, generation.ErrReconciliation
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", chatRequest))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"invalid_image"`) ||
		!strings.Contains(w.Body.String(), `"param":"messages"`) || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("upstream error was not safely projected: %d %s", w.Code, w.Body)
	}
}

func TestChatSanitizesUnsafeUpstreamErrorText(t *testing.T) {
	status, code, message, param := publicUpstreamTextError(http.StatusBadRequest,
		[]byte(`{"error":{"code":"bad","message":"bad token sk-supersecret","param":"Authorization: Bearer secret"}}`))
	if status != http.StatusBadRequest || code != "bad" || message != "The upstream rejected this request." || param != "" {
		t.Fatalf("unsafe error escaped sanitization: %d %q %q %q", status, code, message, param)
	}
}

func TestChatValidationLogsRequestSettingsWithoutContentOrKey(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	r := protocolTestRouter(t, func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error) {
		t.Fatal("invalid request must not reach submission")
		return generation.SubmitResult{}, nil
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", `{"model":"public-model","stream":false,"messages":[{"role":"user","content":"private-prompt"}],"stream_options":{"include_usage":true}}`))
	var event, diagnostic map[string]any
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	firstErr := decoder.Decode(&event)
	secondErr := decoder.Decode(&diagnostic)
	request, _ := diagnostic["request"].(string)
	if w.Code != http.StatusBadRequest || firstErr != nil || secondErr != nil ||
		event["request_id"] != w.Header().Get("Request-Id") || w.Header().Get("Request-Id") == "" ||
		event["reason"] != "stream_options is only valid for streaming Chat Completions." ||
		diagnostic["request_id"] != event["request_id"] || diagnostic["code"] != "invalid_request" ||
		!strings.Contains(request, `"include_usage":true`) ||
		strings.Contains(logs.String(), "private-prompt") || strings.Contains(logs.String(), gatewayTestKey) {
		t.Fatalf("unexpected diagnostic: status=%d log=%s", w.Code, logs.String())
	}
}

func TestChatOutputCapHeaderIsAvailableBeforeStreaming(t *testing.T) {
	r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		req.TextOutputCapped(4096)
		before := req.TextStreamBytesWritten()
		if err := emit([]byte("data: {\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{}}\n\n")); err != nil || req.TextStreamBytesWritten() != before {
			t.Fatalf("filtered usage was counted as forwarded: %v", err)
		}
		if err := emit([]byte("data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n")); err != nil {
			t.Fatal(err)
		}
		if req.TextStreamBytesWritten() <= 0 {
			t.Fatal("streamed content was not counted as forwarded")
		}
		if err := emit([]byte("data: [DONE]\n\n")); err != nil {
			t.Fatal(err)
		}
		return generation.SubmitResult{Status: "succeeded"}, nil
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", chatRequest))
	if w.Code != 200 || w.Result().Header.Get("X-Effective-Max-Output-Tokens") != "4096" || !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("got %d %v %s", w.Code, w.Result().Header, w.Body)
	}
}

func TestChatBridgeDeliveryErrorNeverEmitsSuccessTerminal(t *testing.T) {
	for _, streamed := range []bool{false, true} {
		r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
			req.TextProtocolJob("platform-job")
			if streamed {
				if err := emit([]byte("data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n")); err != nil {
					t.Fatal(err)
				}
			}
			return generation.SubmitResult{JobID: "platform-job", Status: "succeeded"}, generation.ErrTextProtocolOutput
		})
		w := httptest.NewRecorder()
		body := strings.Replace(chatRequest, `"stream":true`, fmt.Sprintf(`"stream":%t`, streamed), 1)
		r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", body))
		if w.Header().Get("X-Generation-Job-Id") != "platform-job" || strings.Contains(w.Body.String(), "[DONE]") || !strings.Contains(w.Body.String(), "invalid_upstream_response") || !streamed && w.Code != 502 {
			t.Fatalf("bad bridged failure response %d %s", w.Code, w.Body)
		}
	}
}

func TestTextProtocolNativeOpenAIStreamsBeforeSettlement(t *testing.T) {
	response := httptest.NewRecorder()
	r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		if req.UserID != "owner" || req.KeyID != "key" || req.ModelID != "public-model" || req.Capability != "text" || req.TextProtocol != generation.TextOpenAI || req.IdempotencyKey == "" {
			t.Fatalf("incorrect submission: %+v", req)
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(req.Body, &fields)
		if fields["model"] != nil || fields["tools"] == nil || !strings.Contains(string(fields["messages"]), `"image_url"`) {
			t.Fatalf("native tool or image input was altered: %s", req.Body)
		}
		req.TextProtocolJob("job-1")
		for _, frame := range []string{
			`{"object":"chat.completion.chunk","id":"private-id","model":"private-model","system_fingerprint":"private-fingerprint","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_visible","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":null}]}`,
			`{"object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`, "[DONE]",
		} {
			if err := emit([]byte("data: " + frame + "\n\n")); err != nil {
				t.Fatal(err)
			}
		}
		if !response.Flushed || !strings.Contains(response.Body.String(), "call_visible") || strings.Contains(response.Body.String(), "[DONE]") {
			t.Fatalf("chunks must flush immediately, terminal must wait: %s", response.Body)
		}
		return generation.SubmitResult{JobID: "job-1", Status: "succeeded"}, nil
	})
	input := `{"model":"public-model","stream":true,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}}]}],"tools":[{"type":"function","function":{"name":"lookup"}}]}`
	r.ServeHTTP(response, protocolTestRequest("/v1/chat/completions", input))
	body := response.Body.String()
	if response.Code != 200 || response.Result().Header.Get("X-Generation-Job-Id") != "job-1" || !strings.HasSuffix(body, "data: [DONE]\n\n") ||
		strings.Contains(body, "private-") || strings.Contains(body, `"usage"`) || strings.Contains(body, "event: result") || !strings.Contains(body, `"model":"public-model"`) {
		t.Fatalf("unexpected streaming response: %d %s", response.Code, body)
	}
}

func TestTextProtocolNativeAnthropicBlocksAndError(t *testing.T) {
	for _, state := range []string{"settled", "ledger_pending", "unconfirmed"} {
		t.Run(state, func(t *testing.T) {
			failed := state == "unconfirmed"
			response := httptest.NewRecorder()
			r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
				if req.TextProtocol != generation.TextAnthropic || !strings.Contains(string(req.Body), `"type":"image"`) || !strings.Contains(string(req.Body), `"input_schema"`) {
					t.Fatalf("native input altered: %+v", req)
				}
				req.TextProtocolJob("job-2")
				for _, frame := range []struct{ event, payload string }{
					{"message_start", `{"type":"message_start","message":{"id":"private-id","model":"private-model","usage":{"input_tokens":3,"output_tokens":1}}}`},
					{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_visible","name":"lookup","input":{}}}`},
					{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`},
					{"content_block_stop", `{"type":"content_block_stop","index":0}`},
					{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":2}}`},
					{"message_stop", `{"type":"message_stop"}`},
				} {
					if err := emit(fmt.Appendf(nil, "event: %s\r\ndata: %s\r\n\r\n", frame.event, frame.payload)); err != nil {
						t.Fatal(err)
					}
				}
				if !response.Flushed || strings.Contains(response.Body.String(), "message_stop") {
					t.Fatalf("terminal must be held until settlement: %s", response.Body)
				}
				if failed {
					return generation.SubmitResult{JobID: "job-2", Status: "running"}, generation.ErrReconciliation
				}
				if state == "ledger_pending" {
					return generation.SubmitResult{JobID: "job-2", Status: "settlement_pending", TextProtocolComplete: true}, generation.ErrReconciliation
				}
				return generation.SubmitResult{JobID: "job-2", Status: "succeeded"}, nil
			})
			r.ServeHTTP(response, protocolTestRequest("/v1/messages", messagesRequest))
			body := response.Body.String()
			if response.Code != 200 || !strings.Contains(body, "toolu_visible") || !strings.Contains(body, "input_json_delta") ||
				strings.Contains(body, "private-") || strings.Contains(body, "[DONE]") || !strings.Contains(body, `"model":"public-model"`) ||
				strings.Contains(body, "event: error") != failed || strings.Contains(body, "event: message_stop") == failed {
				t.Fatalf("unexpected Messages SSE: %d %s", response.Code, body)
			}
		})
	}
}

func TestTextProtocolNativeJSONAndCrossAnthropicJSON(t *testing.T) {
	for _, cross := range []bool{false, true} {
		r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
			frames := []string{`{"id":"private-id","type":"message","role":"assistant","model":"private-model","content":[{"type":"tool_use","id":"toolu_test","name":"lookup","input":{}}],"usage":{"input_tokens":3,"output_tokens":2}}`}
			if cross {
				frames = []string{
					`data: {"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"中文"},"finish_reason":"length"}]}`,
					`data: {"object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":9,"completion_tokens":2,"total_tokens":11,"prompt_tokens_details":{"cached_tokens":4,"cache_write_tokens":2}}}`,
					"data: [DONE]",
				}
			}
			for _, frame := range frames {
				if err := emit([]byte(frame + "\n\n")); err != nil {
					t.Fatal(err)
				}
			}
			return generation.SubmitResult{JobID: "job", Status: "succeeded"}, nil
		})
		response := httptest.NewRecorder()
		r.ServeHTTP(response, protocolTestRequest("/v1/messages", `{"model":"public-model","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
		body := response.Body.String()
		if response.Code != 200 || strings.Contains(body, "private-") || !strings.Contains(body, `"model":"public-model"`) ||
			!strings.Contains(body, `"input_tokens":3`) || !strings.Contains(body, `"output_tokens":2`) ||
			(!cross && !strings.Contains(body, "toolu_test")) || (cross && (!strings.Contains(body, "中文") || !strings.Contains(body, `"stop_reason":"max_tokens"`))) {
			t.Fatalf("cross=%t: response %d %s", cross, response.Code, body)
		}
	}
}

func TestTextProtocolAuthenticationValidationAndReplay(t *testing.T) {
	called := 0
	r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, _ func([]byte) error) (generation.SubmitResult, error) {
		called++
		if req.IdempotencyKey != "stable" {
			t.Fatalf("idempotency key not propagated: %+v", req)
		}
		return generation.SubmitResult{JobID: "prior-job", Replayed: true}, nil
	})
	for _, tc := range []struct {
		path, body, badHeader, value string
		status                       int
	}{
		{"/v1/chat/completions", chatRequest, "Authorization", "Bearer upstream-token", http.StatusUnauthorized},
		{"/v1/messages", messagesRequest, "Anthropic-Version", "other", http.StatusBadRequest},
		{"/v1/messages", messagesRequest, "Anthropic-Beta", "foo", http.StatusBadRequest},
		{"/v1/chat/completions", `{"model":"a","model":"b","messages":[{}]}`, "", "", http.StatusBadRequest},
		{"/v1/chat/completions", `{"model":"a","Model":"b","messages":[{}]}`, "", "", http.StatusBadRequest},
		{"/v1/chat/completions", chatRequest, "", "", http.StatusRequestEntityTooLarge},
		{"/v1/chat/completions", chatRequest, "Idempotency-Key", "bad,combined", http.StatusBadRequest},
		{"/v1/chat/completions", chatRequest, "Idempotency-Key", "stable", http.StatusConflict},
	} {
		response := httptest.NewRecorder()
		req := protocolTestRequest(tc.path, tc.body)
		if tc.badHeader != "" {
			req.Header.Set(tc.badHeader, tc.value)
		}
		if tc.status == http.StatusRequestEntityTooLarge {
			req.ContentLength = requestlimit.GenerationBytes + 1
		}
		r.ServeHTTP(response, req)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), `"error"`) ||
			(tc.status == http.StatusConflict && response.Header().Get("X-Generation-Job-Id") != "prior-job") {
			t.Fatalf("%s: expected %d; got %d %s", tc.path, tc.status, response.Code, response.Body)
		}
	}
	if called != 1 {
		t.Fatalf("invalid requests reached generation: %d", called)
	}
}

func TestTextProtocolPassesJSONLargerThanOneMiB(t *testing.T) {
	called := false
	r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, _ func([]byte) error) (generation.SubmitResult, error) {
		called = len(req.Body) > 1<<20
		return generation.SubmitResult{JobID: "prior-job", Replayed: true}, nil
	})
	body := `{"model":"public-model","messages":[{"role":"user","content":"` + strings.Repeat("x", (1<<20)+8) + `"}]}`
	response := httptest.NewRecorder()
	r.ServeHTTP(response, protocolTestRequest("/v1/chat/completions", body))
	if !called || response.Code != http.StatusConflict {
		t.Fatalf("large request did not reach generation: %d %s", response.Code, response.Body)
	}
}

func TestChatAcceptsMoreThan256Messages(t *testing.T) {
	const message = `{"role":"user","content":"hello"}`
	called := false
	r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, _ func([]byte) error) (generation.SubmitResult, error) {
		called = strings.Count(string(req.Body), `"content":"hello"`) == 300
		return generation.SubmitResult{JobID: "prior-job", Replayed: true}, nil
	})
	response := httptest.NewRecorder()
	r.ServeHTTP(response, protocolTestRequest("/v1/chat/completions", `{"model":"public-model","messages":[`+strings.Repeat(message+`,`, 299)+message+`]}`))
	if !called || response.Code != http.StatusConflict {
		t.Fatalf("long history did not reach generation intact: %d %s", response.Code, response.Body)
	}
}
