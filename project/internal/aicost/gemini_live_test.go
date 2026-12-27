package aicost

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/upstream"
)

// This test submits one paid generation only with explicit opt-in. Never retry
// the submission on an unknown outcome. No credentials or image data are logged.
func TestGeminiImageLiveOnce(t *testing.T) {
	if os.Getenv("AICOST_GEMINI_LIVE_ONCE") != "1" {
		t.Skip("paid test requires explicit opt-in")
	}
	token := os.Getenv("AICOST_API_KEY")
	if token == "" {
		t.Fatal("missing AICost credential")
	}
	token = "sk-" + strings.TrimPrefix(token, "sk-")
	posts := 0
	client, err := NewClient(token, func(base http.RoundTripper) http.RoundTripper {
		return catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodPost {
				return base.RoundTrip(req)
			}
			posts++
			if posts != 1 {
				return nil, ErrTransport
			}
			resp, err := base.RoundTrip(req)
			if err != nil {
				return nil, err
			}
			if resp.StatusCode != http.StatusOK {
				t.Logf("upstream HTTP status %d", resp.StatusCode)
				return resp, nil
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxImageResponseBytes+1))
			resp.Body.Close()
			if readErr != nil || len(body) > maxImageResponseBytes {
				return nil, ErrResponse
			}
			resp.Body = io.NopCloser(bytes.NewReader(body))
			var envelope struct {
				Candidates []struct {
					Content struct {
						Parts []struct {
							InlineData *struct {
								MIMEType string `json:"mimeType"`
								Data     string `json:"data"`
							} `json:"inlineData"`
						} `json:"parts"`
					} `json:"content"`
				} `json:"candidates"`
			}
			if json.Unmarshal(body, &envelope) == nil {
				parts, inline := 0, 0
				for _, c := range envelope.Candidates {
					for _, p := range c.Content.Parts {
						parts++
						if p.InlineData != nil && p.InlineData.Data != "" {
							inline++
						}
					}
				}
				t.Logf("HTTP %d candidates=%d parts=%d inline_images=%d ledger_header=%t", resp.StatusCode, len(envelope.Candidates), parts, inline, resp.Header.Get(upstream.LedgerRequestIDHeader) != "")
			}
			return resp, nil
		})
	})
	if err != nil {
		t.Fatal("invalid client configuration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	const model = "gemini-3.1-flash-image-preview"
	ids, err := client.FetchModelIDs(ctx)
	if err != nil || !slices.Contains(ids, model) {
		t.Fatal("model visibility preflight failed; no generation submitted")
	}
	result, err := client.CreateGeminiImage(ctx, model, "A simple watercolor painting of a small blue teacup on a white table.")
	if err != nil {
		t.Fatalf("generation failed after %d submission(s): %v", posts, err)
	}
	mime, err := media.ValidateImage(result.ImageBytes())
	if err != nil || posts != 1 {
		t.Fatal("image validation failed")
	}
	t.Logf("validated image mime=%s bytes=%d submissions=%d", mime, len(result.ImageBytes()), posts)
}
