package httpapi

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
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
	RegisterCatalogRoutes(router, &auth.Service{}, nil, models.NewCatalogStore(pool), nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/admin/upstream/models/sync", nil))
	if rec.Code != 401 {
		t.Fatalf("unconfigured sync must still require operator session: %d", rec.Code)
	}
	t.Setenv("AICOST_TEST_TOKEN", "test-only-token")
	client, err := aicost.NewFromEnv("AICOST_TEST_TOKEN")
	if err != nil {
		t.Fatal(err)
	}
	protected := gin.New()
	RegisterCatalogRoutes(protected, &auth.Service{}, client, models.NewCatalogStore(pool), nil)
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/v1/admin/upstream/models"},
		{"GET", "/api/v1/admin/upstream/models/visibility"},
		{"GET", "/api/v1/admin/upstream/models/changes"},
		{"POST", "/api/v1/admin/upstream/models/changes/change/acknowledge"},
		{"GET", "/api/v1/admin/upstream/models/snapshots/snapshot"},
		{"GET", "/api/v1/admin/upstream/models/price-drafts/model"},
		{"PUT", "/api/v1/admin/upstream/models/price-drafts/model"},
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
