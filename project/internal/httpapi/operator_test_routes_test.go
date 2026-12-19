package httpapi

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/operatortest"
	"github.com/gin-gonic/gin"
)

func TestOperatorModelTestsRequireOperatorSession(t *testing.T) {
	service, err := operatortest.New(filepath.Join(t.TempDir(), "journal"), &generation.Service{})
	if err != nil {
		t.Fatal(err)
	}
	router := NewBusinessRouter(slog.Default(), nil, &auth.Service{}, BusinessServices{OperatorTests: service})
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/v1/admin/model-tests"}, {"GET", "/api/v1/admin/model-tests/options?model_id=x"},
		{"GET", "/api/v1/admin/model-tests?attempt_key=same"}, {"GET", "/api/v1/admin/model-tests/xyz/content"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"model_id":"x","mode":"text"}`))
		req.Header.Set("X-Validation-User-Session", "a-user-token")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("%s got %d", tc.path, res.Code)
		}
	}
}

func TestUnconfiguredOperatorTestsReturnExplicitServiceError(t *testing.T) {
	router := gin.New()
	registerOperatorTestRoutes(router.Group("/admin"), nil)
	for _, path := range []string{"/admin/model-tests/options?model_id=claude-haiku-5-5", "/admin/model-tests?attempt_key=x", "/admin/model-tests/x", "/admin/model-tests/x/content"} {
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusServiceUnavailable || !strings.Contains(res.Body.String(), "MODEL_TEST_STORAGE_UNAVAILABLE") {
			t.Fatalf("%s: %d %s", path, res.Code, res.Body.String())
		}
	}
}
