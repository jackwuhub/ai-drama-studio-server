package httpapi

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/testdb"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestUserCatalogListsPublishedWithoutRunnablePricePostgres(t *testing.T) {
	dsn := os.Getenv("USER_CATALOG_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set USER_CATALOG_TEST_DATABASE_URL to a disposable migrated database")
	}
	if err := testdb.Validate(dsn); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	const operator = "91000000-0000-4000-8000-000000000001"
	const user = "91000000-0000-4000-8000-000000000002"
	const receipt = "91000000-0000-4000-8000-000000000003"
	const offering = "91000000-0000-4000-8000-000000000004"
	const missingName = "91000000-0000-4000-8000-000000000005"
	exec(`INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES ($1,'catalog_operator','catalog_operator','fixture') ON CONFLICT DO NOTHING`, operator)
	exec(`INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES ($1,'catalog_user','catalog_user','fixture') ON CONFLICT DO NOTHING`, user)
	exec(`INSERT INTO public.model_source_receipts(id,source_scope,fetch_status,fetched_at) VALUES ($1,'channel:xiaoxiao','succeeded',clock_timestamp()) ON CONFLICT DO NOTHING`, receipt)
	exec(`INSERT INTO public.model_offerings(id,upstream_snapshot_id,upstream_model_id,display_name,capability,created_by,updated_by,channel_scope)
		VALUES ($1,$2,'happywan-seconds','HappyWan Seconds','video_generation',$3,$3,'channel:xiaoxiao'),
		       ($4,$2,'video-unnamed-fixture','No call name','video_generation',$3,$3,'channel:xiaoxiao') ON CONFLICT DO NOTHING`, offering, receipt, operator, missingName)
	exec(`INSERT INTO public.model_current_configurations(offering_id,updated_by) VALUES ($1,$2) ON CONFLICT DO NOTHING`, offering, operator)
	exec(`INSERT INTO public.xiaoxiao_offering_price_policies(offering_id,mode,markup_percent,authorized_by,status,reason)
		VALUES ($1,'follow',10,$2,'waiting','price_unconfirmed') ON CONFLICT DO NOTHING`, offering, operator)
	exec(`UPDATE public.model_offerings SET status='published',published_at=clock_timestamp() WHERE id IN ($1,$2)`, offering, missingName)
	at := time.Now().Add(-time.Second).Truncate(time.Microsecond)
	exec(`INSERT INTO public.aicost_catalog_sync_state(source_scope,observed_at,outcome) VALUES ('channel:xiaoxiao',$1,'accepted')
		ON CONFLICT (source_scope) DO UPDATE SET observed_at=EXCLUDED.observed_at,outcome=EXCLUDED.outcome`, at)
	const evidence = `{"happywan-seconds":{"state":"unconfirmed","raw_price":"supplier-cost fixture","catalog_rates":[{"tier":"480p","dimension":"generation","unit":"per_second","rate":"0.2"},{"tier":"720p","dimension":"generation","unit":"per_second","rate":"0.9"},{"tier":"480p","dimension":"reference_video","unit":"per_second","rate":"0.05"}]}}`
	exec(`INSERT INTO public.xiaoxiao_catalog_price_observation(singleton,sequence_no,snapshot_id,observed_at,evidence) VALUES (true,1,$1,$2,$3)
		ON CONFLICT (singleton) DO UPDATE SET snapshot_id=EXCLUDED.snapshot_id,observed_at=EXCLUDED.observed_at,evidence=EXCLUDED.evidence`, receipt, at, evidence)
	keys := apikey.New(pool)
	key, err := keys.Create(ctx, user, apikey.CreateInput{Alias: "catalog fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer exec(`DELETE FROM public.api_keys WHERE id=$1`, key.ID)
	catalog := models.NewPublicStore(pool).XiaoxiaoOnly()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterPublicModelRoutes(router.Group("/api/v1", func(c *gin.Context) { c.Set(principalKey, auth.Principal{ID: user, Domain: auth.User}) }), catalog)
	RegisterKeyModelRoutes(router, keys, catalog)
	get := func(path string, status int) string {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil).WithContext(ctx)
		if strings.HasPrefix(path, "/v1/") {
			req.Header.Set("Authorization", "Bearer "+key.Secret)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s: got HTTP %d, want %d (%s)", path, rec.Code, status, rec.Body.String())
		}
		return rec.Body.String()
	}
	assertListing := func(body string, price bool) {
		t.Helper()
		if !strings.Contains(body, `"id":"happywan-seconds"`) || !strings.Contains(body, `"callable":false`) || !strings.Contains(body, `"api":[]`) ||
			strings.Contains(body, `"starting_points":"0.22"`) != price || strings.Contains(body, "supplier-cost fixture") {
			t.Fatal(body)
		}
	}
	assertListing(get("/api/v1/models?capability=video_generation", 200), true)
	assertListing(get("/api/v1/models/happywan-seconds", 200), true)
	if body := get("/api/v1/models/directory:"+missingName, 200); !strings.Contains(body, `"callable":false`) {
		t.Fatal(body)
	}
	get("/v1/models/happywan-seconds", 404)
	if body := get("/v1/models", 200); strings.Contains(body, "happywan-seconds") || strings.Contains(body, "starting_points") {
		t.Fatal(body)
	}
	exec(`UPDATE public.aicost_catalog_sync_state SET outcome='sync_failed' WHERE source_scope='channel:xiaoxiao'`)
	assertListing(get("/api/v1/models/happywan-seconds", 200), false)
	exec(`UPDATE public.model_offerings SET status='unpublished' WHERE id=$1`, offering)
	get("/api/v1/models/happywan-seconds", 404)
	if body := get("/api/v1/models?capability=video_generation", 200); strings.Contains(body, "happywan-seconds") {
		t.Fatal(body)
	}
}
