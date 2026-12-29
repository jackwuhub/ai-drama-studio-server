package textstream

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const nativeClaudeEvents = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_valid\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":4,\"output_tokens\":0,\"cache_read_input_tokens\":2,\"cache_creation_input_tokens\":6}}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_test\",\"name\":\"lookup\",\"input\":{}}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{}\"}}\n\n" +
	"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":3}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

func TestNativeTextProtocolsPreserveBodyAndExtractUsage(t *testing.T) {
	for _, tc := range []struct {
		name, path, response string
		anthropic, stream    bool
		prompt, output       int64
	}{
		{"claude sse", "/v1/messages", nativeClaudeEvents, true, true, 12, 3},
		{"claude json", "/v1/messages", `{"type":"message","role":"assistant","content":[{"type":"tool_use","id":"toolu_test"}],"usage":{"input_tokens":4,"output_tokens":3,"cache_read_input_tokens":2,"cache_creation_input_tokens":6}}`, true, false, 12, 3},
		{"chat json", "/v1/chat/completions", "{\n  \"object\":\"chat.completion\",\n\"choices\":[{\"message\":{\"tool_calls\":[{\"id\":\"toolu_test\"}]}}],\n\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"total_tokens\":15}}", false, false, 12, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls++
				if req.URL.Path != tc.path || req.Header.Get("Authorization") != "Bearer test-server-key" || req.Header.Get("X-Api-Key") != "" {
					t.Errorf("incorrect fixed path/auth: %s %v", req.URL.Path, req.Header)
				}
				if tc.anthropic && req.Header.Get("Anthropic-Version") != "2023-06-01" {
					t.Errorf("incorrect native version: %v", req.Header)
				}
				body, _ := io.ReadAll(req.Body)
				var fields map[string]json.RawMessage
				_ = json.Unmarshal(body, &fields)
				if string(fields["tools"]) != `[{}]` || string(fields["stream"]) != fmt.Sprint(tc.stream) {
					t.Errorf("native body changed: %s", body)
				}
				w.Header().Set("Content-Type", req.Header.Get("Accept"))
				w.Header().Set("X-Oneapi-Request-Id", "ledger-42")
				_, _ = io.WriteString(w, tc.response)
			}))
			defer provider.Close()
			c, err := newClient(provider.URL, "test-server-key")
			if err != nil {
				t.Fatal(err)
			}
			var emitted strings.Builder
			body := fmt.Appendf(nil, `{"model":"mapped","stream":%t,"max_tokens":32,"messages":[{}],"tools":[{}]}`, tc.stream)
			result, err := c.Native(t.Context(), body, tc.anthropic, tc.stream, func(frame []byte) error {
				_, e := emitted.Write(frame)
				return e
			})
			if err != nil || calls != 1 || !result.Complete || result.RequestID != "ledger-42" || result.Usage == nil || result.Usage.PromptTokens != tc.prompt || result.Usage.CompletionTokens != tc.output {
				t.Fatalf("unexpected result: %+v err=%v", result, err)
			}
			if emitted.String() != tc.response || !strings.Contains(emitted.String(), "toolu_test") {
				t.Fatalf("native frames projected: %s", emitted.String())
			}
		})
	}
}

func TestNativeClaudeRequiresCompleteEvidence(t *testing.T) {
	for _, data := range []string{
		strings.TrimSuffix(nativeClaudeEvents, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"),
		strings.Replace(nativeClaudeEvents, `"index":0,"delta"`, `"index":2,"delta"`, 1),
		nativeClaudeEvents + "event: ping\ndata: {\"type\":\"ping\"}\n\n",
	} {
		if _, _, err := nativeMessagesEvents(strings.NewReader(data), func([]byte) error { return nil }); !errors.Is(err, ErrResponse) {
			t.Fatalf("accepted invalid SSE: %v", err)
		}
	}
}

func TestNativeClaudeDeliverySurvivesMalformedUsage(t *testing.T) {
	data := strings.Replace(nativeClaudeEvents, `"output_tokens":3`, `"output_tokens":"unknown"`, 1)
	var out strings.Builder
	u, _, err := nativeMessagesEvents(strings.NewReader(data), func(frame []byte) error { _, err := out.Write(frame); return err })
	if err != nil || u == nil || !u.CompletionMissing || out.String() != data {
		t.Fatalf("usage=%+v output=%q error=%v", u, out.String(), err)
	}
}
