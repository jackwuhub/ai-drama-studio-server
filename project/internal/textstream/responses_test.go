package textstream

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

const responseArgsDelta = "event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"delta\":\"{}\"}\n\n"
const responseDone = "event: response.done\ndata: {\"type\":\"response.done\",\"response\":{\"status\":\"incomplete\",\"usage\":{\"input_tokens\":12,\"input_tokens_details\":{\"cached_tokens\":4},\"output_tokens\":3,\"total_tokens\":15}}}\n\n"

func TestResponsesNativeTransport(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != responsesPath || req.Header.Get("Authorization") != "Bearer upstream-test" || req.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("unexpected upstream request: %s %v", req.URL.Path, req.Header)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Oneapi-Request-Id", "response-ledger-test")
		_, _ = io.WriteString(w, responseArgsDelta+responseDone)
	}))
	defer provider.Close()
	client, err := newClient(provider.URL, "upstream-test")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	result, err := client.Responses(t.Context(), []byte(`{"model":"mapped","stream":true,"store":false,"input":"hi"}`), true, func(frame []byte) error {
		_, err := out.Write(frame)
		return err
	})
	if err != nil || !result.Complete || result.RequestID != "response-ledger-test" || result.Usage == nil || result.Usage.TotalTokens != 15 ||
		!strings.Contains(string(result.Usage.Raw), `"cached_tokens":4`) || out.String() != responseArgsDelta+responseDone {
		t.Fatalf("unexpected Responses result: %+v %v %s", result, err, out.String())
	}
	for _, bad := range []string{responseArgsDelta, responseDone + responseDone, strings.Replace(responseDone, `"status":"incomplete"`, `"status":"failed"`, 1)} {
		if _, _, err := nativeResponseEvents(strings.NewReader(bad), func([]byte) error { return nil }); !errors.Is(err, ErrResponse) {
			t.Fatalf("accepted invalid Responses stream: %s", bad)
		}
	}
	badUsage := strings.Replace(responseDone, `"total_tokens":15`, `"total_tokens":14`, 1)
	if u, frames, err := nativeResponseEvents(strings.NewReader(badUsage), func([]byte) error { return nil }); u != nil || frames != 1 || err != nil {
		t.Fatalf("conflicting usage changed delivery: %+v %d %v", u, frames, err)
	}
	if _, err := client.Responses(t.Context(), []byte(`{"model":"mapped","stream":true,"store":true,"input":"hi"}`), true, func([]byte) error { return nil }); !errors.Is(err, ErrRequest) {
		t.Fatalf("accepted stateful request: %v", err)
	}
}

func TestResponsesProviderMetadataDoesNotHideCompletion(t *testing.T) {
	const delta = "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\n"
	const completed = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":12,\"output_tokens\":1,\"total_tokens\":13}}}\n\n"
	var metadata strings.Builder
	for _, kind := range []string{"codex.rate_limits", "codex.response.metadata", "response.metadata", "responsesapi.websocket_timing"} {
		metadata.WriteString("event: " + kind + "\ndata: {\"type\":" + strconv.Quote(kind) + ",\"private\":true}\n\n")
	}
	var out strings.Builder
	u, frames, err := nativeResponseEvents(strings.NewReader(metadata.String()+delta+metadata.String()+completed), func(frame []byte) error {
		_, err := out.Write(frame)
		return err
	})
	if err != nil || u == nil || u.TotalTokens != 13 || frames != 2 || out.String() != delta+completed {
		t.Fatalf("metadata affected completion/forwarding: usage=%+v frames=%d error=%v output=%q", u, frames, err, out.String())
	}
	for _, stream := range []string{metadata.String() + delta, delta + strings.Replace(metadata.String(), `"type":"codex.rate_limits"`, `"type":"error"`, 1) + completed, delta + "data: {\"type\":\"unrecognized.metadata\"}\n\n" + completed} {
		if _, _, err := nativeResponseEvents(strings.NewReader(stream), func([]byte) error { return nil }); !errors.Is(err, ErrResponse) {
			t.Fatalf("accepted an incomplete or invalid stream: %v", err)
		}
	}
}

func TestNativeProtocolConversionFailurePreservesRequestIDWithoutReplay(t *testing.T) {
	for _, mode := range []string{"responses", "gemini"} {
		for _, stream := range []bool{false, true} {
			t.Run(mode+"/stream="+strconv.FormatBool(stream), func(t *testing.T) {
				calls := 0
				provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.Header().Set("X-Oneapi-Request-Id", "ledger-id")
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = io.WriteString(w, `{"error":{"type":"new_api_error","code":"convert_request_failed","message":"not implemented (request id: private-upstream-detail)"}}`)
				}))
				defer provider.Close()
				c, err := newClient(provider.URL, "token")
				if err != nil {
					t.Fatal(err)
				}
				call, fields := c.Responses, `"store":false,"input":"hi"`
				if mode == "gemini" {
					call, fields = c.Gemini, `"contents":[{"parts":[{"text":"hi"}]}]`
				}
				result, err := call(t.Context(), []byte(`{"model":"claude-haiku-5-5","stream":`+strconv.FormatBool(stream)+`,`+fields+`}`), stream, func([]byte) error {
					t.Error("upstream error was forwarded as model output")
					return nil
				})
				if !errors.Is(err, ErrProtocolConversion) || strings.Contains(err.Error(), "private-upstream-detail") || result.Complete || result.RequestID != "ledger-id" || calls != 1 {
					t.Fatalf("unexpected result %+v, err=%v, calls=%d", result, err, calls)
				}
			})
		}
	}
}
