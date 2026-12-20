package textstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

const (
	claudeBody = `{"model":"approved-model","stream":true,"messages":[{"role":"system","content":"instructions"},{"role":"user","content":[{"type":"text","text":"hello"}]},{"role":"assistant","content":"hi"}],"stream_options":{"include_usage":true},"max_completion_tokens":32,"stop":"EOF"}`
	msgStart   = `"message":{"id":"msg_123","role":"assistant","content":[],"usage":{"input_tokens":12,"output_tokens":1,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}}`
	blockStart = `"index":0,"content_block":{"type":"text","text":"prefix "}`
	blockDelta = `"index":0,"delta":{"type":"text_delta","text":"你好\n"}`
	blockStop  = `"index":0`
	msgDelta   = `"delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":9}`
)

func messagesEvent(kind, fields string) string {
	if fields != "" {
		fields = "," + fields
	}
	return fmt.Sprintf("event: %s\ndata: {\"type\":%q%s}\n\n", kind, kind, fields)
}

func messagesPrefix() string {
	return messagesEvent("message_start", msgStart) + messagesEvent("content_block_start", blockStart) +
		messagesEvent("ping", "") + messagesEvent("content_block_delta", blockDelta) + messagesEvent("content_block_stop", blockStop)
}

func TestStreamMessagesFixedWireTranslation(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != messagesPath || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "Bearer server-secret" || r.Header.Get("Anthropic-Version") != anthropicVersion ||
			r.Header.Get("X-Api-Key") != "" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "text/event-stream" {
			t.Error("invalid native request")
		}
		body, err := io.ReadAll(r.Body)
		const want = `{"model":"approved-model","stream":true,"max_tokens":32,"system":"instructions","messages":[{"role":"user","content":[{"type":"text","text":"hello"}]},{"role":"assistant","content":"hi"}],"stop_sequences":["EOF"]}`
		if err != nil || string(body) != want {
			t.Errorf("native body=%s err=%v", body, err)
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("X-Oneapi-Request-Id", "ledger_abc")
		fmt.Fprint(w, strings.ReplaceAll(": keepalive\n\n"+messagesPrefix()+
			messagesEvent("content_block_start", `"index":1,"content_block":{"type":"text","text":"second"}`)+
			messagesEvent("content_block_stop", `"index":1`)+
			messagesEvent("message_delta", `"delta":{},"usage":{"output_tokens":3}`)+
			messagesEvent("message_delta", msgDelta)+messagesEvent("message_stop", ""), "\n", "\r\n"))
	})
	var out []string
	result, err := c.StreamMessages(context.Background(), []byte(claudeBody), func(frame []byte) error {
		out = append(out, string(frame))
		return nil
	})
	if err != nil || !result.Complete || result.Frames != 7 || len(out) != 7 || result.RequestID != "ledger_abc" {
		t.Fatalf("result=%+v, out=%q, err=%v", result, out, err)
	}
	const usage = `{"prompt_tokens":19,"completion_tokens":9,"total_tokens":28,"prompt_tokens_details":{"cache_write_tokens":4,"cached_tokens":3}}`
	if result.Usage == nil || result.Usage.PromptTokens != 19 || result.Usage.CompletionTokens != 9 || result.Usage.TotalTokens != 28 || string(result.Usage.Raw) != usage {
		t.Fatalf("usage=%+v", result.Usage)
	}
	for i, expected := range []string{`"role":"assistant"`, `"content":"prefix "`, `"content":"你好\n"`, `"content":"second"`, `"finish_reason":"length"`, `"choices":[],"usage":` + usage} {
		data := strings.TrimSuffix(strings.TrimPrefix(out[i], "data: "), "\n\n")
		if !json.Valid([]byte(data)) || !strings.Contains(data, expected) || !strings.Contains(data, `"object":"chat.completion.chunk"`) {
			t.Errorf("frame %d=%q, want %q", i, out[i], expected)
		}
	}
	if out[6] != "data: [DONE]\n\n" {
		t.Fatalf("terminal frame=%q", out[6])
	}
}

