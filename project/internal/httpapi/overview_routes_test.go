package httpapi

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOverviewRequiresUserSession(t *testing.T) {
	reader := &emptyJobReader{}
	router := NewBusinessRouter(slog.Default(), nil, &auth.Service{}, BusinessServices{Jobs: jobs.NewWithQueryer(&pgxpool.Pool{}, reader)})
	for _, path := range []string{"/api/v1/me/overview?days=7", "/api/v1/me/overview?days=30"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 401 || rec.Header().Get("Cache-Control") != "no-store" || len(reader.queries) != 0 {
			t.Fatalf("%s: %d %v %s", path, rec.Code, rec.Header(), rec.Body.String())
		}
	}
}

func TestOverviewWireContractUsesSessionOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const owner = "00000000-0000-0000-0000-000000000001"
	router := gin.New()
	user := router.Group("/api/v1", func(c *gin.Context) {
		c.Set(principalKey, auth.Principal{ID: owner, Domain: auth.User})
	})
	called := 0
	registerUserOverviewRoute(user, func(_ context.Context, id string, days int, zone string) (jobs.Overview, error) {
		called++
		if id != owner || days != 7 || zone != "Asia/Shanghai" {
			t.Fatalf("unexpected overview input %q %d %q", id, days, zone)
		}
		return jobs.Overview{Days: []jobs.OverviewDay{{Date: "2026-12-19", Text: 1, ChargedPoints: "0.000000", RefundedPoints: "0.000001", NetPoints: "-0.000001"}}}, nil
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/me/overview?days=7&timezone=Asia%2FShanghai&user_id=00000000-0000-0000-0000-000000000002", nil))
	const want = `{"days":[{"date":"2026-12-19","text":1,"image":0,"video":0,"charged_points":"0.000000","refunded_points":"0.000001","net_points":"-0.000001"}]}`
	if rec.Code != 200 || rec.Body.String() != want || called != 1 {
		t.Fatalf("unexpected response %d %s, calls=%d", rec.Code, rec.Body.String(), called)
	}
	for _, path := range []string{"/api/v1/me/overview", "/api/v1/me/overview?days=8", "/api/v1/me/overview?days=07"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), "INVALID_INPUT") || called != 1 {
			t.Errorf("%s: %d %s, calls=%d", path, rec.Code, rec.Body.String(), called)
		}
	}
}
