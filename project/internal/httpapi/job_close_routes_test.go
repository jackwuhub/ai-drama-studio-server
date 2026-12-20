package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestGenerationCloseRegisteredOnlyForOperatorSessions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterBusinessRoutes(router, &auth.Service{}, jobs.New(&pgxpool.Pool{}))
	for _, tc := range []struct {
		prefix string
		want   int
	}{{"/api/v1/admin", 401}, {"/api/v1", 404}, {"/v1", 404}} {
		r := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, tc.prefix+"/generations/"+refundTestID+"/close", strings.NewReader(`{"reason":"原因"}`))
		req.Header.Set("Authorization", "Bearer platform_key_untrusted")
		router.ServeHTTP(r, req)
		if r.Code != tc.want {
			t.Fatalf("%s returned %d, want %d", tc.prefix, r.Code, tc.want)
		}
	}
}

func TestGenerationCloseRouteDoesNotExposeReasonOrAcceptActorFromBody(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		marker string
	}{
		{nil, 200, `"status_reason":"operator_closed"`},
		{jobs.ErrNotClosable, 409, "GENERATION_NOT_CLOSABLE"},
	} {
		router := gin.New()
		actor := auth.Principal{Domain: auth.Operator, ID: refundTestID}
		group := router.Group("/api/v1/admin", func(c *gin.Context) { c.Set(principalKey, actor) })
		called := false
		registerJobCloseRoute(group, func(_ context.Context, p auth.Principal, id, reason string) (jobs.CloseResult, error) {
			called = true
			if p.ID != actor.ID || id != refundTestID || reason != "internal reason" {
				t.Fatalf("wrong actor or inputs")
			}
			return jobs.CloseResult{ID: id, Status: "expired", StatusReason: "operator_closed"}, tc.err
		})
		r := httptest.NewRecorder()
		router.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/v1/admin/generations/"+refundTestID+"/close", strings.NewReader(`{"reason":"internal reason","operator_id":"untrusted"}`)))
		if !called || r.Code != tc.status || !strings.Contains(r.Body.String(), tc.marker) || strings.Contains(r.Body.String(), "internal reason") {
			t.Fatalf("unexpected %d %s", r.Code, r.Body.String())
		}
	}
}
