package xiaoxiao

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstream"
)

func TestNativeChatMappedStream(t *testing.T) {
	mapping := channelmap.Config{Version: 1, Submit: map[string]string{
		"choices": "/result/choices", "usage": "/usage", "request_id": "/request_id",
	}}
	chunk := strings.Replace(productionChunk, `"choices":`, `"result":{"choices":`, 1)
	chunk = strings.Replace(chunk, `}]}`, `}]}}`, 1)
	wire := chunk + productionFinish + productionUsage + probeChatDone
	c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
		resp := fixtureResponse(200, wire)
		resp.Header.Set("Content-Type", "text/event-stream")
		return resp, nil
	})
	var forwarded bytes.Buffer
	result, err := c.Native(channelmap.With(t.Context(), mapping), []byte(productionStreamBody), false, true, func(frame []byte) error {
		_, err := forwarded.Write(frame)
		return err
	})
	if err != nil || !result.Complete || result.Usage == nil || result.Usage.TotalTokens != 7 ||
		!strings.Contains(forwarded.String(), `"choices":[{"delta":{"content":"hi"}`) {
		t.Fatalf("mapped stream failed: %+v %v", result, err)
	}
}

const productionStreamBody = `{"model":"gpt-6.2-sol","messages":[{"role":"user","content":"hi"}],"stream":true,"stream_options":{"include_usage":true}}`
const productionChunk = "data: {\"object\":\"chat.completion.chunk\",\"model\":\"gpt-6.2-sol\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":null}]}\n\n"
const productionFinish = "data: {\"object\":\"chat.completion.chunk\",\"model\":\"gpt-6.2-sol\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"
const productionUsage = "data: {\"object\":\"chat.completion.chunk\",\"model\":\"gpt-6.2-sol\",\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}\n\n"

func TestNativeChatRepeatedUsage(t *testing.T) {
	const usage = `"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7},`
	finish := strings.Replace(productionFinish, `"choices":`, usage+`"choices":`, 1)
	for _, tc := range []struct {
		name  string
		final string
		want  bool
	}{
		{"identical", productionUsage, true},
		{"conflicting", strings.Replace(productionUsage, `"prompt_tokens":5`, `"prompt_tokens":6`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := productionChunk + finish + tc.final + probeChatDone
			c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
				r := fixtureResponse(200, wire)
				r.Header.Set("Content-Type", "text/event-stream")
				return r, nil
			})
			var forwarded bytes.Buffer
			result, err := c.Native(t.Context(), []byte(productionStreamBody), false, true, func(frame []byte) error {
				_, err := forwarded.Write(frame)
				return err
			})
			if err != nil || !result.Complete || (result.Usage != nil) != tc.want {
				t.Fatalf("unexpected result %+v: %v", result, err)
			}
			if tc.want && result.Usage.TotalTokens != 7 {
				t.Fatalf("unexpected token count: %+v", result.Usage)
			}
			if !strings.Contains(forwarded.String(), finish) || !strings.Contains(forwarded.String(), tc.final) {
				t.Fatal("upstream frames were not preserved")
			}
		})
	}
}

func TestNativeChatStreamsBeforeUpstreamFinishes(t *testing.T) {
	requestBody := strings.TrimSuffix(productionStreamBody, "}") + `,"store":false,"tools":[{"type":"function","function":{"name":"fixture"}}],"future_option":{"enabled":true}}`
	first := make(chan struct{})
	verifiedID := ""
	ctx := upstream.WithLedgerRequestObserver(WithStatementIdentity(t.Context()), func(id string) { verifiedID = id })
	calls := 0
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		input, err := io.ReadAll(req.Body)
		if req.Method != http.MethodPost || req.URL.String() != BaseURL+probeChatPath || req.GetBody != nil || req.Header.Get("Accept") != "text/event-stream" || err != nil || string(input) != requestBody {
			t.Error("unexpected production stream request")
		}
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			_, _ = io.WriteString(writer, productionChunk)
			select {
			case <-first:
				_, _ = io.WriteString(writer, productionFinish+productionUsage+probeChatDone)
			case <-time.After(2 * time.Second):
			}
		}()
		r := fixtureResponse(200, "")
		r.Body = reader
		r.Header.Set("Content-Type", "text/event-stream")
		r.Header.Set("X-Request-Id", "edge-trace")
		r.Header.Set(upstream.LedgerRequestIDHeader, "billing-id")
		return r, nil
	})
	var output bytes.Buffer
	result, err := c.Native(ctx, []byte(requestBody), false, true, func(frame []byte) error {
		if output.Len() == 0 {
			if verifiedID != "billing-id" || string(frame) != productionChunk {
				t.Error("first frame or billing identity not available incrementally")
			}
			close(first)
		}
		_, _ = output.Write(frame)
		return nil
	})
	if err != nil || calls != 1 || !result.Complete || result.Usage == nil || result.Usage.TotalTokens != 7 || result.RequestID != "billing-id" || !strings.HasSuffix(output.String(), probeChatDone) {
		t.Fatalf("unexpected streaming result %+v: %v, %d calls", result, err, calls)
	}
}

