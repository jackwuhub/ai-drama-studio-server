package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestModelReviewRoutesAreOperatorOnlyAndNoStore(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	config, err := pgxpool.ParseConfig("postgres://localhost:5432/unused")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	router := gin.New()
	RegisterModelReviewRoutes(router, &auth.Service{}, models.NewReviewPreflightStore(pool))
	const prefix = "/api/v1/admin/model-reviews"
	const offeringID = "00000000-0000-4000-8000-000000000000"
	want := map[string]bool{
		"GET " + prefix + "/gaps":                    true,
		"GET " + prefix + "/pending-snapshots":       true,
		"GET " + prefix + "/offerings/:id":           true,
		"GET " + prefix + "/offerings/:id/preflight": true,
		"POST " + prefix + "/offerings/:id/tests":    true,
	}
	for _, route := range router.Routes() {
		key := route.Method + " " + route.Path
		if !want[key] {
			t.Fatalf("unexpected route: %s", key)
		}
		delete(want, key)
		path := strings.ReplaceAll(route.Path, ":id", offeringID)
		for _, bearer := range []string{"", "Bearer ads_sk_not_an_operator", "Bearer user_session_not_an_operator"} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(route.Method, path, nil)
			if bearer != "" {
				req.Header.Set("Authorization", bearer)
			}
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s with %q: status=%d cache=%q", key, bearer, rec.Code, rec.Header().Get("Cache-Control"))
			}
			if strings.Contains(rec.Body.String(), "postgres") {
				t.Fatalf("internal detail exposed: %s", rec.Body.String())
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("routes not registered: %v", want)
	}
}

func TestModelReviewRoutesDoNotRegisterWithoutDependencies(t *testing.T) {
	router := gin.New()
	RegisterModelReviewRoutes(router, nil, models.ReviewPreflightStore{})
	RegisterModelReviewRoutes(router, &auth.Service{}, models.ReviewPreflightStore{})
	if len(router.Routes()) != 0 {
		t.Fatalf("unprotected routes registered: %+v", router.Routes())
	}
}
