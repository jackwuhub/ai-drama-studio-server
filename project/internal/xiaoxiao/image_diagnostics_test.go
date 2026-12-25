package xiaoxiao

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

func TestImageReferenceDiagnosticsRedactResponse(t *testing.T) {
	previous := slog.Default()
	defer slog.SetDefault(previous)
	for _, tc := range []struct {
		name, image, reason, check string
		hasURL, hasBase64          bool
	}{
		{"both", `{"url":"https://xiaoxiao.lat/image?secret=private","b64_json":"private-base64"}`, "url_and_base64", "allowed", true, true},
		{"missing", `{}`, "missing_image_data", "missing", false, false},
		{"host", `{"url":"https://untrusted.example.com/image?secret=private"}`, "url_not_allowed", "host_not_allowed", true, false},
		{"http", `{"url":"http://xiaoxiao.lat/image?secret=private"}`, "url_not_allowed", "not_https", true, false},
		{"port", `{"url":"https://xiaoxiao.lat:8443/image?secret=private"}`, "url_not_allowed", "invalid_url", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
			calls := 0
			c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
				calls++
				return fixtureResponse(200, `{"data":[`+tc.image+`]}`), nil
			})
			_, err := c.CreateImage(t.Context(), []byte(`{"model":"gpt-image-2","prompt":"fixture","size":"1024x1024"}`))
			if !errors.Is(err, ErrResponse) || calls != 1 {
				t.Fatalf("expected one rejected response, got %v and %d calls", err, calls)
			}
			var entry struct {
				Stage, Reason string
				URLCheck      string `json:"url_check"`
				HasURL        bool   `json:"has_url"`
				HasBase64     bool   `json:"has_base64"`
			}
			if err := json.Unmarshal(log.Bytes(), &entry); err != nil || entry.Stage != "reference_or_encoding" || entry.Reason != tc.reason || entry.URLCheck != tc.check || entry.HasURL != tc.hasURL || entry.HasBase64 != tc.hasBase64 {
				t.Fatalf("unexpected diagnostic: %s (%v)", log.String(), err)
			}
			for _, secret := range []string{"https://", "http://", "xiaoxiao.lat", "untrusted.example.com", "private", "fixture"} {
				if strings.Contains(log.String(), secret) {
					t.Fatalf("diagnostic contains forbidden value %q", secret)
				}
			}
		})
	}
}
