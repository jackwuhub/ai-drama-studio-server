package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

type validationAuthFunc func(context.Context, auth.Domain, string) (auth.Principal, error)

func (fn validationAuthFunc) Authenticate(ctx context.Context, domain auth.Domain, token string) (auth.Principal, error) {
	return fn(ctx, domain, token)
}

type validationSubmitFunc func(context.Context, generation.ValidationRequest, func([]byte) error) (generation.SubmitResult, bool, error)

func (fn validationSubmitFunc) SubmitValidation(ctx context.Context, in generation.ValidationRequest, emit func([]byte) error) (generation.SubmitResult, bool, error) {
	return fn(ctx, in, emit)
}

func TestOneClickValidationOnlyAcceptsOwnedUserAndControlledInput(t *testing.T) {
	for _, tt := range []struct {
		name, tokens, key, body string
		status                  int
		want                    string
		stream, dispatch        bool
	}{
		{"missing session", "", "attempt", `{"model_id":"reviewed"}`, 403, "VALIDATION_USER_REQUIRED", false, false},
		{"operator token", "operator", "attempt", `{"model_id":"reviewed"}`, 403, "VALIDATION_USER_REQUIRED", false, false},
		{"duplicate session", "user-session,user-session", "attempt", `{"model_id":"reviewed"}`, 403, "VALIDATION_USER_REQUIRED", false, false},
		{"missing key", "user-session", "", `{"model_id":"reviewed"}`, 422, "INVALID_INPUT", false, false},
		{"arbitrary actor", "user-session", "attempt", `{"model_id":"reviewed","user_id":"other"}`, 422, "INVALID_INPUT", false, false},
		{"arbitrary body", "user-session", "attempt", `{"model_id":"reviewed","body":{"prompt":"arbitrary"}}`, 422, "INVALID_INPUT", false, false},
		{"invalid skill", "user-session", "attempt", `{"model_id":"reviewed","validation_skill_id":"alias"}`, 422, "INVALID_INPUT", false, false},
		{"selected skill", "user-session", "attempt", `{"model_id":"reviewed","validation_skill_id":"12345678-0000-4000-8000-000000000009"}`, 200, `"job_id":"job"`, false, true},
		{"draft", "user-session", "attempt", `{"model_id":"draft"}`, 422, "GENERATION_UNAVAILABLE", false, true},
		{"media", "user-session", "attempt", `{"model_id":"reviewed"}`, 200, `"job_id":"job"`, false, true},
		{"text", "user-session", "attempt", `{"model_id":"reviewed"}`, 200, `event: result`, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			authenticate := validationAuthFunc(func(_ context.Context, domain auth.Domain, token string) (auth.Principal, error) {
				if domain != auth.User {
					t.Fatalf("unexpected auth domain: %s", domain)
				}
				if token != "user-session" {
					return auth.Principal{}, auth.ErrUnauthorized
				}
				return auth.Principal{ID: "owned-test-user"}, nil
			})
			called := false
			service := validationSubmitFunc(func(_ context.Context, in generation.ValidationRequest, emit func([]byte) error) (generation.SubmitResult, bool, error) {
				called = true
				if in.UserID != "owned-test-user" || in.IdempotencyKey != "attempt" {
					t.Fatalf("unexpected submission: %+v", in)
				}
				if tt.name == "selected skill" && in.SkillID != "12345678-0000-4000-8000-000000000009" {
					t.Fatalf("explicit Skill ID was not forwarded: %+v", in)
				}
				if in.ModelID == "draft" {
					return generation.SubmitResult{}, false, models.ErrReviewUnavailable
				}
				if tt.stream {
					_ = emit([]byte("data: sample\n\n"))
				}
				return generation.SubmitResult{JobID: "job", Status: "running"}, tt.stream, nil
			})
			router := gin.New()
			registerOneClickModelValidationRoute(router.Group("/api/v1/admin"), authenticate, service)
			request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/model-validation/one-click", strings.NewReader(tt.body))
			for _, token := range strings.Split(tt.tokens, ",") {
				request.Header.Add("X-Validation-User-Session", token)
			}
			request.Header.Set("Idempotency-Key", tt.key)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tt.status || !strings.Contains(response.Body.String(), tt.want) || called != tt.dispatch {
				t.Fatalf("status=%d body=%s called=%v", response.Code, response.Body.String(), called)
			}
			if tt.stream && response.Header().Get("Content-Type") != "text/event-stream" {
				t.Fatalf("unexpected content type: %s", response.Header().Get("Content-Type"))
			}
		})
	}
}

func TestObsoleteUserBilledValidationIsNotRegistered(t *testing.T) {
	router := NewBusinessRouter(slog.Default(), nil, &auth.Service{}, BusinessServices{Generation: &generation.Service{}})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/model-validation/one-click", strings.NewReader(`{"model_id":"reviewed"}`))
	request.Header.Set("X-Validation-User-Session", "user-session")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), "NOT_FOUND") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}
