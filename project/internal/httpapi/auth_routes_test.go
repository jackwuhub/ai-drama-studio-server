package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

func TestAuthenticationRoutesRejectAbsentSessionAndAPIKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := &auth.Service{}
	r := gin.New()
	RegisterAuthRoutes(r, s)
	for _, path := range []string{"/api/v1/me", "/api/v1/admin/me", "/api/v1/admin/operation-logs"} {
		for _, token := range []string{"", "Bearer pk_fake", "Bearer ses_invalid"} {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			if token != "" {
				request.Header.Set("Authorization", token)
			}
			recorder := httptest.NewRecorder()
			r.ServeHTTP(recorder, request)
			if recorder.Code != 401 || !strings.Contains(recorder.Body.String(), "UNAUTHORIZED") {
				t.Fatalf("%s %s: %d %s", path, token, recorder.Code, recorder.Body.String())
			}
		}
	}
}

func TestUserOperationLogsRouteIsNotRegistered(t *testing.T) {
	router := gin.New()
	RegisterAuthRoutes(router, &auth.Service{})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/operation-logs?limit=20", nil)
	request.Header.Set("Authorization", "Bearer ses_invalid")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("legacy user log route: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestOperatorAccountManagementRoutesWereRemoved(t *testing.T) {
	router := gin.New()
	RegisterAuthRoutes(router, &auth.Service{})
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/api/v1/admin/operators"},
		{http.MethodPost, "/api/v1/admin/operators"},
		{http.MethodDelete, "/api/v1/admin/operators/10000000-0000-4000-8000-000000000000"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestAuthenticationRoutesNilServiceFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterAuthRoutes(r, nil)
	for _, path := range []string{
		"/api/v1/auth/register",
		"/api/v1/auth/login",
		"/api/v1/auth/refresh",
		"/api/v1/me",
		"/api/v1/admin/me",
	} {
		method := http.MethodGet
		if strings.Contains(path, "/auth/") {
			method = http.MethodPost
		}
		req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code == http.StatusOK || w.Code == http.StatusCreated || strings.Contains(w.Body.String(), "INTERNAL_ERROR") {
			t.Fatalf("nil auth service should fail closed for %s: %d %s", path, w.Code, w.Body.String())
		}
	}
}

func TestAuthenticationEndpointBodyLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{name: "known oversize", body: strings.Repeat("x", 4097), want: http.StatusRequestEntityTooLarge},
		{name: "streamed oversize", body: `{"account":"` + strings.Repeat("x", 4090), want: http.StatusRequestEntityTooLarge},
		{name: "malformed JSON", body: "{", want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			RegisterAuthRoutes(r, &auth.Service{})
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("auth endpoint response missing no-store")
			}
			if strings.Contains(w.Body.String(), "account") || strings.Contains(w.Body.String(), "x") {
				t.Fatalf("request data reflected in error: %s", w.Body.String())
			}
		})
	}
}

func TestRegistrationShortCodeAttemptsAreLimitedBySource(t *testing.T) {
	r := gin.New()
	RegisterAuthRoutes(r, &auth.Service{})
	for i := 0; i < 11; i++ {
		// Invalid account prevents DB access, but every registration attempt
		// with a short code must count before any validation/lookup is made.
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(fmt.Sprintf(`{"invite_code":"%06d"}`, i)))
		req.RemoteAddr = "192.0.2.1:1234"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i+1))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		want := http.StatusUnprocessableEntity
		if i == 10 {
			want = http.StatusTooManyRequests
		}
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("attempt %d: status %d (want %d), cache %q", i+1, w.Code, want, w.Header().Get("Cache-Control"))
		}
	}
}
