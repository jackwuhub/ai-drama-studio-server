package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/adminview"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/wallet"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAdminViewsRequireOperatorSession(t *testing.T) {
	// Mount under precisely the existing RequireOperator middleware contract.
	gin.SetMode(gin.TestMode)
	router := gin.New()
	admin := router.Group("/api/v1/admin")
	admin.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(&auth.Service{}))
	config, err := pgxpool.ParseConfig("postgres://localhost:5432/unused")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	RegisterAdminViewRoutes(admin, adminview.New(pool), wallet.NewService(pool))
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/v1/admin/users"},
		{"GET", "/api/v1/admin/users/00000000-0000-0000-0000-000000000001"},
		{"GET", "/api/v1/admin/recharges"},
		{"POST", "/api/v1/admin/users/00000000-0000-0000-0000-000000000001/recharge"},
	} {
		req := httptest.NewRequest(route.method, route.path, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 401 || !strings.Contains(w.Body.String(), `"UNAUTHORIZED"`) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unprotected route %s %s: %d %s", route.method, route.path, w.Code, w.Body.String())
		}
	}
}