func TestNativeChatTruncatedStreamPreservesOrderWithoutReplay(t *testing.T) {
	calls := 0
	c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
		calls++
		r := fixtureResponse(200, productionChunk)
		r.Header.Set("Content-Type", "text/event-stream")
		r.Header.Set(upstream.LedgerRequestIDHeader, "billing-id")
		return r, nil
	})
	r, err := c.Native(WithStatementIdentity(t.Context()), []byte(productionStreamBody), false, true, func([]byte) error { return nil })
	if !errors.Is(err, textstream.ErrResponse) || calls != 1 || r.Complete || r.Usage != nil || r.RequestID != "billing-id" {
		t.Fatalf("unexpected truncated stream result %+v: %v, %d calls", r, err, calls)
	}
}

func TestNativeChatForwardsToolCallResponses(t *testing.T) {
	const tools = `"tool_calls":[{"id":"call_test","type":"function","function":{"name":"fixture","arguments":"{}"}}]`
	const function = `"function_call":{"name":"fixture","arguments":"{}"}`
	for _, tc := range []struct {
		name, calls, finish string
		valid               bool
	}{
		{"tool call", tools, "tool_calls", true},
		{"legacy call", function, "function_call", true},
		{"missing call", `"tool_calls":[]`, "tool_calls", false},
		{"mismatched reason", tools, "function_call", false},
		{"malformed arguments", `"function_call":{"name":"fixture","arguments":{}}`, "function_call", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := `{"object":"chat.completion","model":"gpt-6.2-sol","choices":[{"index":0,"message":{"role":"assistant","content":null,` + tc.calls + `},"finish_reason":"` + tc.finish + `"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`
			c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) { return fixtureResponse(200, payload), nil })
			var got string
			input := strings.Replace(chatInput, "glm-5.3-flash", "gpt-6.2-sol", 1)
			result, err := c.Native(t.Context(), []byte(input), false, false, func(p []byte) error { got = string(p); return nil })
			if tc.valid {
				if err != nil || got != payload || !result.Complete || result.Usage == nil || result.Usage.TotalTokens != 7 {
					t.Fatalf("response was not forwarded with its usage: %+v %v", result, err)
				}
			} else if !errors.Is(err, textstream.ErrResponse) || got != "" || result.Complete || result.Usage != nil {
				t.Fatalf("malformed response accepted: %+v %v", result, err)
			}
		})
	}
}

func TestNativeChatForwardsStreamedToolCallDeltas(t *testing.T) {
	const head = `data: {"object":"chat.completion.chunk","model":"gpt-6.2-sol","choices":[{"index":0,"delta":{`
	frame := func(delta, finish string) string {
		return head + delta + `},"finish_reason":` + finish + `}]}` + "\n\n"
	}
	const toolStart = `"tool_calls":[{"index":0,"id":"call_test","type":"function","function":{"name":"fixture","arguments":"{"}}]`
	const toolEnd = `"tool_calls":[{"index":0,"function":{"arguments":"}"}}]`
	const functionStart = `"function_call":{"name":"fixture","arguments":"{"}`
	const functionEnd = `"function_call":{"arguments":"}"}`
	for _, tc := range []struct {
		name, stream string
		valid        bool
	}{
		{"tool call", frame(toolStart, "null") + frame(toolEnd, "null") + frame("", `"tool_calls"`), true},
		{"legacy call", frame(functionStart, "null") + frame(functionEnd, "null") + frame("", `"function_call"`), true},
		{"missing delta", frame("", `"tool_calls"`), false},
		{"missing index", frame(`"tool_calls":[{"function":{"arguments":"{}"}}]`, `"tool_calls"`), false},
		{"audio still rejected", frame(`"audio":{"id":"audio_fixture"}`, `"stop"`), false},
		{"delta after finish", frame(toolStart, `"tool_calls"`) + frame(toolEnd, "null"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := tc.stream + productionUsage + probeChatDone
			c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
				r := fixtureResponse(200, stream)
				r.Header.Set("Content-Type", "text/event-stream")
				return r, nil
			})
			var got bytes.Buffer
			result, err := c.Native(t.Context(), []byte(productionStreamBody), false, true, func(p []byte) error { _, err := got.Write(p); return err })
			if tc.valid {
				if err != nil || got.String() != stream || !result.Complete || result.Usage == nil || result.Usage.TotalTokens != 7 {
					t.Fatalf("stream was not forwarded with its usage: %+v %v", result, err)
				}
			} else if !errors.Is(err, textstream.ErrResponse) || result.Complete || result.Usage != nil || strings.Contains(got.String(), probeChatDone) {
				t.Fatalf("malformed stream accepted: %+v %v", result, err)
			}
		})
	}
}
