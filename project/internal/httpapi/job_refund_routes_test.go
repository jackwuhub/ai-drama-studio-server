package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

const refundTestID = "00000000-0000-0000-0000-000000000001"

func TestBusinessRouterRefundIsOperatorOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterBusinessRoutes(router, &auth.Service{}, jobs.New(&pgxpool.Pool{}))
	for _, tc := range []struct {
		path, bearer string
		status       int
	}{
		{"/api/v1/admin/generations/" + refundTestID + "/refund", "", 401},
		{"/api/v1/admin/generations/" + refundTestID + "/refund", "Bearer platform_key_untrusted", 401},
		{"/api/v1/generations/" + refundTestID + "/refund", "", 404},
		{"/v1/generations/" + refundTestID + "/refund", "Bearer platform_key_untrusted", 404},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"reason":"测试"}`))
		req.Header.Set("Authorization", tc.bearer)
		r := httptest.NewRecorder()
		router.ServeHTTP(r, req)
		if r.Code != tc.status || tc.status == 401 && r.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s", tc.path, r.Code, r.Body.String())
		}
	}
}

func TestRefundRouteContractsAndNoSensitiveOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		domain   auth.Domain
		err      error
		status   int
		contains string
	}{
		{auth.User, nil, 401, "UNAUTHORIZED"},
		{auth.Operator, nil, 200, `"refund_amount":"1.000000"`},
		{auth.Operator, jobs.ErrNotFound, 404, "NOT_FOUND"},
		{auth.Operator, jobs.ErrNotRefundable, 409, "GENERATION_NOT_REFUNDABLE"},
		{auth.Operator, jobs.ErrInvalid, 422, "INVALID_INPUT"},
		{auth.Operator, errors.New("nonpublic storage failure"), 500, "INTERNAL_ERROR"},
	} {
		t.Run(tc.contains, func(t *testing.T) {
			router := gin.New()
			actor := auth.Principal{Domain: tc.domain, ID: refundTestID}
			group := router.Group("/api/v1/admin", func(c *gin.Context) { c.Set(principalKey, actor) })
			called := false
			registerJobRefundRoute(group, func(_ context.Context, p auth.Principal, id, reason string) (jobs.RefundResult, error) {
				called = true
				if p.ID != actor.ID || p.Domain != actor.Domain || id != refundTestID || reason != "nonpublic refund reason" {
					t.Fatalf("refund args: %+v %s %s", p, id, reason)
				}
				return jobs.RefundResult{ID: id, RefundedPoints: "1.000000", RefundAmount: "1.000000"}, tc.err
			})
			r := httptest.NewRecorder()
			router.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/v1/admin/generations/"+refundTestID+"/refund",
				strings.NewReader(`{"reason":"nonpublic refund reason","operator_id":"untrusted identity","refund_amount":"100.000000"}`)))
			if got := r.Body.String(); r.Code != tc.status || !strings.Contains(got, tc.contains) || strings.Contains(got, "nonpublic") || called != (tc.domain == auth.Operator) {
				t.Fatalf("refund route: %d %s, service called: %v", r.Code, got, called)
			}
		})
	}
}
