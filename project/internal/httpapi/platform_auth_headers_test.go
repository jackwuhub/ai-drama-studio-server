package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"github.com/gin-gonic/gin"
)

func TestTextProtocolMatchingAuthHeaders(t *testing.T) {
	key := "sk-" + strings.Repeat("A", 43)
	other := "sk-" + strings.Repeat("B", 43)
	for _, tc := range []struct {
		name, path   string
		auth, apiKey []string
		accepted     bool
	}{
		{"bearer", "/v1/chat/completions", []string{"Bearer " + key}, nil, true},
		{"matching chat", "/v1/chat/completions", []string{"Bearer " + key}, []string{key}, true},
		{"matching responses", "/v1/responses", []string{"Bearer " + key}, []string{key}, true},
		{"matching messages", "/v1/messages", []string{"Bearer " + key}, []string{key}, true},
		{"messages key", "/v1/messages", nil, []string{key}, true},
		{"chat key only", "/v1/chat/completions", nil, []string{key}, false},
		{"different", "/v1/chat/completions", []string{"Bearer " + key}, []string{other}, false},
		{"duplicate authorization", "/v1/chat/completions", []string{"Bearer " + key, "Bearer " + key}, []string{key}, false},
		{"duplicate key", "/v1/chat/completions", []string{"Bearer " + key}, []string{key, key}, false},
		{"invalid scheme", "/v1/chat/completions", []string{"Basic " + key}, []string{key}, false},
		{"invalid key", "/v1/chat/completions", []string{"Bearer invalid"}, []string{"invalid"}, false},
		{"missing", "/v1/chat/completions", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			router := gin.New()
			RegisterTextProtocolRoutes(router, protocolSubmitFunc(func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error) {
				t.Fatal("invalid body must not submit")
				return generation.SubmitResult{}, nil
			}), protocolAuthFunc(func(_ context.Context, secret string) (apikey.Key, error) {
				calls++
				if secret != key {
					t.Fatal("unexpected credential")
				}
				return apikey.Key{ID: "key", UserID: "owner"}, nil
			}))
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader("{}"))
			for _, v := range tc.auth {
				req.Header.Add("Authorization", v)
			}
			for _, v := range tc.apiKey {
				req.Header.Add("X-Api-Key", v)
			}
			req.Header.Set("Anthropic-Version", "2023-06-01")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if tc.accepted && (calls != 1 || rec.Code != 400) || !tc.accepted && (calls != 0 || rec.Code != 401) {
				t.Fatalf("status=%d authentications=%d", rec.Code, calls)
			}
			if strings.Contains(rec.Body.String(), key) || strings.Contains(rec.Body.String(), other) {
				t.Fatal("credential leaked")
			}
		})
	}
}
