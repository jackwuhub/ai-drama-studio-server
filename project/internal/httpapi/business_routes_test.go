package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/activation"
	"ai-drama-studio-server/internal/adminview"
	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/invitation"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/wallet"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestBusinessRoutesRequireCorrectSessionDomain(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	poolConfig, err := pgxpool.ParseConfig("postgres://localhost:5432/unused")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	handler := NewBusinessRouter(logger, func(context.Context) error { return nil }, &auth.Service{}, BusinessServices{
		Invitations: invitation.NewService(pool, nil), Wallet: wallet.NewService(pool), Activation: activation.New(pool), Keys: &apikey.Service{}, AdminViews: adminview.New(nil), Jobs: jobs.New(pool),
	})
	paths := []struct{ method, path string }{
		{"POST", "/api/v1/invite-codes"}, {"GET", "/api/v1/invite-codes"}, {"GET", "/api/v1/referrals"},
		{"GET", "/api/v1/wallet"}, {"GET", "/api/v1/wallet/consumption"}, {"POST", "/api/v1/activation-codes/redeem"}, {"GET", "/api/v1/me/activation"},
		{"GET", "/api/v1/me/activation-codes"}, {"POST", "/api/v1/api-keys"}, {"GET", "/api/v1/api-keys"},
		{"POST", "/api/v1/api-keys/00000000-0000-0000-0000-000000000001/pause"},
		{"POST", "/api/v1/api-keys/00000000-0000-0000-0000-000000000001/resume"},
		{"DELETE", "/api/v1/api-keys/00000000-0000-0000-0000-000000000001"},
		{"GET", "/api/v1/api-keys/00000000-0000-0000-0000-000000000001/usage"},
		{"GET", "/api/v1/admin/users/00000000-0000-0000-0000-000000000001/api-keys"},
		{"GET", "/api/v1/admin/users/00000000-0000-0000-0000-000000000001/api-keys/00000000-0000-0000-0000-000000000002/secret"},
		{"GET", "/api/v1/models"}, {"GET", "/api/v1/admin/referrals"},
		{"POST", "/api/v1/quotes"},
		{"GET", "/api/v1/generations"}, {"GET", "/api/v1/generations/00000000-0000-0000-0000-000000000001"}, {"GET", "/api/v1/admin/generations"},
		{"GET", "/api/v1/admin/generations/00000000-0000-0000-0000-000000000001"},
		{"POST", "/api/v1/admin/users/00000000-0000-0000-0000-000000000001/recharge"}, {"POST", "/api/v1/admin/recharges/00000000-0000-0000-0000-000000000001/reverse"},
		{"POST", "/api/v1/admin/activation-codes"}, {"GET", "/api/v1/admin/activation-codes"}, {"GET", "/api/v1/admin/activation-codes/export"},
		{"POST", "/api/v1/admin/users/00000000-0000-0000-0000-000000000001/activation-codes"},
		{"GET", "/api/v1/admin/users/00000000-0000-0000-0000-000000000001/activation-codes"},
	}
	for _, p := range paths {
		t.Run(p.method+" "+p.path, func(t *testing.T) {
			req := httptest.NewRequest(p.method, p.path, strings.NewReader(`{"user_id":"00000000-0000-0000-0000-000000000002"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != 401 || !strings.Contains(rec.Body.String(), `"UNAUTHORIZED"`) {
				t.Fatalf("unprotected business route: %d %s", rec.Code, rec.Body.String())
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("authenticated route missing no-store")
			}
		})
	}
}

func TestBusinessErrorMappingNoInternalDisclosure(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{invitation.ErrInvalidCursor, 422, "INVALID_INPUT"}, {wallet.ErrInput, 422, "INVALID_INPUT"},
		{activation.ErrUnavailable, 422, "INVALID_CODE"}, {wallet.ErrAlreadyReversed, 409, "CONFLICT"},
		{activation.ErrAlreadyCommitted, 409, "ALREADY_COMMITTED"}, {activation.ErrIdempotencyConflict, 409, "IDEMPOTENCY_CONFLICT"}, {activation.ErrCommitUnknown, 503, "COMMIT_UNKNOWN"},
		{apikey.ErrLimit, 409, "LIMIT_REACHED"}, {apikey.ErrModel, 422, "MODEL_UNAVAILABLE"},
		{apikey.ErrNotFound, 404, "NOT_FOUND"}, {errors.New("sensitive db dsn"), 500, "INTERNAL_ERROR"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		businessError(c, tc.err)
		var payload struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if rec.Code != tc.status || payload.Error.Code != tc.code || strings.Contains(rec.Body.String(), "sensitive") {
			t.Fatalf("err=%v response=%d %s", tc.err, rec.Code, rec.Body.String())
		}
	}
}

func TestPaginationRejectsDuplicateAndOutOfRangeParameters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, query := range []string{
		"?limit=1&limit=2",
		"?offset=1&offset=2",
		"?cursor=a&cursor=b",
		"?limit=0",
		"?limit=101",
		"?offset=-1",
		"?cursor=" + strings.Repeat("x", 257),
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("GET", "/api/v1/jobs"+query, nil)
		if _, _, ok := pagination(c); ok || rec.Code != 422 || !strings.Contains(rec.Body.String(), "INVALID_INPUT") {
			t.Errorf("query %q accepted or misclassified: ok=%v status=%d body=%s", query, ok, rec.Code, rec.Body.String())
		}
	}
}

func TestBusinessRouterRegistersEachContractRouteOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil }, &auth.Service{}, BusinessServices{}).(*gin.Engine)
	seen := map[string]int{}
	for _, route := range router.Routes() {
		seen[route.Method+" "+route.Path]++
	}
	for _, route := range []string{
		"GET /healthz",
		"GET /readyz",
		"POST /api/v1/quotes",
		"GET /api/v1/models",
	} {
		if seen[route] != 1 {
			t.Errorf("route %s registered %d times", route, seen[route])
		}
	}
}

func TestBusinessRouterDoesNotExposeRemovedLogRoutes(t *testing.T) {
	router := NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, &auth.Service{}, BusinessServices{})
	for _, path := range []string{
		"/api/v1/admin/server-error-logs",
		"/api/v1/admin/operation-logs",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s returned %d, want 404", path, rec.Code)
		}
	}
}

func TestOptionalDomainRouteRegistrarsFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	user := router.Group("/api/v1")
	admin := router.Group("/api/v1/admin")
	RegisterInvitationRoutes(user, admin, invitation.NewService(nil, nil))
	RegisterWalletRoutes(user, admin, wallet.Service{})
	RegisterAPIKeyRoutes(user, nil)
	RegisterPublicModelRoutes(user, models.PublicStore{})
	want := map[string]bool{
		"GET /api/v1/models":                      true,
		"GET /api/v1/models/:id":                  true,
		"GET /api/v1/models/:id/quote-parameters": true,
		"POST /api/v1/quotes":                     true,
	}
	routes := router.Routes()
	if len(routes) != len(want) {
		t.Fatalf("unexpected optional routes: %+v", routes)
	}
	for _, route := range routes {
		if !want[route.Method+" "+route.Path] {
			t.Fatalf("unexpected fallback route: %s %s", route.Method, route.Path)
		}
	}
}

func TestQuoteRouteRequiresUserSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil }, &auth.Service{}, BusinessServices{}).(*gin.Engine)
	for _, body := range []string{`{}`, `{"model":"anything","prompt":"no charge"}`} {
		req := httptest.NewRequest("POST", "/api/v1/quotes", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer ads_sk_untrusted")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 401 || !strings.Contains(rec.Body.String(), "UNAUTHORIZED") {
			t.Fatalf("quote route accepted untrusted credential: %d %s", rec.Code, rec.Body.String())
		}
	}
}

func TestQuoteRequiresParametersObject(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterPublicModelRoutes(router.Group("/api/v1"), models.PublicStore{})
	for _, body := range []string{
		`{"model_id":"model"}`,
		`{"model_id":"model","parameters":null}`,
		`{"model_id":"model","parameters":[]}`,
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/quotes", strings.NewReader(body)))
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "INVALID_INPUT") {
			t.Errorf("quote body %s: status=%d body=%s", body, rec.Code, rec.Body.String())
		}
	}
}

func TestPublicModelCapabilityRejectsDuplicatesAndUnknownValues(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterPublicModelRoutes(router.Group("/api/v1"), models.PublicStore{})
	for _, query := range []string{"?capability=text&capability=video_generation", "?capability=unknown"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/models"+query, nil))
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), "INVALID_INPUT") {
			t.Errorf("query %q status=%d body=%s", query, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/models", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("empty legacy public projection: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUntrustedProxyHeadersCannotSpoofSourceIP(t *testing.T) {
	for _, router := range []*gin.Engine{NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil }).(*gin.Engine), NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil }, &auth.Service{}, BusinessServices{}).(*gin.Engine)} {
		router.GET("/probe-ip", func(c *gin.Context) { c.String(200, c.ClientIP()) })
		for _, xff := range []string{"198.51.100.1", "203.0.113.7"} {
			req := httptest.NewRequest("GET", "/probe-ip", nil)
			req.RemoteAddr = "192.0.2.19:30123"
			req.Header.Set("X-Forwarded-For", xff)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != 200 || rec.Body.String() != "192.0.2.19" {
				t.Fatalf("trusted forged XFF: %d %q", rec.Code, rec.Body.String())
			}
		}
	}
}

func TestBusinessRouterDoesNotLogSecrets(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	h := NewBusinessRouter(logger, func(context.Context) error { return nil }, &auth.Service{}, BusinessServices{})
	req := httptest.NewRequest("GET", "/api/v1/models?secret=NEVER_LOG", nil)
	req.Header.Set("Authorization", "Bearer NEVER_LOG")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 || strings.Contains(buf.String(), "NEVER_LOG") {
		t.Fatalf("secret leaked: %d %s", rec.Code, buf.String())
	}
}

func TestBusinessRouterDoesNotExposeSyntheticFixtures(t *testing.T) {
	router := NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, &auth.Service{}, BusinessServices{})
	for _, path := range []string{"/model-test-fixtures/image.png", "/model-test-fixtures/video.mp4"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if w.Code != http.StatusNotFound {
				t.Errorf("%s %s returned %d, want 404", method, path, w.Code)
			}
		}
	}
}