func TestChatMessagesBridgeSkipsReasoningButRequiresCompleteResponse(t *testing.T) {
	prefix := messagesEvent("message_start", msgStart) +
		messagesEvent("content_block_start", `"index":0,"content_block":{"type":"thinking","thinking":"private"}`) +
		messagesEvent("content_block_delta", `"index":0,"delta":{"type":"thinking_delta","thinking":"private"}`) +
		messagesEvent("content_block_delta", `"index":0,"delta":{"type":"signature_delta","signature":"not-for-chat"}`) +
		messagesEvent("content_block_stop", `"index":0`) +
		messagesEvent("content_block_start", `"index":1,"content_block":{"type":"redacted_thinking","data":"private"}`) +
		messagesEvent("content_block_stop", `"index":1`) +
		messagesEvent("content_block_start", `"index":2,"content_block":{"type":"text","text":"public answer"}`) +
		messagesEvent("content_block_stop", `"index":2`) + messagesEvent("message_delta", msgDelta)
	for _, complete := range []bool{false, true} {
		c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, prefix)
			if complete {
				fmt.Fprint(w, messagesEvent("message_stop", ""))
			}
		})
		var out strings.Builder
		result, err := c.StreamMessages(t.Context(), []byte(claudeBody), func(frame []byte) error { out.Write(frame); return nil })
		if complete != result.Complete || complete != strings.Contains(out.String(), "[DONE]") || strings.Contains(out.String(), "private") || strings.Contains(out.String(), "not-for-chat") || !strings.Contains(out.String(), "public answer") || complete && (err != nil || result.Usage == nil || result.Usage.CompletionTokens != 9) || !complete && !errors.Is(err, ErrResponse) {
			t.Fatalf("complete=%t result=%+v err=%v output=%s", complete, result, err, out.String())
		}
	}
}

func TestValidateMessagesRejectsUnsupportedWithoutDispatch(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("invalid request reached upstream") })
	for _, tt := range []struct{ old, new string }{
		{`"max_completion_tokens":32,`, ""},
		{`"max_completion_tokens":32`, `"max_tokens":32,"max_completion_tokens":32`},
		{`"max_completion_tokens":32`, `"max_tokens":0`},
		{`"stop":"EOF"`, `"stop":[null]`},
		{`"stop":"EOF"`, `"tools":[]`},
		{`"stop":"EOF"`, `"stream":true`},
		{`"stop":"EOF"`, `"anthropic-version":"other"`},
		{`"include_usage":true`, `"include_usage":null`},
		{`"include_usage":true`, `"include_usage":true,"junk":true`},
		{`"type":"text","text":"hello"`, `"type":"image_url","image_url":{"url":"https://example.org"}`},
		{`"type":"text","text":"hello"`, `"type":"text","text":"hello","cache_control":{"type":"ephemeral"}`},
		{`"role":"assistant","content":"hi"`, `"role":"assistant","content":"hi","tool_calls":[]`},
		{`"role":"assistant","content":"hi"`, `"role":"system","content":"hi"`},
		{`"role":"system","content":"instructions"`, `"role":"developer","content":"instructions"`},
	} {
		body := []byte(strings.Replace(claudeBody, tt.old, tt.new, 1))
		if err := ValidateMessages(body); !errors.Is(err, ErrRequest) {
			t.Errorf("preflight accepted %s: %v", tt.new, err)
		}
		if _, err := c.StreamMessages(context.Background(), body, func([]byte) error { return nil }); !errors.Is(err, ErrRequest) {
			t.Errorf("stream accepted %s: %v", tt.new, err)
		}
	}
}

func TestAssembleMessagesPreservesLeadingSystemTextOrder(t *testing.T) {
	const body = `{"model":"claude-test","max_tokens":20,"stream":true,"messages":[{"role":"system","content":"first"},{"role":"system","content":[{"type":"text","text":"second"},{"type":"text","text":"third"}]},{"role":"user","content":"hello"}]}`
	payload, model, err := assembleMessages([]byte(body))
	const want = `{"model":"claude-test","stream":true,"max_tokens":20,"system":[{"type":"text","text":"first"},{"type":"text","text":"second"},{"type":"text","text":"third"}],"messages":[{"role":"user","content":"hello"}]}`
	if err != nil || model != "claude-test" || string(payload) != want {
		t.Fatalf("model=%q payload=%s err=%v", model, payload, err)
	}
}

