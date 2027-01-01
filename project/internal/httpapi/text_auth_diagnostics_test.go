package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"github.com/gin-gonic/gin"
)

func TestTextAuthRejectionDiagnostics(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	valid := "sk-" + strings.Repeat("A", 43)
	tests := []struct {
		name, path, auth, apiKey, reason string
		duplicate                        bool
		authErr                          error
		valid                            bool
		status                           int
	}{
		{"missing", "/v1/chat/completions", "", "", "missing_auth_header", false, nil, false, 401},
		{"conflict", "/v1/chat/completions", "Bearer " + valid, valid, "conflicting_auth_headers", false, nil, false, 401},
		{"duplicate", "/v1/chat/completions", "Bearer " + valid, "", "duplicate_auth_header", true, nil, false, 401},
		{"scheme", "/v1/chat/completions", "Basic sensitive", "", "invalid_auth_scheme", false, nil, false, 401},
		{"format", "/v1/chat/completions", "Bearer sensitive", "", "invalid_key_format", false, nil, false, 401},
		{"unsupported", "/v1/chat/completions", "", valid, "unsupported_auth_header", false, nil, false, 401},
		{"not found", "/v1/chat/completions", "Bearer " + valid, "", "key_not_found", false, apikey.ErrNotFound, true, 401},
		{"inactive", "/v1/messages", "", valid, "key_inactive", false, apikey.ErrInactive, true, 401},
		{"unavailable", "/v1/responses", "Bearer " + valid, "", "authentication_unavailable", false, errors.New("private database error"), true, 503},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			called := false
			router := gin.New()
			RegisterTextProtocolRoutes(router, protocolSubmitFunc(func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error) {
				t.Fatal("generation must not run after rejected authentication")
				return generation.SubmitResult{}, nil
			}), protocolAuthFunc(func(_ context.Context, secret string) (apikey.Key, error) {
				called = true
				if secret != valid {
					t.Fatal("unexpected credential passed to authenticator")
				}
				return apikey.Key{}, tc.authErr
			}))
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader("{}"))
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			if tc.apiKey != "" {
				req.Header.Set("X-Api-Key", tc.apiKey)
			}
			if tc.duplicate {
				req.Header.Add("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.status || called != tc.valid {
				t.Fatalf("status=%d authenticated=%v", rec.Code, called)
			}
			var entry map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &entry); err != nil {
				t.Fatalf("invalid diagnostic log: %v", err)
			}
			var formatResult any
			if tc.valid || tc.reason == "invalid_key_format" {
				formatResult = tc.valid
			}
			if entry["reason"] != tc.reason || entry["key_format_valid"] != formatResult ||
				entry["authorization_present"] != (tc.auth != "") || entry["x_api_key_present"] != (tc.apiKey != "") ||
				entry["request_id"] != rec.Header().Get("Request-Id") {
				t.Fatalf("unexpected diagnostic fields: %v", entry)
			}
			for _, sensitive := range []string{valid, "sensitive", "private database error", "Bearer "} {
				if strings.Contains(logs.String(), sensitive) || strings.Contains(rec.Body.String(), sensitive) {
					t.Fatal("credential or internal error leaked")
				}
			}
		})
	}
}
