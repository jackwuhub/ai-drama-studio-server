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

const geminiToolPart = `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"call-visible","name":"lookup","args":{}},"thoughtSignature":"opaque"}]}}]}`
const geminiFinish = `{"candidates":[{"index":0,"finishReason":"STOP"}]}`
const geminiUsage = `{"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":1,"thoughtsTokenCount":3,"totalTokenCount":16,"cachedContentTokenCount":3}}`

func TestGeminiTransportFixedPathsNativeToolOutputAndBilling(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			response := `{"candidates":[{"index":0,"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"id":"call-visible","name":"lookup","args":{}},"thoughtSignature":"opaque"}]}}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":1,"thoughtsTokenCount":3,"totalTokenCount":16,"cachedContentTokenCount":3}}`
			if stream {
				response = "data: " + geminiToolPart + "\n\ndata: " + geminiFinish + "\n\ndata: " + geminiUsage + "\n\n"
			}
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				expected := "/v1beta/models/gemini-frozen:generateContent"
				if stream {
					expected = "/v1beta/models/gemini-frozen:streamGenerateContent?alt=sse"
				}
				if req.URL.RequestURI() != expected || req.Header.Get("Authorization") != "Bearer upstream-test" || req.Header.Get("X-Goog-Api-Key") != "" {
					t.Errorf("unexpected native request: %s %v", req.URL, req.Header)
				}
				var input map[string]json.RawMessage
				if json.NewDecoder(req.Body).Decode(&input) != nil || input["model"] != nil || input["stream"] != nil || !strings.Contains(string(input["contents"]), "inlineData") {
					t.Errorf("incorrect Gemini body: %v", input)
				}
				w.Header().Set("Content-Type", req.Header.Get("Accept"))
				w.Header().Set("X-Oneapi-Request-Id", "gemini-ledger")
				_, _ = io.WriteString(w, response)
			}))
			defer provider.Close()
			client, err := newClient(provider.URL, "upstream-test")
			if err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			result, err := client.Gemini(t.Context(), fmt.Appendf(nil, `{"model":"gemini-frozen","stream":%t,"contents":[{"parts":[{"inlineData":{"data":"AA==","mimeType":"image/png"}}]}]}`, stream), stream, func(frame []byte) error {
				_, err := out.Write(frame)
				return err
			})
			if err != nil || !result.Complete || result.RequestID != "gemini-ledger" || result.Usage == nil || result.Usage.PromptTokens != 12 || result.Usage.CompletionTokens != 4 || out.String() != response {
				t.Fatalf("unexpected response: %+v %v %s", result, err, out.String())
			}
		})
	}
}

func TestGeminiRequiresCandidateTerminalOrPromptBlock(t *testing.T) {
	for _, invalid := range []string{geminiToolPart, geminiUsage, `{"error":{"code":500}}`, strings.Replace(geminiUsage, `"cachedContentTokenCount":3`, `"cachedContentTokenCount":14`, 1)} {
		if _, _, err := nativeGeminiEvents(strings.NewReader("data: "+invalid+"\n\n"), func([]byte) error { return nil }); !errors.Is(err, ErrResponse) {
			t.Fatalf("accepted incomplete data: %s", invalid)
		}
	}
	if _, _, err := nativeGeminiEvents(strings.NewReader("data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\"}}\n\n"), func([]byte) error { return nil }); err != nil {
		t.Fatalf("prompt block is a native result: %v", err)
	}
	for _, id := range []string{"../gemini", "gemini/split", "gemini?evil", "gemini%2fsplit"} {
		if ValidGeminiModel(id) {
			t.Fatalf("accepted unsafe model segment %q", id)
		}
	}
}
