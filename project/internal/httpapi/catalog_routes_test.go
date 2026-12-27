package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPriceDraftBillingConflictReturnsActionableResponse(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	catalogError(ctx, fmt.Errorf("save draft: %w", models.ErrPriceBillingConflict))
	if recorder.Code != 409 || !strings.Contains(recorder.Body.String(), `"code":"PRICE_BILLING_CONFLICT"`) {
		t.Fatalf("billing conflict status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestProtectedModelDraftRemovalReturnsConflict(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	catalogError(c, models.ErrModelDraftRemovalBlocked)
	if recorder.Code != 409 || !strings.Contains(recorder.Body.String(), `"code":"MODEL_DRAFT_REMOVAL_BLOCKED"`) {
		t.Fatalf("unexpected protected draft response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestOperatorConfigurationBodyScopes(t *testing.T) {
	for _, test := range []struct {
		input string
		scope string
	}{
		{`{}`, models.XiaoxiaoCatalogScope},
		{`{"channel_scope":"channel:xiaoxiao"}`, models.XiaoxiaoCatalogScope},
		{`{"channel_scope":"channel:aicost"}`, models.AICostCatalogScope},
		{`{"channel_scope":"channel:another"}`, ""},
		{`{"channel_scope":""}`, ""},
		{`{"channel_scope":null}`, ""},
		{`{"channel_scope":123}`, ""},
	} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest("POST", "/api/v1/admin/upstream/models/configurations", strings.NewReader(test.input))
		var input struct {
			ChannelScope json.RawMessage `json:"channel_scope,omitempty"`
		}
		if !decodeTemplate(ctx, &input) {
			t.Fatal("fixture did not decode")
		}
		scope, ok := bodyOperatorConfigurationScope(ctx, input.ChannelScope)
		if scope != test.scope || ok != (test.scope != "") || !ok && (rec.Code != 422 || !strings.Contains(rec.Body.String(), `"MODEL_CHANNEL_UNSUPPORTED"`)) {
			t.Errorf("scope payload %s: got %q (%t) %d %s, want %q", test.input, scope, ok, rec.Code, rec.Body, test.scope)
		}
	}
}

func TestOperatorConfigurationQueryScopes(t *testing.T) {
	for _, test := range []struct{ query, scope string }{
		{"", models.XiaoxiaoCatalogScope},
		{"?channel_scope=channel%3Axiaoxiao", models.XiaoxiaoCatalogScope},
		{"?channel_scope=channel%3Aaicost", models.AICostCatalogScope},
		{"?channel_scope=", ""},
		{"?channel_scope=%", ""},
		{"?channel_scope=channel:aicost&channel_scope=channel:xiaoxiao", ""},
		{"?channel_scope=primary-token", ""},
	} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest("GET", "/api/v1/admin/upstream/models/offerings"+test.query, nil)
		scope, ok := queryOperatorConfigurationScope(ctx)
		if scope != test.scope || ok != (test.scope != "") || !ok && rec.Code != 422 {
			t.Errorf("scope query %q: got %q (%t) %d, want %q", test.query, scope, ok, rec.Code, test.scope)
		}
	}
}

func TestActivationBlockerKeepsOperatorSafeReason(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	catalogError(ctx, fmt.Errorf("internal operation: %w", &models.ActivationBlocker{Reason: "还没有接入源视频上传。"}))
	body := recorder.Body.String()
	if recorder.Code != 409 || !strings.Contains(body, `"code":"MODEL_EXECUTION_UNAVAILABLE"`) ||
		!strings.Contains(body, "还没有接入源视频上传。") || strings.Contains(body, "internal operation") {
		t.Fatalf("activation conflict status=%d body=%s", recorder.Code, body)
	}
}

func TestCatalogSyncIsOperatorOnly(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	poolCfg, err := pgxpool.ParseConfig("postgres://localhost:5432/unused")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), poolCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	// A missing client still protects the route, but never contacts upstream.
	registerCatalogRoutes(router, &auth.Service{}, models.NewCatalogStore(pool), nil, false, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/admin/upstream/models/sync", nil))
	if rec.Code != 401 {
		t.Fatalf("unconfigured sync must still require operator session: %d", rec.Code)
	}
	client, err := xiaoxiao.NewClient("test-only-token")
	if err != nil {
		t.Fatal(err)
	}
	protected := gin.New()
	registerCatalogRoutes(protected, &auth.Service{}, models.NewCatalogStore(pool), client, false, modeltemplate.New(pool))
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/v1/admin/upstream/models"},
		{"GET", "/api/v1/admin/upstream/models/visibility"},
		{"GET", "/api/v1/admin/upstream/models/changes"},
		{"POST", "/api/v1/admin/upstream/models/changes/change/acknowledge"},
		{"POST", "/api/v1/admin/upstream/models/configurations"},
		{"GET", "/api/v1/admin/upstream/models/offerings"},
		{"PATCH", "/api/v1/admin/upstream/models/offerings/model"},
		{"DELETE", "/api/v1/admin/upstream/models/offerings/model"},
		{"PUT", "/api/v1/admin/upstream/models/offerings/model/public-description"},
		{"POST", "/api/v1/admin/upstream/models/sync"},
	} {
		method, path := route.method, route.path
		rec = httptest.NewRecorder()
		protected.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		if rec.Code != 401 {
			t.Fatalf("%s %s without operator session: %d", method, path, rec.Code)
		}
	}
}

func TestModelImportStopDoesNotStopOtherRouterHandlers(t *testing.T) {
	router := gin.New()
	router.POST("/sync", rejectModelImport, func(c *gin.Context) { t.Fatal("import still reached"); c.Status(200) })
	router.POST("/manual", func(c *gin.Context) { c.Status(204) })
	for _, x := range []struct {
		path   string
		status int
	}{{"/sync", 503}, {"/manual", 204}} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", x.path, nil))
		if rec.Code != x.status || x.path == "/sync" && !strings.Contains(rec.Body.String(), "MODEL_IMPORT_DISABLED") {
			t.Fatalf("%s: %d %s", x.path, rec.Code, rec.Body.String())
		}
	}
}

