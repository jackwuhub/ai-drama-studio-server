package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestJobRoutesDenyAnonymousAndDoNotExposeDownloadProxy(t *testing.T) {
	config, err := pgxpool.ParseConfig("postgres://localhost:5432/unused")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	u := r.Group("/api/v1")
	u.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireUser(&auth.Service{}))
	a := r.Group("/api/v1/admin")
	a.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(&auth.Service{}))
	RegisterJobRoutes(u, a, jobs.New(pool))
	for _, path := range []string{"/api/v1/generations", "/api/v1/generations/00000000-0000-0000-0000-000000000001", "/api/v1/admin/generations", "/api/v1/admin/generations/00000000-0000-0000-0000-000000000001"} {
		for _, authorization := range []string{"", "Bearer platform_key_untrusted"} {
			req := httptest.NewRequest("GET", path, nil)
			if authorization != "" {
				req.Header.Set("Authorization", authorization)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != 401 || !strings.Contains(rec.Body.String(), "UNAUTHORIZED") || rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
			}
		}
	}
	for _, path := range []string{"/api/v1/generations/00000000-0000-0000-0000-000000000001/content", "/api/v1/admin/generations/00000000-0000-0000-0000-000000000001/content"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 404 {
			t.Errorf("unsafe content route registered: %s %d", path, rec.Code)
		}
	}
}

func TestJobPageAllowsBoundedOpaqueCursor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		cursor string
		ok     bool
	}{
		{"v1." + strings.Repeat("a", 100), true},
		{strings.Repeat("a", 257), false},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/generations?limit=20&cursor="+tc.cursor, nil)
		_, _, ok := jobPage(c)
		if ok != tc.ok {
			t.Fatalf("cursor length %d: got %t", len(tc.cursor), ok)
		}
	}
}

func TestJobRoutesRegisterOnlyScopedReadEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	user := router.Group("/api/v1")
	admin := router.Group("/api/v1/admin")
	config, err := pgxpool.ParseConfig("postgres://localhost:5432/unused")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	RegisterJobRoutes(user, admin, jobs.New(pool))
	// The test checks the route registry, so middleware is intentionally omitted
	// here; middleware contracts are exercised by the authenticated router test.

	want := map[string]bool{
		"GET /api/v1/generations":           false,
		"GET /api/v1/generations/:id":       false,
		"GET /api/v1/admin/generations":     false,
		"GET /api/v1/admin/generations/:id": false,
	}
	for _, route := range router.Routes() {
		key := route.Method + " " + route.Path
		if _, known := want[key]; known {
			want[key] = true
		}
		if strings.Contains(route.Path, "/content") || strings.Contains(route.Path, "/download") {
			t.Errorf("unreviewed result proxy route registered: %s %s", route.Method, route.Path)
		}
	}
	for route, registered := range want {
		if !registered {
			t.Errorf("required scoped job route missing: %s", route)
		}
	}
}

func TestJobRoutesUnavailableServiceRegistersNothing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterJobRoutes(router.Group("/api/v1"), router.Group("/api/v1/admin"), nil)
	if got := len(router.Routes()); got != 0 {
		t.Fatalf("nil service registered %d routes", got)
	}
}

func TestJobRoutesTypedNilServiceRegistersNothing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	var service *jobs.Service
	RegisterJobRoutes(router.Group("/api/v1"), router.Group("/api/v1/admin"), service)
	if got := len(router.Routes()); got != 0 {
		t.Fatalf("typed nil service registered %d routes", got)
	}
}
