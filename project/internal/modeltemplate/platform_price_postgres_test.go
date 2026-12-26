package modeltemplate

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPlatformFixedPriceCreationLocal(t *testing.T) {
	dsn := os.Getenv("PLATFORM_DIRECTORY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable local verification database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var host, db, operator string
	if err := pool.QueryRow(ctx, `SELECT host(inet_server_addr()),current_database()`).Scan(&host, &db); err != nil || host != "127.0.0.1" || db != "studio_platform_verify" {
		t.Fatal("requires disposable local studio_platform_verify")
	}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM public.operators WHERE status='active' LIMIT 1`).Scan(&operator); err != nil {
		t.Fatal(err)
	}
	store := models.NewCatalogStore(pool)
	id := fmt.Sprintf("platform-price-test-%d", time.Now().UnixNano())
	input := CreateOperatorModelInput{ModelID: id, RequestProtocol: "openai_images",
		PriceMode: "fixed", PricingRule: &pricing.Rule{Unit: pricing.Request, PerRequest: "2.5"},
		Template: Template{SchemaVersion: 1, PlatformOwned: true, Capabilities: []Capability{{ID: "image_generation",
			Label: "图片生成", Adapter: "openai_image", Parameters: []Field{{Name: "prompt", Label: "提示词", Type: "text", Required: true}}}}}}
	created, err := New(pool).CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, input)
	if err != nil {
		t.Fatal(err)
	}
	if created.View.PricingRule == nil || created.View.PricingRule.PerRequest != "2.5" || !created.View.PublicationReady {
		t.Fatalf("unexpected created price: %+v", created.View)
	}
	input.ModelID = id + "-text"
	input.RequestProtocol = "openai_chat"
	input.Template.Capabilities = []Capability{{ID: "text_chat", Label: "对话", Adapter: "openai_chat",
		Parameters: []Field{{Name: "prompt", Label: "提示词", Type: "text", Required: true}}}}
	created, err = New(pool).CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, input)
	if err != nil {
		t.Fatal(err)
	}
	if created.View.PricingRule == nil || created.View.PricingRule.Unit != pricing.Request || !created.View.PublicationReady {
		t.Fatalf("unexpected text price: %+v", created.View)
	}
	percent := "17"
	input.ModelID = id + "-statement"
	input.PriceMode, input.MarkupPercent = "follow", &percent
	created, err = New(pool).CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, input)
	if err != nil {
		t.Fatal(err)
	}
	if created.View.XiaoxiaoPricePolicy == nil || created.View.XiaoxiaoPricePolicy.Mode != "follow" ||
		created.View.XiaoxiaoPricePolicy.MarkupPercent != percent || !created.View.PublicationReady {
		t.Fatalf("unexpected statement policy: %+v", created.View)
	}
	input.ModelID = id + "-reference"
	input.PricingRule = &pricing.Rule{Unit: pricing.Token, Per1000000Input: "1", Per1000000Output: "2"}
	created, err = New(pool).CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, input)
	if err != nil || created.View.ReferenceRule == nil || created.View.ReferenceRule.Per1000000Input != "1" ||
		created.View.PricingRule == nil || created.View.PricingRule.Per1000000Input != "1.17" || !created.View.PublicationReady {
		t.Fatalf("manual reference pricing: %+v (%v)", created.View, err)
	}
	input.ModelID, input.RequestProtocol, input.PriceMode, input.MarkupPercent = id+"-image", "openai_images", "fixed", nil
	input.Template.Capabilities = []Capability{{ID: "image_generation", Label: "图片生成", Adapter: "openai_image",
		Parameters: []Field{{Name: "prompt", Label: "提示词", Type: "text", Required: true},
			{Name: "count", Label: "输出张数", Type: "integer"}}}}
	input.PricingRule = &pricing.Rule{Unit: pricing.Image, PerImage: "2", MediaPrices: &pricing.MediaPrices{
		Fields: []string{"resolution"}, Rows: []pricing.MediaPriceRow{{Values: map[string]string{"resolution": "1K"}, Rate: "2"}}}}
	input.Template.Capabilities[0].Parameters = append(input.Template.Capabilities[0].Parameters,
		Field{Name: "resolution", Label: "分辨率", Type: "enum", Options: []string{"1K"}})
	created, err = New(pool).CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, input)
	if err != nil || created.View.PricingRule == nil || created.View.PricingRule.Unit != pricing.Image || !created.View.PublicationReady {
		t.Fatalf("image price schedule: %+v (%v)", created.View, err)
	}
	input.ModelID, input.PriceMode, input.MarkupPercent, input.PricingRule = id+"-draft", "", nil, nil
	input.RequestProtocol = "openai_chat"
	input.Template.Capabilities = []Capability{{ID: "text_chat", Label: "对话", Adapter: "openai_chat",
		Parameters: []Field{{Name: "prompt", Label: "提示词", Type: "text", Required: true}}}}
	created, err = New(pool).CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, input)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := New(pool).UpdateOperatorModel(ctx, operator, created.View.OfferingID, UpdateOperatorModelInput{
		ExpectedRevision: created.View.Revision, ExpectedConfigToken: created.View.ConfigToken, ExpectedStatus: created.View.Status,
		Template: created.View.Template, PriceMode: "fixed", PricingRule: &pricing.Rule{Unit: pricing.Request, PerRequest: "3"}})
	if err != nil || updated.PricingRule == nil || updated.PricingRule.PerRequest != "3" || !updated.PublicationReady {
		t.Fatalf("unpriced draft price: %+v (%v)", updated, err)
	}
}