func TestXiaoxiaoOnlyCatalogDoesNotRegisterRetiredImportRoutes(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://localhost:5432/unused")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	router := NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil }, &auth.Service{},
		BusinessServices{Catalog: models.NewCatalogStore(pool), PublicModels: models.NewPublicStore(pool)})
	const root = "/api/v1/admin"
	for _, route := range []struct {
		method, path string
		status       int
	}{
		{"POST", "/upstream/models/offerings", 404}, {"POST", "/upstream/models/offerings/operator-declared", 404},
		{"GET", "/upstream/models/price-drafts/model", 404}, {"PUT", "/upstream/models/price-drafts/model", 404},
		{"GET", "/upstream/models/markup", 404}, {"PUT", "/upstream/models/markup", 404},
		{"GET", "/upstream/models/snapshots/snapshot/request-associations", 404},
		{"GET", "/upstream/models/snapshots/snapshot", 404},
		{"GET", "/model-reviews/gaps", 404}, {"GET", "/model-reviews/pending-snapshots", 404},
		{"GET", "/model-reviews/offerings/model/preflight", 404}, {"POST", "/model-reviews/offerings/model/tests", 404},
		{"POST", "/model-reviews/offerings/model/draft-probe", 404},
		{"GET", "/upstream/channels", 401}, {"POST", "/upstream/models/sync", 401},
		{"GET", "/upstream/models/offerings", 401}, {"GET", "/upstream/models/snapshots/snapshot/price-evidence", 404},
		{"GET", "/upstream/models/model/price-follow", 404}, {"PUT", "/upstream/models/model/price-follow", 404},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(route.method, root+route.path, nil))
		if rec.Code != route.status {
			t.Errorf("%s %s: got %d, want %d", route.method, route.path, rec.Code, route.status)
		}
	}
}

func TestCatalogAcceptsOnlyTheXiaoxiaoExit(t *testing.T) {
	client, err := xiaoxiao.NewClient("test-only-token")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query  string
		client upstream.Catalog
		status int
	}{
		{"", client, 204}, {"?exit=xiaoxiao", client, 204},
		{"?exit=aicost", client, 422}, {"?exit=text", client, 422}, {"?exit=", client, 422},
		{"?exit=xiaoxiao&exit=xiaoxiao", client, 422}, {"?exit=xiaoxiao", nil, 503},
	} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest("GET", "/visibility"+tc.query, nil)
		if requireXiaoxiaoCatalogClient(ctx, tc.client) {
			rec.WriteHeader(204)
		}
		if rec.Code != tc.status {
			t.Errorf("query %q: got %d, want %d", tc.query, rec.Code, tc.status)
		}
	}
}

func TestBusinessReadinessRequiresXiaoxiaoCatalog(t *testing.T) {
	client, err := xiaoxiao.NewClient("test-only-token")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		client *xiaoxiao.Client
		status int
		body   string
	}{
		{nil, 503, `"dependency":"xiaoxiao"`},
		{client, 200, `"status":"ready"`},
	} {
		router := NewBusinessRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil }, nil, BusinessServices{XiaoxiaoCatalog: tc.client})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.body) {
			t.Fatalf("wrong readiness: %d %s", rec.Code, rec.Body.String())
		}
	}
}
