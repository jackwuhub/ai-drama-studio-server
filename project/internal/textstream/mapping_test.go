package textstream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/upstream"
)

func TestSavedTextWireMapping(t *testing.T) {
	for _, tc := range []struct {
		name, path, body, rename, response, evidence string
		stream                                       bool
		fields                                       map[string]string
		invoke                                       func(*Client, context.Context, []byte, bool, func([]byte) error) (Result, error)
	}{
		{"chat-json", chatPath, `{"model":"chosen","stream":false,"messages":[{}]}`, "messages", `{"object":"chat.completion","answer":[{"message":{"content":"ok"}}],"private":"not-output"}`, `"choices"`, false, map[string]string{"choices": "/answer"},
			func(c *Client, ctx context.Context, body []byte, stream bool, emit func([]byte) error) (Result, error) {
				return c.Native(ctx, body, false, stream, emit)
			}},
		{"chat-sse", chatPath, `{"model":"chosen","stream":true,"messages":[{}]}`, "messages", "data: {\"counts\":{\"prompt_tokens\":2,\"completion_tokens\":1,\"total_tokens\":3}}\r\n\r\ndata: [DONE]\r\n\r\n", `"usage"`, true, map[string]string{"usage": "/counts"},
			func(c *Client, ctx context.Context, body []byte, stream bool, emit func([]byte) error) (Result, error) {
				return c.Native(ctx, body, false, stream, emit)
			}},
		{"anthropic", messagesPath, `{"model":"chosen","stream":true,"messages":[{}]}`, "messages", strings.Replace(nativeClaudeEvents, `"usage":{"output_tokens":3}`, `"counts":{"output_tokens":3}`, 1), `"id":"toolu_test"`, true, map[string]string{"usage": "/counts"},
			func(c *Client, ctx context.Context, body []byte, stream bool, emit func([]byte) error) (Result, error) {
				return c.Native(ctx, body, true, stream, emit)
			}},
		{"responses", responsesPath, `{"model":"chosen","stream":true,"store":false,"input":"hi"}`, "input", responseArgsDelta + responseDone, "response.function_call_arguments.delta", true, map[string]string{"usage": "/counts"}, (*Client).Responses},
		{"gemini", "/v1beta/models/chosen:streamGenerateContent?alt=sse", `{"model":"chosen","stream":true,"contents":[{}]}`, "contents", "data: " + geminiToolPart + "\n\ndata: " + geminiFinish + "\n\ndata: " + geminiUsage + "\n\n", `"functionCall"`, true, map[string]string{"usage": "/counts"}, (*Client).Gemini},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&body) != nil || body[tc.rename] != nil || body["wire_input"] == nil || r.URL.RequestURI() != tc.path || r.Method != http.MethodPost || r.Header.Get("Authorization") == "" {
					t.Error("incorrect mapped wire request")
				}
				if tc.name == "anthropic" && r.Header.Get("Anthropic-Version") != anthropicVersion || tc.name == "responses" && string(body["store"]) != "false" || tc.name == "gemini" && (body["model"] != nil || body["stream"] != nil) {
					t.Error("native protocol framing changed")
				}
				w.Header().Set("Content-Type", r.Header.Get("Accept"))
				w.Header().Set(upstream.LedgerRequestIDHeader, "wire-ledger")
				_, _ = io.WriteString(w, tc.response)
			})
			var observed string
			ctx := channelmap.With(upstream.WithLedgerRequestObserver(t.Context(), func(id string) { observed = id }), channelmap.Config{Version: 1, Request: map[string]string{tc.rename: "wire_input"}, Submit: tc.fields})
			var output strings.Builder
			result, err := tc.invoke(c, ctx, []byte(tc.body), tc.stream, func(frame []byte) error { _, err := output.Write(frame); return err })
			if err != nil || !result.Complete || result.RequestID != "wire-ledger" || observed != result.RequestID || calls.Load() != 1 || !strings.Contains(output.String(), tc.evidence) || strings.Contains(output.String(), "not-output") {
				t.Fatalf("unexpected mapped result: %+v %v %q", result, err, output.String())
			}
			if tc.stream && result.Usage == nil {
				t.Fatal("terminal usage acceptance changed")
			}
		})
	}
}

func TestSavedTextWireRejectsIncompatibleRouteOrCollisionBeforeSending(t *testing.T) {
	c := testClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unsafe request reached upstream") })
	for _, config := range []channelmap.Config{
		{Version: 1, SubmitPath: "/api/distributor/models"},
		{Version: 1, SubmitPath: messagesPath},
		{Version: 1, Request: map[string]string{"messages": "model"}},
	} {
		ctx := channelmap.With(t.Context(), config)
		if _, err := c.Stream(ctx, []byte(validBody), func([]byte) error { return nil }); !errors.Is(err, ErrRequest) {
			t.Fatalf("expected safe request error: %v", err)
		}
	}
}

func TestSavedTextWireIgnoresRedirectAndPrivateErrorEnvelope(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusBadRequest} {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set(upstream.LedgerRequestIDHeader, "upstream-header")
			w.Header().Set("Location", "%") // invalid even as a relative URL
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"message":"sensitive"},"request_id":"fake-body-id"}`)
		})
		result, err := c.Stream(channelmap.With(t.Context(), channelmap.Config{Version: 1}), []byte(validBody), func([]byte) error { t.Error("emitted upstream error"); return nil })
		if !errors.Is(err, ErrStatus) || result.HTTPStatus != status || result.RequestID != "upstream-header" || len(result.ErrorBody) != 0 || calls.Load() != 1 {
			t.Fatalf("unsafe failure metadata: %+v %v", result, err)
		}
	}
}
