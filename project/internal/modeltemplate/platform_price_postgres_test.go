package modeltemplate

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Requires a freshly created, disposable local studio_platform_verify database.
func TestPlatformPercentageCreationLocal(t *testing.T) {
	dsn := os.Getenv("PLATFORM_DIRECTORY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable local verification database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var host, db string
	if err := pool.QueryRow(ctx, `SELECT host(inet_server_addr()),current_database()`).Scan(&host, &db); err != nil || host != "127.0.0.1" || db != "studio_platform_verify" {
		t.Fatal("requires disposable local studio_platform_verify")
	}
	const operator = "95000000-0000-4000-8000-000000000001"
	if _, err := pool.Exec(ctx, `INSERT INTO public.operators(id,account,account_normalized,password_hash)
        VALUES ($1,'operatorfixture','operatorfixture','test')`, operator); err != nil {
		t.Fatal(err)
	}
	percent := "10"
	input := CreateOperatorModelInput{ModelID: "platform-percentage-test", RequestProtocol: "openai_videos",
		PriceMode: "follow", MarkupPercent: &percent, PricingRule: &pricing.Rule{Unit: pricing.Second, PerSecond: "12"},
		Template: Template{SchemaVersion: 1, PlatformOwned: true, Capabilities: []Capability{{ID: "video_generation",
			Label: "视频生成", Adapter: "aicost_video", Parameters: []Field{
				{Name: "prompt", Label: "提示词", Type: "text", Required: true},
			}}}}}
	created, err := New(pool).CreateOperatorModel(ctx, models.NewCatalogStore(pool), operator, models.XiaoxiaoCatalogScope, input)
	if err != nil {
		t.Fatal(err)
	}
	if created.View.ReferenceRule == nil || created.View.ReferenceRule.PerSecond != "12" ||
		created.View.PricingRule == nil || created.View.PricingRule.PerSecond != "13.2" || created.View.MarkupPercent != "10" {
		t.Fatalf("unexpected price: %+v", created.View)
	}
	var source models.PriceSource
	if json.Unmarshal(created.Configuration.UpstreamReference, &source) != nil ||
		source.BillingMode != models.BillingXiaoxiaoStatement || source.XiaoxiaoStatementMarkup != "10" {
		t.Fatalf("statement percentage missing: %+v", source)
	}
}
