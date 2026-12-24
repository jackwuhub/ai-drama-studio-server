package httpapi

import (
	"ai-drama-studio-server/internal/apikey"
	mt "ai-drama-studio-server/internal/modeltemplate"
	"context"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPublishedModelDiscoveryPG(t *testing.T) {
	dir := os.Getenv("MODEL_CURRENT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("requires disposable PGlite harness")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-current-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("invalid disposable socket")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("postgres://postgres@localhost/postgres?sslmode=disable&pool_max_conns=1")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host = dir
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var marker bool
	if err = pool.QueryRow(ctx, "SELECT true FROM model_current_test_marker").Scan(&marker); err != nil || !marker {
		t.Fatal("invalid fixture")
	}
	const operator = "95000000-0000-4000-8000-000000000001"
	catalog := models.NewCatalogStore(pool).WithUpstreamVisibility(func(context.Context, string, string) error { return nil })
	svc := mt.New(pool).PlatformOnly()
	const raw = `{"currency":"CNY","count":1,"data":[{"id":"gpt-image-2.6","category":"image","endpoint":"/v1/images/generations · /v1/images/edits","billing_mode":"per_request","pricing_cny":"¥0.00439/次","parameters":{"model":"gpt-image-2.6","prompt":"必填","n":"1","response_format":"url","size":"1024x1024"}}]}`
	snapshot, err := models.ImportXiaoxiaoSnapshot([]byte(raw), models.XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snapshotID, err := catalog.SaveSnapshot(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err = catalog.ApplyXiaoxiaoCatalogPrices(ctx, snapshotID, snapshot, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	markup := "0"
	input := mt.CreateOperatorModelInput{ModelID: "gpt-image-2.6", RequestProtocol: "openai_images", SnapshotID: snapshotID, MarkupPercent: &markup,
		Template: mt.Template{SchemaVersion: 1, ModelID: "gpt-image-2.6", Capabilities: []mt.Capability{{ID: "image_generation", Label: "图片生成", Adapter: "openai_image", Parameters: []mt.Field{{Name: "prompt", Type: "text", Label: "提示词"}}}}}}
	created, err := svc.CreateOperatorModel(ctx, catalog, operator, models.XiaoxiaoCatalogScope, input)
	if err != nil {
		t.Fatal(err)
	}
	public := models.NewPublicStore(pool)
	contains := func() bool {
		items, err := public.ListPublic(ctx, "", nil, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.OfferingID == created.View.OfferingID {
				return true
			}
		}
		return false
	}
	if contains() {
		t.Fatal("draft exposed")
	}
	if err = catalog.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, true); err != nil {
		t.Fatal(err)
	}
	if !contains() {
		t.Fatal("published model missing")
	}
	const user = "95000000-0000-4000-8000-000000000008"
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,account,account_normalized,password_hash) VALUES ($1,'discovery','discovery','fixture')`, user); err != nil {
		t.Fatal(err)
	}
	keys := apikey.New(pool)
	issued, err := keys.Create(ctx, user, apikey.CreateInput{Alias: "discovery", AllowedOfferingIDs: []string{created.View.OfferingID}, PointsLimit: "100"})
	if err != nil {
		t.Fatal(err)
	}
	var callName string
	if err := pool.QueryRow(ctx, `SELECT call_name FROM model_public_call_names WHERE offering_id=$1 AND is_primary`, created.View.OfferingID).Scan(&callName); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	RegisterKeyModelRoutes(router, keys, public)
	check := func(want bool) {
		t.Helper()
		for _, path := range []string{"/v1/models", "/v1/models/" + callName} {
			req := httptest.NewRequest("GET", path, nil).WithContext(ctx)
			req.Header.Set("Authorization", "Bearer "+issued.Secret)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if path == "/v1/models" {
				if res.Code != 200 || strings.Contains(res.Body.String(), `"id":"`+callName+`"`) != want {
					t.Fatalf("list status=%d want=%v", res.Code, want)
				}
			} else {
				expected := 404
				if want {
					expected = 200
				}
				if res.Code != expected {
					t.Fatalf("detail status=%d want=%d", res.Code, expected)
				}
			}
		}
	}
	check(true)
	if err = catalog.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, false); err != nil {
		t.Fatal(err)
	}
	if contains() {
		t.Fatal("unpublished model exposed")
	}
	check(false)
	if err = catalog.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, true); err != nil {
		t.Fatal(err)
	}
	check(true)
}
