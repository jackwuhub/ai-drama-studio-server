package textstream

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
	for _, bad := range []string{responseArgsDelta, responseDone + responseDone, strings.Replace(responseDone, `"status":"incomplete"`, `"status":"failed"`, 1), strings.Replace(responseDone, `"total_tokens":15`, `"total_tokens":14`, 1)} {
		if _, _, err := nativeResponseEvents(strings.NewReader(bad), func([]byte) error { return nil }); !errors.Is(err, ErrResponse) {
			t.Fatalf("accepted invalid Responses stream: %s", bad)
		}
	}
	if _, err := client.Responses(t.Context(), []byte(`{"model":"mapped","stream":true,"store":true,"input":"hi"}`), true, func([]byte) error { return nil }); !errors.Is(err, ErrRequest) {
		t.Fatalf("accepted stateful request: %v", err)
	}
}