func TestStreamMessagesRequiresStrictTerminal(t *testing.T) {
	complete := messagesPrefix() + messagesEvent("message_delta", msgDelta) + messagesEvent("message_stop", "")
	for _, tt := range []struct{ name, body string }{
		{"wrong block index", strings.Replace(complete, blockDelta, strings.Replace(blockDelta, `"index":0`, `"index":2`, 1), 1)},
		{"unsupported output type", strings.Replace(complete, "text_delta", "input_json_delta", 1)},
		{"unclosed block", strings.Replace(complete, messagesEvent("content_block_stop", blockStop), "", 1)},
		{"mismatched event", strings.Replace(complete, "event: message_stop", "event: ping", 1)},
		{"missing stop reason", messagesPrefix() + messagesEvent("message_stop", "")},
		{"missing stop event", messagesPrefix() + messagesEvent("message_delta", msgDelta)},
		{"truncated stop event", strings.TrimSuffix(complete, "\n")},
		{"post-terminal data", complete + `data: {}` + "\n\n"},
		{"post-terminal partial", complete + "extra"},
		{"provider failure", messagesPrefix() + messagesEvent("error", `"error":{"message":"the server secret"}`)},
		{"usage regresses", messagesPrefix() + messagesEvent("message_delta", strings.Replace(msgDelta, `":9`, `":0`, 1)) + messagesEvent("message_stop", "")},
		{"usage overflow", strings.Replace(complete, `"input_tokens":12`, `"input_tokens":9223372036854775807`, 1)},
		{"oversized frame", ":" + strings.Repeat("x", maxFrameBytes) + "\n\n" + complete},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Oneapi-Request-Id", "req_failed")
				fmt.Fprint(w, tt.body)
			})
			var out strings.Builder
			result, err := c.StreamMessages(context.Background(), []byte(claudeBody), func(frame []byte) error { _, err := out.Write(frame); return err })
			if err != ErrResponse || result.Complete || result.Usage != nil || result.RequestID != "req_failed" || strings.Contains(out.String(), "[DONE]") {
				t.Fatalf("result=%+v, out=%q, err=%v", result, out.String(), err)
			}
		})
	}
}

func TestChatMessagesBridgeAcceptsTerminalKeepalivesAndRefusals(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, messagesPrefix()+messagesEvent("message_delta", `"delta":{"stop_reason":"refusal"},"usage":{"output_tokens":9}`)+messagesEvent("message_stop", "")+": proxy keepalive\r\n\r\n\n")
	})
	var out strings.Builder
	result, err := c.StreamMessages(t.Context(), []byte(claudeBody), func(frame []byte) error { out.Write(frame); return nil })
	if err != nil || !result.Complete || !strings.Contains(out.String(), `"finish_reason":"content_filter"`) || !strings.HasSuffix(out.String(), "data: [DONE]\n\n") {
		t.Fatalf("result=%+v err=%v output=%s", result, err, out.String())
	}
}

func TestStreamMessagesNoFabricatedUsage(t *testing.T) {
	for _, delta := range []string{
		messagesEvent("message_delta", `"delta":{"stop_reason":"end_turn"}`),
		messagesEvent("message_delta", `"delta":{},"usage":{"output_tokens":4}`) + messagesEvent("message_delta", `"delta":{"stop_reason":"end_turn"}`),
	} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, messagesPrefix()+delta+messagesEvent("message_stop", ""))
		})
		var out strings.Builder
		result, err := c.StreamMessages(context.Background(), []byte(claudeBody), func(frame []byte) error { _, err := out.Write(frame); return err })
		if err != nil || !result.Complete || result.Usage != nil || strings.Contains(out.String(), `"usage"`) || !strings.Contains(out.String(), "[DONE]") {
			t.Fatalf("result=%+v, out=%q, err=%v", result, out.String(), err)
		}
	}
}

func TestStreamMessagesNoRedirectOrReplay(t *testing.T) {
	var calls int
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Location", "/wrong")
		w.Header().Set("X-Oneapi-Request-Id", "req_redirect")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	result, err := c.StreamMessages(context.Background(), []byte(claudeBody), func([]byte) error { return nil })
	if err != ErrStatus || result.RequestID != "req_redirect" || calls != 1 || result.Complete {
		t.Fatalf("result=%+v, calls=%d, err=%v", result, calls, err)
	}
}

func TestStreamMessagesDeliveryAndBrokenEOF(t *testing.T) {
	complete := messagesPrefix() + messagesEvent("message_delta", msgDelta) + messagesEvent("message_stop", "")
	for _, broken := range []bool{false, true} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Oneapi-Request-Id", "req_broken")
			if broken {
				w.Header().Set("Content-Length", "9999")
			}
			fmt.Fprint(w, complete)
		})
		var gotDone bool
		result, err := c.StreamMessages(context.Background(), []byte(claudeBody), func(frame []byte) error {
			if string(frame) == "data: [DONE]\n\n" {
				gotDone = true
				return errors.New("secret cannot be logged")
			}
			return nil
		})
		want := ErrDelivery
		if broken {
			want = ErrResponse
		}
		if err != want || gotDone == broken || result.Complete || result.Usage != nil || result.RequestID != "req_broken" {
			t.Fatalf("broken=%v, result=%+v, done=%v, err=%v", broken, result, gotDone, err)
		}
	}
}
