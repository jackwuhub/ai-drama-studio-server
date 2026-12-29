package modeltemplate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Only the disposable in-memory PGlite socket is accepted; production database
// environment variables do not choose the host or credentials.
func operatorModelConfigurationFixture(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	dir := os.Getenv("MODEL_CURRENT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("run scripts/check-model-current-configuration.mjs")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-current-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("expected a private disposable socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	config, err := pgxpool.ParseConfig("postgres://postgres@localhost/postgres?sslmode=disable&pool_max_conns=1")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Host = dir
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var marker bool
	if err := pool.QueryRow(ctx, `SELECT true FROM model_current_test_marker`).Scan(&marker); err != nil || !marker {
		t.Fatalf("not the isolated database: %v", err)
	}
	return ctx, pool
}

func fixtureOperatorImageTemplate(model string) Template {
	return Template{SchemaVersion: 1, ModelID: model, Capabilities: []Capability{{ID: "image_generation", Label: "图片生成", Adapter: "openai_image",
		Parameters: []Field{{Name: "prompt", Type: "text", Label: "提示词"}}}}}
}

func TestAICostOperatorModelConfigurationPG(t *testing.T) {
	ctx, pool := operatorModelConfigurationFixture(t)
	const operator = "95000000-0000-4000-8000-000000000001"
	t.Run("AICost platform-only lifecycle", func(t *testing.T) {
		const upstreamID = "stage-three-same-model"
		local := New(pool).XiaoxiaoOnly()
		reference := pricing.Rule{Unit: pricing.Request, PerRequest: "2"}
		markup := "25"
		template := fixtureOperatorImageTemplate(upstreamID)
		template.PlatformOwned = true
		template.ChannelMapping = &channelmap.Config{Version: 1, Request: map[string]string{"prompt": "text"}, Submit: map[string]string{"image_url": "/result/image"}}
		// Any accidental live verification is a test failure, even during publish.
		catalog := models.NewCatalogStore(pool).WithUpstreamVisibility(func(context.Context, string, string) error {
			t.Error("platform save or publish requested upstream visibility")
			return errors.New("offline fixture")
		})
		input := CreateOperatorModelInput{ModelID: upstreamID, RequestProtocol: "openai_images", PriceMode: models.AICostPlatformManualPrice,
			PricingRule: &reference, MarkupPercent: &markup, Template: template}
		invalid := input
		invalid.MarkupPercent = nil
		if _, err := local.CreateOperatorModel(ctx, catalog, operator, models.AICostCatalogScope, invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("missing markup: %v", err)
		}
		invalid = input
		invalid.SnapshotID = operator
		if _, err := local.CreateOperatorModel(ctx, catalog, operator, models.AICostCatalogScope, invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("supplier snapshot accepted: %v", err)
		}
		created, err := local.CreateOperatorModel(ctx, catalog, operator, models.AICostCatalogScope, input)
		view := created.View
		if err != nil || view.ChannelScope != models.AICostCatalogScope || view.Status != "unpublished" || !view.PublicationReady ||
			view.ReferenceRule == nil || view.ReferenceRule.PerRequest != "2" || view.PricingRule == nil || view.PricingRule.PerRequest != "2.5" {
			t.Fatalf("create scoped AICost model: %+v (%v)", view, err)
		}
		var source models.PriceSource
		if json.Unmarshal(created.Configuration.UpstreamReference, &source) != nil || source.Provider != "aicost" || source.Group != "" ||
			source.PriceMultiplier != "" || source.CatalogVersion != "platform-owned-v1" || source.PlatformMarkupPercent != "25" ||
			created.Configuration.VerifiedChannelScope != models.AICostCatalogScope {
			t.Fatalf("wrong frozen source metadata for fixture: %+v", source)
		}
		// Even an unrelated supplier snapshot with a conflicting tariff under
		// this exact scope cannot overwrite or drive a locally configured model.
		snapshot, err := models.ImportAICostSnapshot([]byte(`{"success":true,"data":{"catalog_version":"new-vendor-price","models":[{"model_name":"stage-three-same-model","model_price":999}]}}`), models.AICostCatalogScope, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.SaveSnapshot(ctx, snapshot); err != nil {
			t.Fatal(err)
		}
		xx := input
		xx.PriceMode = "follow"
		xx.Template.ChannelMapping = nil
		xxCreated, err := local.CreateOperatorModel(ctx, catalog, operator, models.XiaoxiaoCatalogScope, xx)
		if err != nil || xxCreated.View.OfferingID == view.OfferingID {
			t.Fatalf("same name across channels: %+v (%v)", xxCreated.View, err)
		}
		if _, err := local.ReadOperatorModel(ctx, view.OfferingID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unscoped read leaked AICost: %v", err)
		}
		if _, err := local.ReadOperatorModelForScope(ctx, xxCreated.View.OfferingID, models.AICostCatalogScope); !errors.Is(err, ErrNotFound) {
			t.Fatalf("AICost scoped read found Xiaoxiao: %v", err)
		}
		if err := catalog.SetOperatorAICostOfferingEnabled(ctx, operator, xxCreated.View.OfferingID, true); !errors.Is(err, models.ErrCatalogNotFound) {
			t.Fatalf("AICost publish touched Xiaoxiao: %v", err)
		}
		if err := catalog.SetOperatorXiaoxiaoOfferingEnabled(ctx, operator, view.OfferingID, true); !errors.Is(err, models.ErrCatalogNotFound) {
			t.Fatalf("Xiaoxiao publish touched AICost: %v", err)
		}
		items, err := catalog.ListOperatorAICostOfferings(ctx, operator, time.Now())
		if err != nil || len(items) != 1 || items[0].OfferingID != view.OfferingID || items[0].CallName == "" || !items[0].CanPublish || items[0].Available {
			t.Fatalf("scoped operator list: %+v (%v)", items, err)
		}
		if err := catalog.SetOperatorAICostOfferingEnabled(ctx, operator, view.OfferingID, true); err != nil {
			t.Fatalf("publish without live connectivity: %v", err)
		}
		read, err := local.ReadOperatorModelForScope(ctx, view.OfferingID, models.AICostCatalogScope)
		if err != nil || read.Status != "published" || read.ConfigToken != view.ConfigToken || read.PricingRule == nil || read.PricingRule.PerRequest != "2.5" ||
			read.Template.ChannelMapping == nil || read.Template.ChannelMapping.Request["prompt"] != "text" {
			t.Fatalf("read published configuration: %+v (%v)", read, err)
		}
		mapped, err := read.Template.ChannelMapping.RequestBody([]byte(`{"model":"stage-three-same-model","prompt":"fixture"}`))
		if err != nil || string(mapped) != `{"model":"stage-three-same-model","text":"fixture"}` {
			t.Fatalf("saved field mapping: %s (%v)", mapped, err)
		}
		edit := UpdateOperatorModelInput{ExpectedStatus: read.Status, ExpectedRevision: read.Revision, ExpectedConfigToken: read.ConfigToken, Template: read.Template}
		edit.Template.ChannelMapping = &channelmap.Config{Version: 1, Request: map[string]string{"prompt": "instruction"}}
		edited, err := local.UpdateOperatorModelForScope(ctx, operator, read.OfferingID, models.AICostCatalogScope, edit)
		if err != nil || edited.Revision != read.Revision+1 || edited.PricingRule == nil || edited.PricingRule.PerRequest != "2.5" || edited.Template.ChannelMapping.Request["prompt"] != "instruction" {
			t.Fatalf("mapping-only edit changed price or lost mapping: %+v (%v)", edited, err)
		}
		if _, err := local.UpdateOperatorModelForScope(ctx, operator, read.OfferingID, models.AICostCatalogScope, edit); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale edit: %v", err)
		}
		pub := models.NewPublicStore(pool)
		visible, err := pub.ListUserDirectory(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, model := range visible {
			if model.OfferingID == view.OfferingID {
				t.Fatal("operator publication enabled end-user visibility before runtime readiness")
			}
		}
		if _, err := pub.QuoteOptionsForAcceptedModel(ctx, models.AcceptedModel{OfferingID: view.OfferingID}); err == nil {
			t.Fatal("operator publication enabled end-user quotes before runtime readiness")
		}
		preview := models.WithAICostRuntime(ctx)
		now := time.Now()
		inactiveItems, err := catalog.ListOperatorAICostOfferings(ctx, operator, now)
		if err != nil || len(inactiveItems) != 1 || inactiveItems[0].Available || inactiveItems[0].PublishedCapability != nil {
			t.Fatalf("runtime-disabled offering must not display effective capabilities: %+v, %v", inactiveItems, err)
		}
		activeItems, err := catalog.ListOperatorAICostOfferings(preview, operator, now)
		if err != nil || len(activeItems) != 1 || !activeItems[0].Available || activeItems[0].PublishedCapability == nil {
			t.Fatalf("operator view missing effective public capabilities: %+v, %v", activeItems, err)
		}
		visible, err = pub.XiaoxiaoOnly().ListPublic(preview, "", nil, now)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, model := range visible {
			if model.OfferingID == view.OfferingID {
				want, _ := json.Marshal(model)
				got, _ := json.Marshal(activeItems[0].PublishedCapability)
				if string(got) != string(want) || len(activeItems[0].API) == 0 {
					t.Fatalf("operator and public capability projections differ: %s / %s", got, want)
				}
			}
			found = found || model.OfferingID == view.OfferingID
		}
		if !found {
			t.Fatal("explicit server runtime opt-in did not expose the valid published offering")
		}
		activation, err := models.ReadActivationByOffering(preview, pool, view.OfferingID, time.Now())
		if err != nil || activation.CredentialScope != models.AICostCatalogScope || activation.PriceSource.PlatformMarkupPercent != "25" {
			t.Fatalf("explicit runtime opt-in did not load saved activation: %+v (%v)", activation, err)
		}
		zero := "0"
		priceEdit := UpdateOperatorModelInput{ExpectedStatus: edited.Status, ExpectedRevision: edited.Revision, ExpectedConfigToken: edited.ConfigToken,
			Template: edited.Template, PricingRule: &reference, PriceMode: models.AICostPlatformManualPrice, MarkupPercent: &zero}
		repriced, err := local.UpdateOperatorModelForScope(ctx, operator, edited.OfferingID, models.AICostCatalogScope, priceEdit)
		if err != nil || repriced.PricingRule == nil || repriced.PricingRule.PerRequest != "2" || repriced.MarkupPercent != "0" ||
			repriced.Template.ChannelMapping == nil || repriced.Template.ChannelMapping.Request["prompt"] != "instruction" {
			t.Fatalf("zero-markup price edit changed mapping or lost price: %+v (%v)", repriced, err)
		}
		if err := catalog.RemoveOperatorAICostDraft(ctx, operator, view.OfferingID); !errors.Is(err, models.ErrModelDraftRemovalBlocked) {
			t.Fatalf("published removal: %v", err)
		}
		if err := catalog.SetOperatorAICostOfferingEnabled(ctx, operator, view.OfferingID, false); err != nil {
			t.Fatal(err)
		}
		if err := catalog.RemoveOperatorAICostDraft(ctx, operator, view.OfferingID); err != nil {
			t.Fatal(err)
		}
	})
}

func TestOperatorModelConfigurationPG(t *testing.T) {
	ctx, pool := operatorModelConfigurationFixture(t)
	var err error
	const operator = "95000000-0000-4000-8000-000000000001"
	const scope = "channel:disposable-first-save"
	store := models.NewCatalogStore(pool).WithUpstreamVisibility(func(context.Context, string, string) error { return nil })
	service := New(pool).PlatformOnly()
	manual := func(model string) *models.ManualAICostModel {
		return &models.ManualAICostModel{ModelID: model, Protocol: "openai_images", BillingGroup: "g", MarkupPercent: "0", UpstreamUSD: "1", BillingUnit: pricing.Request}
	}
	imageTemplate := fixtureOperatorImageTemplate
	const genericXiaoxiaoRows = `{"id":"A Model With Spaces","category":"unknown","endpoint":"/v1/undefined"},{"id":"A-Model-With-Spaces","category":"image","endpoint":"/v1/images/generations"},{"id":"中文 视频 2.0","category":"unknown"}`
	const pilotXiaoxiaoImage = `{"id":"gpt-image-2.6","category":"image","endpoint":"/v1/images/generations · /v1/images/edits","billing_mode":"per_request","pricing_cny":"¥0.00439/次","parameters":{"model":"gpt-image-2.6","prompt":"必填","n":"1","response_format":"url","size":"1024x1024"}}`
	const advertisedOnlyChat = `{"id":"reference-chat","category":"chat","endpoint":"/v1/chat/completions","billing_mode":"ratio","pricing_cny":"输入 ¥0.52/1M · 输出 ¥2.6/1M"}`
	t.Run("Xiaoxiao catalog drafts preserve exact name and constrain pricing", func(t *testing.T) {
		const upstreamID = "A Model With Spaces"
		raw := []byte(`{"currency":"CNY","count":3,"data":[` + genericXiaoxiaoRows + `]}`)
		snapshot, err := models.ImportXiaoxiaoSnapshot(raw, models.XiaoxiaoCatalogScope, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		snapshotID, err := store.SaveSnapshot(ctx, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		input := CreateOperatorModelInput{ModelID: upstreamID, RequestProtocol: "openai_images", SnapshotID: snapshotID, Template: imageTemplate("")}
		missing := input
		missing.ModelID = "not-in-catalog"
		manualDraft, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, missing)
		if err != nil || manualDraft.View.UpstreamModelID != missing.ModelID {
			t.Fatalf("operator-entered model must save without catalog match: %+v (%v)", manualDraft.View, err)
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, manualDraft.View.OfferingID, true); err != nil {
			t.Fatalf("unmatched model must publish without connectivity or price: %v", err)
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, manualDraft.View.OfferingID, false); err != nil {
			t.Fatalf("unmatched model must unpublish: %v", err)
		}
		items, err := store.ListOperatorXiaoxiaoOfferings(ctx, operator, time.Now())
		if err != nil {
			t.Fatalf("list unmatched model: %v", err)
		}
		found := false
		for _, item := range items {
			found = found || item.OfferingID == manualDraft.View.OfferingID && item.SourceSnapshotID == ""
		}
		if !found {
			t.Fatal("unmatched model missing from operator list")
		}
		created, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, input)
		if err != nil || created.View.UpstreamModelID != upstreamID || created.View.Status != "unpublished" ||
			created.View.RequestProtocol != "openai_images" || created.View.PricingRule != nil || !created.View.PublicationReady {
			t.Fatalf("unpriced unknown-category draft: %+v (%v)", created.View, err)
		}
		colliding := input
		colliding.ModelID = "A-Model-With-Spaces"
		second, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, colliding)
		if err != nil || second.View.OfferingID == created.View.OfferingID {
			t.Fatalf("distinct upstream model did not receive a separate offering: %+v (%v)", second.View, err)
		}
		unicodeInput := input
		unicodeInput.ModelID = "中文 视频 2.0"
		unicodeDraft, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, unicodeInput)
		if err != nil || unicodeDraft.View.UpstreamModelID != unicodeInput.ModelID {
			t.Fatalf("Unicode draft lost exact upstream identity: %+v (%v)", unicodeDraft.View, err)
		}
		for id, want := range map[string]string{created.View.OfferingID: "a-model-with-spaces", second.View.OfferingID: "a-model-with-spaces-backup-01", unicodeDraft.View.OfferingID: "中文-视频-2.0"} {
			var callName string
			if err := pool.QueryRow(ctx, `SELECT call_name FROM public.model_public_call_names WHERE offering_id=$1 AND is_primary`, id).Scan(&callName); err != nil || callName != want {
				t.Fatalf("public call name: %q want %q (%v)", callName, want, err)
			}
		}
		edit := UpdateOperatorModelInput{ExpectedRevision: created.View.Revision, ExpectedStatus: created.View.Status,
			ExpectedConfigToken: created.View.ConfigToken, Template: created.View.Template,
			PricingRule: &pricing.Rule{Unit: pricing.Second, PerSecond: "2.5"}}
		if _, err := service.UpdateOperatorModel(ctx, operator, created.View.OfferingID, edit); !errors.Is(err, models.ErrCatalogInput) {
			t.Fatalf("mismatched price dimension: %v", err)
		}
		edit.PricingRule = &pricing.Rule{Unit: pricing.Request, PerRequest: "2.5"}
		if _, err := service.UpdateOperatorModel(ctx, operator, created.View.OfferingID, edit); !errors.Is(err, models.ErrCatalogInput) {
			t.Fatalf("matched manual rule must still be rejected: %v", err)
		}
		edit.PricingRule = nil
		saved, err := service.UpdateOperatorModel(ctx, operator, created.View.OfferingID, edit)
		if err != nil || saved.PricingRule != nil || !saved.PublicationReady {
			t.Fatalf("unpriced draft without executable endpoint: %+v (%v)", saved, err)
		}
		policy, err := store.XiaoxiaoPricePolicy(ctx, operator, saved.OfferingID)
		if err != nil || policy.Mode != "fixed" || policy.CostReference != nil || !policy.CanSetMarkup || policy.CanApplyMarkup {
			t.Fatalf("generic fixed policy: %+v (%v)", policy, err)
		}
		markup := "10"
		priceEdit := models.XiaoxiaoPricePolicyInput{Mode: "follow", MarkupPercent: &markup, ExpectedRevision: saved.Revision, ExpectedConfigToken: saved.ConfigToken}
		policy, err = store.SetXiaoxiaoPricePolicy(ctx, operator, saved.OfferingID, priceEdit)
		if err != nil || policy.Mode != "follow" || policy.Status != "waiting" || policy.MarkupPercent != "10" ||
			policy.PricingRule != nil || policy.PinnedCostReference != nil || policy.Revision != saved.Revision+1 || policy.ConfigToken == saved.ConfigToken {
			t.Fatalf("missing observation must save only the percentage: %+v (%v)", policy, err)
		}
		if _, err := store.SetXiaoxiaoPricePolicy(ctx, operator, saved.OfferingID, priceEdit); !errors.Is(err, models.ErrCurrentConfigurationConflict) {
			t.Fatalf("pending markup must participate in revision CAS: %v", err)
		}
		var versions, audits int
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM price_versions WHERE offering_id=$1),
			(SELECT count(*) FROM audit_events WHERE resource_id=$1 AND action='model.xiaoxiao_price_policy_changed'
			 AND metadata->>'markup_percent'='10' AND metadata->>'status'='waiting')`, saved.OfferingID).Scan(&versions, &audits); err != nil || versions != 0 || audits != 1 {
			t.Fatalf("pending save should audit without writing prices: prices=%d audits=%d (%v)", versions, audits, err)
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, saved.OfferingID, true); err != nil {
			t.Fatalf("listing must be independent of an executable configuration: %v", err)
		}
	})
	t.Run("Xiaoxiao operator rates and pinning", func(t *testing.T) {
		const upstreamID = "gpt-image-2.6"
		raw := []byte(`{"currency":"CNY","count":5,"data":[` + genericXiaoxiaoRows + `,` + pilotXiaoxiaoImage + `,` + advertisedOnlyChat + `]}`)
		snapshot, err := models.ImportXiaoxiaoSnapshot(raw, models.XiaoxiaoCatalogScope, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		snapshotID, err := store.SaveSnapshot(ctx, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.ApplyXiaoxiaoCatalogPrices(ctx, snapshotID, snapshot, raw); err != nil {
			t.Fatal(err)
		}
		markup := "20"
		reference, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, CreateOperatorModelInput{
			ModelID: "reference-chat", RequestProtocol: "openai_chat", SnapshotID: snapshotID, MarkupPercent: &markup,
			Template: Template{SchemaVersion: 1, Capabilities: []Capability{{ID: "text_chat", Label: "对话", Adapter: "openai_chat"}}},
		})
		if err != nil || reference.View.PricingRule != nil || reference.View.MarkupPercent != "20" || !reference.View.PublicationReady ||
			reference.View.XiaoxiaoPricePolicy == nil || !reference.View.SupportsMarkupEdit || reference.View.XiaoxiaoPricePolicy.CanApplyMarkup ||
			reference.View.XiaoxiaoPricePolicy.AdvertisedBaseRule == nil || reference.View.XiaoxiaoPricePolicy.AdvertisedBaseRule.Per1000000Input != "0.52" ||
			reference.View.XiaoxiaoPricePolicy.CostReference != nil || reference.View.XiaoxiaoPricePolicy.Reason != "configuration_not_comparable" {
			t.Fatalf("advertised quote must not be an executable tariff: %+v (%v)", reference.View, err)
		}
		template := imageTemplate(upstreamID)
		created, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, CreateOperatorModelInput{
			ModelID: upstreamID, RequestProtocol: "openai_images", SnapshotID: snapshotID, Template: template,
		})
		if err != nil || created.View.PricingRule != nil || !created.View.SupportsMarkupEdit {
			t.Fatalf("expected saved unpriced draft: %+v (%v)", created.View, err)
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, true); err != nil {
			t.Fatalf("unpriced model should list: %v", err)
		}
		created.View.Status = "published"
		template.ModelID = created.View.OfferingID
		zero := "0"
		edit := UpdateOperatorModelInput{ExpectedRevision: created.View.Revision, ExpectedStatus: created.View.Status,
			ExpectedConfigToken: created.View.ConfigToken, Template: template, MarkupPercent: &zero}
		saved, err := service.UpdateOperatorModel(ctx, operator, created.View.OfferingID, edit)
		if err != nil || saved.PricingRule == nil || saved.PricingRule.PerRequest != "0.00439" || !saved.SupportsMarkupEdit || !saved.PublicationReady {
			t.Fatalf("expected zero-markup follow price: %+v (%v)", saved, err)
		}
		incompatibleTemplate := imageTemplate(saved.OfferingID)
		incompatibleTemplate.Capabilities[0].Parameters = append(incompatibleTemplate.Capabilities[0].Parameters,
			Field{Name: "size", Type: "enum", Label: "尺寸", Options: []string{"4000x4000"}})
		if _, err := service.UpdateOperatorModel(ctx, operator, saved.OfferingID, UpdateOperatorModelInput{
			ExpectedRevision: saved.Revision, ExpectedConfigToken: saved.ConfigToken, ExpectedStatus: saved.Status,
			Template: incompatibleTemplate,
		}); !errors.Is(err, models.ErrActivationConfiguration) {
			t.Fatalf("template-only edit weakened a compatible following draft: %v", err)
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, true); err != nil {
			t.Fatal(err)
		}
		active, err := models.ReadActivationByOffering(ctx, pool, created.View.OfferingID, time.Now())
		if err != nil || active.Price.Rule.PerRequest != "0.00439" || active.PriceSource.Provider != "xiaoxiao" ||
			active.PriceSource.BillingMode != models.BillingXiaoxiaoStatement || active.PriceSource.XiaoxiaoStatementMarkup != "0" || active.PriceSource.AICostBilling != nil {
			t.Fatalf("unexpected activation: %+v (%v)", active, err)
		}
		options, err := models.NewPublicStore(pool).QuoteOptionsForAcceptedModel(ctx, models.AcceptedModel{OfferingID: created.View.OfferingID})
		if err != nil || !options.StatementOnly || options.AllowedParameters["n"].Maximum != 1 {
			t.Fatalf("statement model lost input validation or advertised a firm quote: %+v (%v)", options, err)
		}
		const quoteBuyer = "95000000-0000-4000-8000-000000000075"
		if _, err := pool.Exec(ctx, `INSERT INTO users(id,account,account_normalized,password_hash)
			VALUES ($1,'statementquotebuyer','statementquotebuyer','test')`, quoteBuyer); err != nil {
			t.Fatal(err)
		}
		quote, err := models.NewPublicStore(pool).CreateActorQuoteForAcceptedModel(ctx, quoteBuyer, "",
			models.AcceptedModel{OfferingID: created.View.OfferingID, LegacyID: created.View.OfferingID}, json.RawMessage(`{"n":1,"size":"1024x1024"}`))
		if err != nil || !quote.Provisional || quote.MaxPoints != "" || quote.ReservePoints != "0.004390" || quote.ID == "" {
			t.Fatalf("public quote must be real but expose reserve, not max: %+v (%v)", quote, err)
		}
		for _, mutation := range []string{
			`pricing_rule || '{"per_second":"1"}'::jsonb,upstream_reference`,
			`pricing_rule,jsonb_set(upstream_reference,'{upstream_spec,model_name}','"Forged"')`,
			`pricing_rule,upstream_reference-'xiaoxiao_statement_markup_percent'`,
			`pricing_rule,jsonb_set(upstream_reference,'{xiaoxiao_statement_markup_percent}','"10000.000001"')`,
		} {
			_, err := pool.Exec(ctx, `INSERT INTO public.price_versions
				(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,retired_at,created_by)
				SELECT gen_random_uuid(),offering_id,version_no+1,billing_unit,`+mutation+`,currency_or_unit,clock_timestamp(),clock_timestamp()+interval '1 second',created_by
				FROM public.price_versions WHERE offering_id=$1 AND version_no=1`, saved.OfferingID)
			var pgerr *pgconn.PgError
			if !errors.As(err, &pgerr) || pgerr.Code != "23514" || !strings.Contains(pgerr.Message, "Xiaoxiao model price must match") {
				t.Fatalf("forged price did not hit provenance guard: %v", err)
			}
		}
		edit.ExpectedRevision, edit.ExpectedConfigToken, edit.ExpectedStatus = saved.Revision, saved.ConfigToken, "published"
		edit.Template.Capabilities[0].Parameters = append(edit.Template.Capabilities[0].Parameters, Field{Name: "size", Type: "enum", Label: "尺寸", Options: []string{"4000x4000"}})
		if _, err = service.UpdateOperatorModel(ctx, operator, created.View.OfferingID, edit); err == nil {
			t.Fatal("unexpected wider image size accepted on published model")
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, false); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("saved Gemini Omni markup remains a fixed video tariff after catalog sync", func(t *testing.T) {
		const model = "Gemini Omni 1.2 Flash"
		const row = `{"id":"Gemini Omni 1.2 Flash","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","currency":"CNY","pricing_cny":"¥0.4/次","billing_mode":"tiered_expr","description":"Gemini Omni 1.2 Flash 原生音视频生成线路（POST /v1/videos · 一口价 ¥0.4/次，自带同步音轨）。\n• 清晰度与时长：360P / 720P 支持 3–15 整数秒，1080P 支持 3–11 整数秒（默认 720P、5 秒）；画幅支持 16:9 / 9:16。\n• 支持模式：文生视频（0 图）、首帧图生（1 图）、首尾帧过渡（2 图，全清晰度上限 10 秒）与多图参考（最多 9 张 JPG/PNG/WebP，单张 ≤18MB）；不支持参考视频与参考音频。\n• 提示词与保障：提示词 1–25,000 字；一口价 ¥0.4/次，生成失败自动全额退额。"}`
		raw := []byte(`{"currency":"CNY","count":6,"data":[` + genericXiaoxiaoRows + `,` + pilotXiaoxiaoImage + `,` + advertisedOnlyChat + `,` + row + `]}`)
		snapshot, err := models.ImportXiaoxiaoSnapshot(raw, models.XiaoxiaoCatalogScope, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		snapshotID, err := store.SaveSnapshot(ctx, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		markup := "10"
		input := CreateOperatorModelInput{
			ModelID: model, RequestProtocol: "openai_videos", SnapshotID: snapshotID, MarkupPercent: &markup,
			Template: Template{SchemaVersion: 1, Capabilities: []Capability{{ID: "video_generation", Label: "视频生成", Adapter: "aicost_video",
				Parameters: []Field{{Name: "prompt", Type: "text", Label: "提示词", Required: true}}}}},
		}
		if _, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, input); err == nil {
			t.Fatal("markup without an explicit reference price must be rejected")
		}
		input.PriceMode = "follow"
		input.PricingRule = &pricing.Rule{Unit: pricing.Request, PerRequest: "0.4"}
		created, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, input)
		if err != nil || created.View.MarkupPercent != "10" || created.View.PricingRule == nil || created.View.PricingRule.PerRequest != "0.44" {
			t.Fatalf("save explicit video reference price and markup: %+v (%v)", created.View, err)
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, true); err != nil {
			t.Fatalf("explicit price must allow listing: %v", err)
		}
		if err := store.ApplyXiaoxiaoCatalogPrices(ctx, snapshotID, snapshot, raw); err != nil {
			t.Fatal(err)
		}
		offeringID := created.View.OfferingID
		saved, err := service.ReadOperatorModel(ctx, offeringID)
		if err != nil || saved.PricingRule == nil || saved.PricingRule.Unit != pricing.Request || saved.PricingRule.PerRequest != "0.44" ||
			saved.MarkupPercent != "10" || saved.Status != "published" || !saved.PublicationReady {
			t.Fatalf("saved markup must activate as a publishable single request price: %+v policy=%+v (%v)", saved, saved.XiaoxiaoPricePolicy, err)
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, offeringID, true); err != nil {
			t.Fatal(err)
		}
		active, err := models.ReadActivationByOffering(ctx, pool, offeringID, time.Now())
		if err != nil || active.Price.Rule.PerRequest != "0.44" || active.PriceSource.BillingMode != models.BillingXiaoxiaoStatement ||
			active.PriceSource.XiaoxiaoStatementMarkup != "10" || active.MaxPoints != "0.440000" {
			t.Fatalf("expected published fixed activation: %+v (%v)", active, err)
		}
		const buyer = "95000000-0000-4000-8000-000000000076"
		if _, err := pool.Exec(ctx, `INSERT INTO users(id,account,account_normalized,password_hash)
			VALUES ($1,'omnifixedquotebuyer','omnifixedquotebuyer','test')`, buyer); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("XIAOXIAO_NATIVE_PASSTHROUGH_TEST") == "1" && os.Getenv("XIAOXIAO_GENERATION_E2E") == "1" {
			if _, err := pool.Exec(ctx, `CREATE TABLE public.xiaoxiao_video_e2e_marker (offering_id uuid, user_id uuid)`); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO public.xiaoxiao_video_e2e_marker VALUES ($1,$2)`, offeringID, buyer); err != nil {
				t.Fatal(err)
			}
			return
		}
		accepted := models.AcceptedModel{OfferingID: offeringID, LegacyID: offeringID}
		for _, seconds := range []string{"5", "11"} {
			quote, err := models.NewPublicStore(pool).CreateActorQuoteForAcceptedModel(ctx, buyer, "", accepted,
				json.RawMessage(`{"seconds":`+seconds+`,"resolution":"1080p","aspect_ratio":"16:9"}`))
			if err != nil || !quote.Provisional || quote.QuotedPoints != "0.440000" || quote.ReservePoints != "0.440000" || quote.MaxPoints != "" || quote.ID == "" {
				t.Fatalf("duration %ss must still quote one request: %+v (%v)", seconds, quote, err)
			}
		}
		if _, err := models.NewPublicStore(pool).CreateActorQuoteForAcceptedModel(ctx, buyer, "", accepted,
			json.RawMessage(`{"seconds":12,"resolution":"1080p","aspect_ratio":"16:9"}`)); err == nil {
			t.Fatal("1080p quote must respect the catalog's 11-second ceiling")
		}
		if os.Getenv("XIAOXIAO_GENERATION_E2E") == "1" {
			// The end-to-end runner invokes only this subtest on the private
			// marker-guarded database. Keep the real publication for the next test binary.
			if _, err := pool.Exec(ctx, `CREATE TABLE public.xiaoxiao_video_e2e_marker (offering_id uuid, user_id uuid)`); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO public.xiaoxiao_video_e2e_marker VALUES ($1,$2)`, offeringID, buyer); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, offeringID, false); err != nil {
			t.Fatal(err)
		}
	})
	if os.Getenv("XIAOXIAO_GENERATION_E2E") == "1" {
		return // The isolated runner only needs the published Omni fixture.
	}
	t.Run("Xiaoxiao comparable markup saves and freezes history", func(t *testing.T) {
		const upstreamID = "h3-video"
		observedAt := time.Now().Add(time.Second).Truncate(time.Microsecond)
		observe := func(rate string, offset time.Duration) string {
			t.Helper()
			raw := []byte(`{"currency":"CNY","count":7,"data":[` + genericXiaoxiaoRows + `,` + pilotXiaoxiaoImage + `,` + advertisedOnlyChat + `,{"id":"Gemini Omni 1.2 Flash","category":"video"},{"id":"h3-video","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","billing_mode":"tiered_expr","pricing_cny":"` + rate + `","parameters":{"model":"h3-video","prompt":"必填","seconds":"最长 30 秒","resolution":"480p / 720p / 768p / 960p / 1080p"}}]}`)
			snapshot, err := models.ImportXiaoxiaoSnapshot(raw, models.XiaoxiaoCatalogScope, observedAt.Add(offset))
			if err != nil {
				t.Fatal(err)
			}
			id, err := store.SaveSnapshot(ctx, snapshot)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.ApplyXiaoxiaoCatalogPrices(ctx, id, snapshot, raw); err != nil {
				t.Fatal(err)
			}
			return id
		}
		id := observe("720p: ¥0.2/秒", 0)
		template := Template{SchemaVersion: 1, Capabilities: []Capability{{ID: "video_generation", Label: "视频生成", Adapter: "aicost_video",
			Parameters: []Field{{Name: "prompt", Type: "text", Label: "提示词"}}}}}
		percent := "25"
		create := CreateOperatorModelInput{ModelID: upstreamID, RequestProtocol: "openai_videos", SnapshotID: id, MarkupPercent: &percent, Template: template}
		pending, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, create)
		if err != nil || pending.View.PricingRule != nil || !pending.View.SupportsMarkupEdit || !pending.View.PublicationReady ||
			pending.View.MarkupPercent != "25" || pending.View.XiaoxiaoPricePolicy == nil || pending.View.XiaoxiaoPricePolicy.Status != "held" || pending.View.XiaoxiaoPricePolicy.CanApplyMarkup {
			t.Fatalf("missing exact tier should save markup as held without an executable tariff: %+v (%v)", pending.View, err)
		}
		if refreshed := observe("480p: ¥0.1/秒", time.Second); refreshed != id {
			t.Fatal("price-only changes should preserve canonical receipt")
		}
		_, create.ExpectedCatalogSequence, err = store.XiaoxiaoCatalogPriceEvidenceWithSequence(ctx, operator, id)
		if err != nil || create.ExpectedCatalogSequence == 0 {
			t.Fatalf("catalog preview should expose its sequence: %+v, %v", create, err)
		}
		offeringID := pending.View.OfferingID
		promoted, err := service.ReadOperatorModel(ctx, offeringID)
		if err != nil || promoted.PricingRule == nil || promoted.PricingRule.PerSecond != "0.125" || promoted.MarkupPercent != "25" ||
			promoted.Status != "unpublished" || !promoted.PublicationReady || promoted.Revision != pending.View.Revision+1 ||
			promoted.XiaoxiaoPricePolicy == nil || promoted.XiaoxiaoPricePolicy.Status != "applied" || promoted.XiaoxiaoPricePolicy.PinnedCostReference == nil ||
			promoted.XiaoxiaoPricePolicy.PinnedCostReference.PerSecond != "0.1" {
			t.Fatalf("sync should safely price the approved draft without publishing: %+v, %v", promoted, err)
		}
		var priorPriceID string
		if err := pool.QueryRow(ctx, `SELECT price_version_id::text FROM model_current_configurations WHERE offering_id=$1`, offeringID).Scan(&priorPriceID); err != nil {
			t.Fatal(err)
		}
		observe("480p: ¥0.2/秒", 2*time.Second)
		current, err := service.ReadOperatorModel(ctx, offeringID)
		if err != nil || current.PricingRule.PerSecond != "0.25" || current.XiaoxiaoPricePolicy.CostReference.PerSecond != "0.2" ||
			current.XiaoxiaoPricePolicy.PinnedCostReference.PerSecond != "0.2" {
			t.Fatalf("follow sale should track the new benchmark without a mode change: %+v, %v", current, err)
		}
		edit := UpdateOperatorModelInput{ExpectedRevision: current.Revision, ExpectedConfigToken: current.ConfigToken,
			ExpectedStatus: current.Status, PriceMode: "follow", MarkupPercent: &percent, Template: current.Template, ExpectedCatalogSequence: create.ExpectedCatalogSequence}
		if _, err := service.UpdateOperatorModel(ctx, operator, offeringID, edit); !errors.Is(err, models.ErrCatalogSnapshotStale) {
			t.Fatalf("same receipt with stale evidence sequence must fail: %v", err)
		}
		edit.ExpectedCatalogSequence = current.XiaoxiaoPricePolicy.CatalogSequence
		followed, err := service.UpdateOperatorModel(ctx, operator, offeringID, edit)
		if err != nil || followed.PricingRule.PerSecond != "0.25" || followed.XiaoxiaoPricePolicy.Mode != "follow" {
			t.Fatalf("follow update should use refreshed evidence: %+v, %v", followed, err)
		}
		if _, err := service.UpdateOperatorModel(ctx, operator, offeringID, edit); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale revision/token must fail: %v", err)
		}
		observe("480p: ¥0.4/秒", 3*time.Second)
		latest, err := service.ReadOperatorModel(ctx, offeringID)
		if err != nil || latest.Revision <= followed.Revision || latest.PricingRule.PerSecond != "0.5" {
			t.Fatalf("follow should apply newer comparable rates: %+v, %v", latest, err)
		}
		edit.ExpectedRevision, edit.ExpectedConfigToken = latest.Revision, latest.ConfigToken
		edit.PriceMode, edit.MarkupPercent, edit.ExpectedCatalogSequence = "fixed", nil, 0
		if _, err := service.UpdateOperatorModel(ctx, operator, offeringID, edit); !errors.Is(err, models.ErrCatalogInput) {
			t.Fatalf("switching to fixed must be rejected: %v", err)
		}
		zero := "0"
		edit.PriceMode, edit.MarkupPercent, edit.ExpectedCatalogSequence = "", &zero, latest.XiaoxiaoPricePolicy.CatalogSequence
		followed, err = service.UpdateOperatorModel(ctx, operator, offeringID, edit)
		if err != nil || followed.PricingRule.PerSecond != "0.4" || followed.MarkupPercent != "0" || followed.XiaoxiaoPricePolicy.Mode != "follow" {
			t.Fatalf("explicit zero should update following price from comparable evidence: %+v, %v", followed, err)
		}
		observe("720p: ¥0.2/秒", 4*time.Second)
		edit.ExpectedRevision, edit.ExpectedConfigToken = followed.Revision, followed.ConfigToken
		edit.MarkupPercent, edit.ExpectedCatalogSequence = nil, 0
		configOnly, err := service.UpdateOperatorModel(ctx, operator, offeringID, edit)
		if err != nil || configOnly.PricingRule.PerSecond != "0.4" || !configOnly.SupportsMarkupEdit || configOnly.XiaoxiaoPricePolicy.CanApplyMarkup || configOnly.XiaoxiaoPricePolicy.PinnedCostReference.PerSecond != "0.4" {
			t.Fatalf("missing comparable evidence should not block unrelated saves or replace frozen rates: %+v, %v", configOnly, err)
		}
		var historicalRate string
		if err := pool.QueryRow(ctx, `SELECT pricing_rule->>'per_second' FROM price_versions WHERE id=$1`, priorPriceID).Scan(&historicalRate); err != nil || historicalRate != "0.125" {
			t.Fatalf("prior immutable version should remain at its original sale: %q, %v", historicalRate, err)
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, offeringID, true); err != nil {
			t.Fatalf("held price must not block listing: %v", err)
		}
		if err := store.SetOperatorOfferingEnabled(ctx, operator, offeringID, false); err != nil {
			t.Fatal(err)
		}
		retargeted, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, CreateOperatorModelInput{
			ModelID: upstreamID, RequestProtocol: "openai_images", SnapshotID: id, ExpectedRevision: &configOnly.Revision,
			ExpectedToken: configOnly.ConfigToken, RemovedProtocols: []string{"openai_videos"}, Template: imageTemplate(""),
		})
		if err != nil || retargeted.View.OfferingID != offeringID || retargeted.View.PricingRule != nil || !retargeted.View.PublicationReady ||
			retargeted.View.XiaoxiaoPricePolicy == nil || retargeted.View.XiaoxiaoPricePolicy.MarkupPercent != "" || retargeted.View.XiaoxiaoPricePolicy.PinnedCostReference != nil {
			t.Fatalf("a different route must save unpriced with no old price authorization: %+v (%v)", retargeted.View, err)
		}
	})
	// Simulate failure at the final write, after receipt and offering creation.
	// Neither preliminary write may survive the rollback.
	if _, err = pool.Exec(ctx, `CREATE FUNCTION fail_disposable_model_save() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'fixture: deliberate final save failure'; END $$;
		CREATE TRIGGER fail_disposable_model_save BEFORE INSERT ON model_current_configurations
		FOR EACH ROW EXECUTE FUNCTION fail_disposable_model_save()`); err != nil {
		t.Fatal(err)
	}
	_, err = service.CreateOperatorModel(ctx, store, operator, scope, CreateOperatorModelInput{OperatorDeclared: manual("rollback-image"), Template: imageTemplate("")})
	if err == nil || !strings.Contains(err.Error(), "fixture: deliberate final save failure") {
		t.Fatalf("expected deliberate final write rollback, got %v", err)
	}
	var offerings, receipts int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM model_offerings WHERE upstream_model_id='rollback-image'),
		(SELECT count(*) FROM model_source_receipts WHERE source_scope=$1)`, scope).Scan(&offerings, &receipts); err != nil || offerings != 0 || receipts != 0 {
		t.Fatalf("failed save left offering=%d receipt=%d: %v", offerings, receipts, err)
	}
	if _, err = pool.Exec(ctx, `DROP TRIGGER fail_disposable_model_save ON model_current_configurations`); err != nil {
		t.Fatal(err)
	}
	input := CreateOperatorModelInput{OperatorDeclared: manual("private-image"), Template: imageTemplate("")}
	created, err := service.CreateOperatorModel(ctx, store, operator, scope, input)
	if err != nil || created.View.Status != "unpublished" || created.View.Revision != 1 || created.View.PricingRule == nil || created.View.PricingRule.PerRequest != "1.000000" || !created.View.SupportsMarkupEdit {
		t.Fatalf("first save = %+v, %v", created.View, err)
	}
	if created.PublicModelID != created.View.OfferingID || created.View.Template.ModelID != created.View.OfferingID {
		t.Fatalf("new saved models must not create a separate platform identity: %+v", created.View)
	}
	var legacyKey *string
	if err := pool.QueryRow(ctx, `SELECT historical_model_key FROM model_offerings WHERE id=$1`, created.View.OfferingID).Scan(&legacyKey); err != nil || legacyKey != nil {
		t.Fatalf("new model unexpectedly has a historical identity: %v (%v)", legacyKey, err)
	}
	var persistedModelID string
	if err := pool.QueryRow(ctx, `SELECT specification->>'model_id' FROM public.model_current_configurations WHERE offering_id=$1`, created.View.OfferingID).Scan(&persistedModelID); err != nil || persistedModelID != created.View.OfferingID {
		t.Fatalf("stored template must use the owning offering UUID: %q, %v", persistedModelID, err)
	}
	if _, err = service.CreateOperatorModel(ctx, store, operator, scope, input); !errors.Is(err, models.ErrPriceDraftConflict) {
		t.Fatalf("duplicate first save did not conflict: %v", err)
	}
	draft, err := service.Read(ctx, created.PublicModelID)
	if err != nil || draft.Version != 1 || draft.CurrentConfigurationToken != created.Configuration.Token {
		t.Fatalf("current template read = %+v, %v", draft, err)
	}
	probeDraft, err := ReadSavedProbeConfiguration(ctx, pool, created.View.OfferingID, true)
	if err != nil || probeDraft.Version != draft.Version || probeDraft.CurrentConfigurationToken != draft.CurrentConfigurationToken || probeDraft.Template.ModelID != created.View.OfferingID {
		t.Fatalf("probe template is not projected by offering UUID: %+v, %v", probeDraft, err)
	}
	markup, description := "25", "适合创意设计"
	updated, err := service.UpdateOperatorModel(ctx, operator, created.PublicModelID, UpdateOperatorModelInput{
		ExpectedRevision: 1, ExpectedConfigToken: created.Configuration.Token, ExpectedStatus: "unpublished", Template: draft.Template, MarkupPercent: &markup, PublicDescription: &description,
	})
	if err != nil || updated.Revision != 2 || updated.PricingRule.PerRequest != "1.250000" || updated.PublicDescription != description {
		t.Fatalf("edit = %+v, %v", updated, err)
	}
	verifyListing := func(wantStatus string, wantCanPublish bool, revision int64) {
		t.Helper()
		items, err := store.ListOperatorOfferings(ctx, operator, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.OfferingID != created.View.OfferingID {
				continue
			}
			if item.CallName != "private-image" || item.Status != wantStatus || item.CurrentConfigurationRevision != revision || item.PriceVersionID != "" || !item.PriceReady || item.CanPublish != wantCanPublish {
				t.Fatalf("listing returned stale or unsafe configuration: %+v", item)
			}
			return
		}
		t.Fatal("saved offering missing from listings")
	}
	verifyListing("unpublished", true, 2)
	if err = store.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, true); err != nil {
		t.Fatal(err)
	}
	verifyListing("published", false, 2)
	live, err := models.ReadActivation(ctx, pool, created.PublicModelID, time.Now())
	if err != nil || !live.CurrentConfiguration || live.Price.Rule.PerRequest != "1.250000" {
		t.Fatalf("published model not reading current rule: %+v %v", live.Price.Rule, err)
	}
	public, err := models.NewPublicStore(pool).FindPublic(ctx, "", nil, time.Now(), created.PublicModelID)
	if err != nil || public.Description != description {
		t.Fatalf("current public model missing saved description: %+v %v", public, err)
	}
	storePublic := models.NewPublicStore(pool)
	allPublic, err := storePublic.ListPublic(ctx, "", nil, time.Now())
	if err != nil || len(allPublic) != 1 || allPublic[0].OfferingID != created.View.OfferingID {
		t.Fatalf("new offering missing from public discovery: %+v %v", allPublic, err)
	}
	accepted, err := storePublic.ResolveAcceptedModel(ctx, "private-image")
	if err != nil || accepted.OfferingID != created.View.OfferingID {
		t.Fatalf("new serving identity is not resolved by the saved call name: %+v %v", accepted, err)
	}
	if _, err := storePublic.ResolveAcceptedModel(ctx, created.View.OfferingID); !errors.Is(err, models.ErrPublicModelNotFound) {
		t.Fatalf("raw offering ID must not become a calling alias: %v", err)
	}
	const buyer = "95000000-0000-4000-8000-000000000002"
	if _, err = pool.Exec(ctx, `INSERT INTO users(id,account,account_normalized,password_hash) VALUES ($1,'buyerfixture','buyerfixture','fixture')`, buyer); err != nil {
		t.Fatal(err)
	}
	makeQuote := func() (models.ModelQuote, error) {
		var quote models.ModelQuote
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var locked string
			if err := tx.QueryRow(ctx, `SELECT id::text FROM model_offerings WHERE id=$1 FOR SHARE`, created.View.OfferingID).Scan(&locked); err != nil {
				return err
			}
			contract, _, _, err := models.ReadReservationQuoteModel(ctx, tx, created.PublicModelID, time.Now())
			if err != nil {
				return err
			}
			parameters := make(map[string]any)
			for field, spec := range contract.AllowedParameters {
				if spec.Maximum > 0 {
					parameters[field] = max(spec.Minimum, 1)
				} else {
					parameters[field] = spec.Values[0]
				}
			}
			raw, err := json.Marshal(parameters)
			if err != nil {
				return err
			}
			quote, err = models.CreateReviewedQuoteTx(ctx, tx, buyer, "", locked, created.PublicModelID, raw, time.Now())
			return err
		})
		return quote, err
	}
	quote, err := makeQuote()
	if err != nil || quote.QuotedPoints != "1.250000" {
		t.Fatalf("quote did not use saved current price: %+v %v", quote, err)
	}
	newMarkup := "50"
	dualImage := imageTemplate(created.View.OfferingID)
	dualImage.Capabilities[0].Inputs = []MediaInput{{Name: "images", Label: "参考图片", MaxCount: 1, MaxBytes: 8 << 20, MIMETypes: []string{"image/png"}}}
	if saved, err := service.UpdateOperatorModel(ctx, operator, created.PublicModelID, UpdateOperatorModelInput{
		ExpectedRevision: 2, ExpectedConfigToken: updated.ConfigToken, ExpectedStatus: "published", Template: dualImage, MarkupPercent: &newMarkup,
	}); err != nil || saved.Status != "published" || saved.Revision != 3 {
		t.Fatalf("live save failed: %+v %v", saved, err)
	}
	verifyListing("published", false, 3)
	public, err = storePublic.FindPublic(ctx, "", nil, time.Now(), created.PublicModelID)
	if err != nil || len(public.API) != 2 || public.API[0].Endpoint != "/v1/images/generations" || public.API[1].Endpoint != "/v1/images/edits" {
		t.Fatalf("optional reference image did not publish both routes: %+v %v", public, err)
	}
	for _, mode := range []string{"image_generation", "image_edit", "video_generation"} {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO generation_jobs
				(id,user_id,offering_id,price_version_id,model_billing_snapshot,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points)
				SELECT gen_random_uuid(),$1,c.offering_id,c.price_version_id,jsonb_build_object('config_token',c.config_token,'max_points',c.max_points),
					$3::text,'submitting','dual-image-' || $3::text,repeat('a',64),'{}',0
				FROM model_current_configurations c WHERE c.offering_id=$2`, buyer, created.View.OfferingID, mode)
			return err
		})
		if mode == "video_generation" {
			if err == nil || !strings.Contains(err.Error(), "job model snapshot requires matching current configuration") {
				t.Fatalf("unconfigured mode escaped admission: %v", err)
			}
		} else if err != nil {
			t.Fatalf("configured mode %s was rejected by database admission: %v", mode, err)
		}
	}
	if newerQuote, err := makeQuote(); err != nil || newerQuote.QuotedPoints != "1.500000" {
		t.Fatalf("new quote not using live price: %+v %v", newerQuote, err)
	}
	var previousPoints string
	if err := pool.QueryRow(ctx, `SELECT quoted_points::text FROM quotes WHERE id=$1`, quote.ID).Scan(&previousPoints); err != nil || previousPoints != "1.250000" {
		t.Fatalf("previous quote was changed: %q %v", previousPoints, err)
	}
	for i, change := range []struct {
		template           Template
		endpoint, protocol string
	}{
		{imageTemplate(created.View.OfferingID), "/v1/images/generations", "openai_images"},
		{dualImage, "/v1/images/edits", "openai_image_edit"},
	} {
		if change.protocol == "openai_image_edit" {
			change.template.Capabilities[0].Inputs[0].Required = true
		}
		current, err := service.ReadOperatorModel(ctx, created.View.OfferingID)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := service.UpdateOperatorModel(ctx, operator, created.PublicModelID, UpdateOperatorModelInput{
			ExpectedRevision: current.Revision, ExpectedConfigToken: current.ConfigToken, ExpectedStatus: "published", Template: change.template,
		})
		if err != nil || saved.Status != "published" || saved.Revision != int64(4+i) || saved.RequestProtocol != change.protocol {
			t.Fatalf("live interface switch: %+v %v", saved, err)
		}
		model, err := storePublic.FindPublic(ctx, "", nil, time.Now(), created.PublicModelID)
		if err != nil || len(model.API) != 1 || model.API[0].Endpoint != change.endpoint || model.OfferingID != created.View.OfferingID {
			t.Fatalf("published interface did not switch on save: %+v %v", model, err)
		}
	}
	if err = store.SetOperatorOfferingEnabled(ctx, operator, created.View.OfferingID, false); err != nil {
		t.Fatal(err)
	}
	verifyListing("unpublished", true, 5)
	var priceVersions, legacyTemplates int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM price_versions WHERE offering_id=$1),
		(SELECT count(*) FROM model_capability_template_versions WHERE offering_id=$1)`, created.View.OfferingID).Scan(&priceVersions, &legacyTemplates); err != nil || priceVersions != 3 || legacyTemplates != 0 {
		t.Fatalf("expected exactly three pricing terms and no legacy template rows: %d/%d %v", priceVersions, legacyTemplates, err)
	}
	const catalogScope = "channel:catalog-disposable"
	const catalogPayload = `{"success":true,"data":{"catalog_version":"fixture-catalog","models":[{"model_name":"catalog-image","model_type":"image","quota_type":1,"model_price":1,"group_ratios":{"g":1},"enable_groups":["g"],"supported_endpoint_types":["image-generation"]}]}}`
	snapshot, err := models.ImportAICostSnapshot([]byte(catalogPayload), catalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snapshotID, err := store.SaveSnapshot(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	catalogInput := CreateOperatorModelInput{CatalogPrice: &models.PriceDraftInput{SnapshotID: snapshotID, ModelID: "catalog-image", Capability: "image_generation", MarkupPercent: &markup}, Template: imageTemplate("")}
	// The catalog quote does not define this field. The independent editor
	// may configure a supported size without changing a fixed request price.
	catalogInput.Template.Capabilities[0].Parameters = append(catalogInput.Template.Capabilities[0].Parameters, Field{Name: "size", Type: "enum", Label: "尺寸", Options: []string{"512x512", "1024x1024"}})
	if saved, err := service.CreateOperatorModel(ctx, store, operator, catalogScope, catalogInput); err != nil || saved.View.PricingRule.PerRequest != "1.250000" ||
		len(saved.View.Template.Capabilities[0].Parameters) != 2 || !strings.Contains(string(saved.Configuration.PublicParameters), `"size"`) {
		t.Fatalf("catalog first save = %+v, %v", saved.View, err)
	}
	// Simulate an existing historical revision under a model that now has a
	// current row, as after backfill. The compatibility GET/PUT use this service.
	oldTemplate := imageTemplate(created.PublicModelID)
	oldTemplate.Capabilities[0].Label = "历史标记：不应从兼容读取接口返回"
	if _, err := pool.Exec(ctx, `INSERT INTO model_capability_template_versions(model_id,version,specification,created_by,offering_id)
		VALUES ($1,1,$2,$3,$4)`, created.PublicModelID, oldTemplate, operator, created.View.OfferingID); err != nil {
		t.Fatal(err)
	}
	compatibility, err := service.Read(ctx, created.PublicModelID)
	if err != nil || compatibility.Version != 5 || compatibility.Template.Capabilities[0].Label != updated.Template.Capabilities[0].Label {
		t.Fatalf("compatibility read returned historical template: %+v, %v", compatibility, err)
	}
	if _, err := service.SaveWithStatus(ctx, operator, compatibility.Version, "draft", compatibility.Template); !errors.Is(err, ErrConflict) {
		t.Fatalf("compatibility API appended history after cutover: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE model_current_configurations SET specification=NULL WHERE offering_id=$1`, created.View.OfferingID); err != nil {
		t.Fatal(err)
	}
	compatibility, err = service.Read(ctx, created.PublicModelID)
	if err != nil || compatibility.Source != "empty" || len(compatibility.Template.Capabilities) != 0 {
		t.Fatalf("empty current configuration leaked historical template: %+v, %v", compatibility, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE model_offerings SET public_description='historical downstream description' WHERE id=$1`, created.View.OfferingID); err != nil {
		t.Fatal(err)
	}
	if err = store.RemoveOperatorDraft(ctx, operator, created.View.OfferingID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Read(ctx, created.View.OfferingID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UUID lookup exposed a retired model's old template: %v", err)
	}
	var archivedConfig bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM model_current_configurations WHERE offering_id=$1)`, created.View.OfferingID).Scan(&archivedConfig); err != nil || archivedConfig {
		t.Fatalf("archived configuration still present: %v (%v)", archivedConfig, err)
	}
	var copyCleared bool
	if err = pool.QueryRow(ctx, `SELECT public_description IS NULL AND operator_public_description IS NULL FROM model_offerings WHERE id=$1`, created.View.OfferingID).Scan(&copyCleared); err != nil || !copyCleared {
		t.Fatalf("retired offering retained downstream copy: %v (%v)", copyCleared, err)
	}
	replacement, err := service.CreateOperatorModel(ctx, store, operator, scope, input)
	if err != nil || replacement.View.OfferingID != created.View.OfferingID || replacement.PublicModelID != created.PublicModelID || replacement.Template.Template.ModelID != replacement.PublicModelID || replacement.Configuration.Token == created.Configuration.Token {
		t.Fatalf("re-add did not preserve identity and create a fresh config token: %+v (%v)", replacement.View, err)
	}
	stale := UpdateOperatorModelInput{ExpectedRevision: 1, ExpectedStatus: "unpublished", ExpectedConfigToken: created.Configuration.Token, Template: created.Template.Template}
	if _, err := service.UpdateOperatorModel(ctx, operator, replacement.View.OfferingID, stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("configuration removed and re-added at the same revision accepted the old token: %v", err)
	}
	stale.ExpectedConfigToken = ""
	if _, err := service.UpdateOperatorModel(ctx, operator, replacement.View.OfferingID, stale); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UUID writes without a configuration token must not bypass the stale-edit guard: %v", err)
	}
	// The catalog calls this text; the operator explicitly chooses a video
	// interface. Its request price is evidence, not a route recommendation.
	interfaceSnapshot, err := models.ImportAICostSnapshot([]byte(`{"success":true,"data":{"catalog_version":"interfaces-fixture","models":[
		{"model_name":"declared-text","model_type":"language","enable_groups":["g"],"quota_type":1,"model_price":2,"group_ratios":{"g":1}},
		{"model_name":"no-price","model_type":"language","enable_groups":[]}]}}`), scope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	interfaceSnapshotID, err := store.SaveSnapshot(ctx, interfaceSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	videoTemplate := Template{SchemaVersion: 1, Capabilities: []Capability{{ID: "video_generation", Label: "视频", Adapter: "aicost_video",
		Parameters: []Field{
			{Name: "prompt", Type: "text", Label: "提示词"},
			{Name: "quality", Type: "enum", Label: "质量", Options: []string{"operator-unverified-quality"}},
			{Name: "audio", Type: "boolean", Label: "生成音轨", Default: json.RawMessage(`false`)},
		},
		Inputs: []MediaInput{{Name: "style_references", Label: "风格参考图", MaxCount: 3, MaxBytes: 1 << 20, MIMETypes: []string{"image/png"}}},
		Rules:  []Rule{{Type: "requires", Fields: []string{"style_references", "prompt"}}},
	}}}
	first, err := service.CreateOperatorModel(ctx, store, operator, scope, CreateOperatorModelInput{ModelID: "declared-text", RequestProtocol: "openai_videos", SnapshotID: interfaceSnapshotID, Template: videoTemplate})
	if err != nil || first.View.ModelType != "video" || first.View.RequestProtocol != "openai_videos" || first.View.PricingRule == nil || first.View.Status != "unpublished" || !first.Configuration.HasPublicationContract() {
		t.Fatalf("operator video choice did not beat the text suggestion: %+v, %v", first.View, err)
	}
	noPrice, err := service.CreateOperatorModel(ctx, store, operator, scope, CreateOperatorModelInput{ModelID: "no-price", RequestProtocol: "openai_videos", SnapshotID: interfaceSnapshotID, Template: videoTemplate})
	if err != nil || noPrice.View.PricingRule != nil || noPrice.View.RequestProtocol != "openai_videos" || noPrice.Configuration.HasPublicationContract() {
		t.Fatalf("unpriced draft guessed a price or failed to save: %+v, %v", noPrice.View, err)
	}
	if err := store.SetOperatorOfferingEnabled(ctx, operator, noPrice.View.OfferingID, true); !errors.Is(err, models.ErrActivationConfiguration) {
		t.Fatalf("unpriced draft accepted publication: %v", err)
	}
	if err := store.SetOperatorOfferingEnabled(ctx, operator, first.View.OfferingID, true); err != nil {
		t.Fatal(err)
	}
	a, err := models.ReadActivationByOffering(ctx, pool, first.View.OfferingID, time.Now())
	if err != nil || !strings.Contains(string(a.Constraints), `"platform_video_presence_rules"`) || !strings.Contains(string(a.Constraints), `"operator-unverified-quality"`) || !strings.Contains(string(a.Constraints), `"style_references"`) {
		t.Fatalf("operator-defined video settings not frozen: %v", err)
	}
	change := CreateOperatorModelInput{ModelID: "declared-text", RequestProtocol: "openai_images", SnapshotID: interfaceSnapshotID,
		ExpectedRevision: &first.View.Revision, ExpectedToken: first.View.ConfigToken, Template: imageTemplate(""), RemovedProtocols: []string{"openai_videos"}}
	if _, err := service.CreateOperatorModel(ctx, store, operator, scope, change); !errors.Is(err, models.ErrCurrentConfigurationConflict) {
		t.Fatalf("published interface re-add bypassed the lock: %v", err)
	}
	if err := store.SetOperatorOfferingEnabled(ctx, operator, first.View.OfferingID, false); err != nil {
		t.Fatal(err)
	}
	ordinary := UpdateOperatorModelInput{ExpectedRevision: first.View.Revision, ExpectedConfigToken: first.View.ConfigToken,
		ExpectedStatus: "unpublished", Template: imageTemplate(first.View.OfferingID)}
	if _, err := service.UpdateOperatorModel(ctx, operator, first.View.OfferingID, ordinary); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ordinary save changed interface without re-add: %v", err)
	}
	readded, err := service.CreateOperatorModel(ctx, store, operator, scope, change)
	if err != nil || readded.View.OfferingID != first.View.OfferingID || readded.View.Status != "unpublished" || readded.View.ModelType != "image" || readded.View.RequestProtocol != "openai_images" ||
		readded.View.ConfigToken == first.View.ConfigToken || string(readded.Configuration.UpstreamReference) != string(first.Configuration.UpstreamReference) {
		t.Fatalf("re-add did not preserve identity and price or reset quote binding: %+v, %v", readded.View, err)
	}
	if _, err := service.CreateOperatorModel(ctx, store, operator, scope, change); !errors.Is(err, models.ErrCurrentConfigurationConflict) {
		t.Fatalf("stale re-add token accepted: %v", err)
	}

	// Seed a historical price-only draft using existing receipt/pin guards.
	// This represents a record written by the old app before the new routes.
	const legacyOffering = "95000000-0000-4000-8000-000000000002"
	const legacyPrice = "95000000-0000-4000-8000-000000000003"
	const legacyReceipt = "95000000-0000-4000-8000-000000000004"
	const legacyScope = "channel:legacy-disposable"
	const legacyUpstream = "legacy-adopt-image"
	const legacySpec = `{"model_name":"legacy-adopt-image","model_type":"image","enable_groups":["g"],"supported_endpoint_types":["image-generation"],"group_ratios":{"g":1},"quota_type":1,"model_price":1,"billing_source":"manual"}`
	legacyID := models.ChannelModelID(legacyScope, legacyUpstream)
	if _, err := pool.Exec(ctx, `INSERT INTO model_source_receipts(id,source_scope,catalog_version,fetch_status,fetched_at,manual_spec_digest)
		VALUES ($1,$2,'operator-manual-aicost-v1','succeeded',clock_timestamp(),sha256(convert_to(($3::jsonb)::text,'UTF8')))`, legacyReceipt, legacyScope, legacySpec); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO model_offerings(id,upstream_snapshot_id,historical_model_key,upstream_model_id,display_name,capability,channel_scope,created_by,updated_by)
		VALUES ($1,$2,$3,$4,$4,'image_generation',$5,$6,$6)`, legacyOffering, legacyReceipt, legacyID, legacyUpstream, legacyScope, operator); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
		VALUES ($1,$2,1,'request','{"unit":"request","per_request":"1"}',jsonb_build_object('provider','aicost','snapshot_id',$3::text,
		'catalog_version','operator-manual-aicost-v1','model_id',$4::text,'group','g','price_multiplier','1','upstream_spec',$5::jsonb,
		'aicost_billing','{"markup_percent":"0","group":"g","quota_per_usd":500000,"points_per_usd":"1"}'::jsonb),
		'points',clock_timestamp(),$6)`, legacyPrice, legacyOffering, legacyReceipt, legacyUpstream, legacySpec, operator); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DROP TABLE public.upstream_catalog_snapshots,public.model_import_defaults RESTRICT`); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{legacyID, legacyOffering} {
		history, err := service.Read(ctx, key)
		if err != nil || history.Version != 0 || history.Source != "empty" || history.Template.ModelID != key {
			t.Fatalf("price-only offering template fallback for %q: %+v %v", key, history, err)
		}
	}
	legacyView, err := service.ReadOperatorModel(ctx, legacyID)
	if err != nil || legacyView.Revision != 0 || legacyView.LegacyPriceVersionID != legacyPrice || !legacyView.SupportsMarkupEdit {
		t.Fatalf("legacy draft read adopted or lost price: %+v %v", legacyView, err)
	}
	adopt := UpdateOperatorModelInput{ExpectedStatus: "unpublished", LegacyPriceVersionID: legacyReceipt, Template: imageTemplate(legacyID), MarkupPercent: &markup}
	if _, err = service.UpdateOperatorModel(ctx, operator, legacyID, adopt); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted mismatched legacy price token: %v", err)
	}
	adopt.LegacyPriceVersionID = legacyPrice
	adopted, err := service.UpdateOperatorModel(ctx, operator, legacyID, adopt)
	if err != nil || adopted.Revision != 1 || adopted.LegacyPriceVersionID != "" || adopted.PricingRule.PerRequest != "1.250000" {
		t.Fatalf("exact legacy draft adoption without catalog = %+v, %v", adopted, err)
	}
	var legacyCallName string
	if err = pool.QueryRow(ctx, `SELECT call_name FROM model_public_call_names WHERE offering_id=$1 AND is_primary`, legacyOffering).Scan(&legacyCallName); err != nil {
		t.Fatal(err)
	}
	if _, err = service.ReadOperatorModel(ctx, legacyCallName); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mutable call name must not be accepted as an operator template key: %v", err)
	}
	if current, err := service.Read(ctx, legacyID); err != nil || current.CurrentConfigurationToken != adopted.ConfigToken || current.Template.ModelID != legacyID {
		t.Fatalf("legacy key did not reach the same current UUID configuration: %+v %v", current, err)
	}
	if _, err = service.UpdateOperatorModel(ctx, operator, legacyID, adopt); !errors.Is(err, ErrConflict) {
		t.Fatalf("already adopted model accepted stale legacy token: %v", err)
	}
}

func TestXiaoxiaoManualVideoPricePG(t *testing.T) {
	dir := os.Getenv("MODEL_CURRENT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("run scripts/check-model-current-configuration.mjs")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-current-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("expected a private disposable socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	config, err := pgxpool.ParseConfig("postgres://postgres@localhost/postgres?sslmode=disable&pool_max_conns=1")
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Host = dir
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var marker bool
	if err := pool.QueryRow(ctx, `SELECT true FROM model_current_test_marker`).Scan(&marker); err != nil || !marker {
		t.Fatalf("not the isolated database: %v", err)
	}
	const operator = "95000000-0000-4000-8000-000000000001"
	const scope = "channel:disposable-first-save"
	store := models.NewCatalogStore(pool).WithUpstreamVisibility(func(context.Context, string, string) error { return nil })
	service := New(pool).PlatformOnly()
	const upstreamID = "happywan-seconds-fixture"
	raw := []byte(`{"currency":"CNY","count":1,"data":[{"id":"happywan-seconds-fixture","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}"}]}`)
	snapshot, err := models.ImportXiaoxiaoSnapshot(raw, models.XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snapshotID, err := store.SaveSnapshot(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	template := Template{SchemaVersion: 1, PlatformOwned: true, Capabilities: []Capability{{
		ID: "video_generation", Label: "视频生成", Adapter: "aicost_video",
		Parameters: []Field{{Name: "prompt", Type: "text", Label: "提示词", Required: true},
			{Name: "resolution", Type: "enum", Label: "分辨率", Options: []string{"480P", "720P", "1080P"}}},
	}}}
	created, err := service.CreateOperatorModel(ctx, store, operator, models.XiaoxiaoCatalogScope, CreateOperatorModelInput{
		ModelID: upstreamID, RequestProtocol: "openai_videos", SnapshotID: snapshotID, Template: template,
	})
	if err != nil {
		t.Fatal(err)
	}
	template.ModelID = created.View.OfferingID
	markup := "10"
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "0", AdditivePrices: &pricing.AdditivePrices{
		Dimensions: []pricing.AdditiveDimension{{Field: "resolution", Unit: pricing.Second,
			Rates: map[string]string{"480P": "12", "720P": "12", "1080P": "12"}}},
	}}
	invalidEdit := UpdateOperatorModelInput{
		ExpectedRevision: created.View.Revision, ExpectedStatus: created.View.Status,
		ExpectedConfigToken: created.View.ConfigToken, Template: template,
		PriceMode: models.XiaoxiaoPriceFixed, MarkupPercent: &markup, PricingRule: &rule,
	}
	if _, err := service.UpdateOperatorModel(ctx, operator, created.View.OfferingID, invalidEdit); !errors.Is(err, ErrInvalid) {
		t.Fatalf("fixed price must not accept a markup: %v", err)
	}
	saved, err := service.UpdateOperatorModel(ctx, operator, created.View.OfferingID, UpdateOperatorModelInput{
		ExpectedRevision: created.View.Revision, ExpectedStatus: created.View.Status,
		ExpectedConfigToken: created.View.ConfigToken, Template: template,
		PriceMode: models.XiaoxiaoPriceFollow, MarkupPercent: &markup, PricingRule: &rule,
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.PricingRule == nil || saved.PricingRule.PerSecond != "0" || saved.PricingRule.AdditivePrices == nil ||
		saved.PricingRule.AdditivePrices.Dimensions[0].Rates["720P"] != "13.2" ||
		saved.ReferenceRule == nil || saved.ReferenceRule.AdditivePrices.Dimensions[0].Rates["720P"] != "12" {
		t.Fatalf("unexpected saved video pricing: %+v", saved)
	}
}
