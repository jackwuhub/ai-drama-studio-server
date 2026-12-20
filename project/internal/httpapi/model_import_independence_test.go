package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Check run by the disposable PGlite harness. It exercises the model
// handlers and SQL directly, without the production authentication middleware.
func importFixture(t *testing.T, removed bool) (context.Context, *pgxpool.Pool) {
	t.Helper()
	dir := os.Getenv("MODEL_IMPORT_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("run scripts/check-model-import-independence.mjs with PGLITE_SOCKET_MODULE")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.HasPrefix(filepath.Base(dir), "model-import-") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("expected private disposable socket directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, "postgres://postgres@/postgres?sslmode=disable&pool_max_conns=1&host="+url.QueryEscape(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var ready bool
	if err := pool.QueryRow(ctx, `SELECT (to_regclass('public.upstream_catalog_snapshots') IS NULL)=$1 AND (to_regclass('public.model_import_defaults') IS NULL)=$1
		AND to_regclass('public.model_import_test_marker') IS NOT NULL`, removed).Scan(&ready); err != nil || !ready {
		t.Fatalf("wrong isolated catalog fixture: %v", err)
	}
	return ctx, pool
}

func TestModelDirectorySelectionHTTP(t *testing.T) {
	ctx, pool := importFixture(t, false)
	const operator = "95000000-0000-4000-8000-000000000001"
	const scope, model = "channel:directory-test", "catalog-image"
	const payload = `{"success":true,"data":{"catalog_version":"directory-fixture","models":[{"model_name":"catalog-image","model_type":"image","quota_type":1,"model_price":1,"group_ratios":{"g":1},"enable_groups":["g"],"supported_endpoint_types":["image-generation"]}]}}`
	checks := 0
	catalog := models.NewCatalogStore(pool).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithAICostVisibility(func(_ context.Context, gotScope, gotModel string) error {
		if gotScope != scope || gotModel != model {
			t.Fatalf("wrong directory visibility target: %s/%s", gotScope, gotModel)
		}
		checks++
		return nil
	})
	snapshot, err := models.ImportAICostSnapshot([]byte(payload), scope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	id, err := catalog.SaveSnapshot(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	admin := router.Group("/api/v1/admin", func(c *gin.Context) { c.Set(principalKey, auth.Principal{ID: operator, Domain: auth.Operator}) })
	registerModelTemplateRoutes(admin, modeltemplate.New(pool), catalog)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/admin/model-capability-templates/"+model+"/suggestion?snapshot_id="+id, nil).WithContext(ctx))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), id) || !strings.Contains(rec.Body.String(), "/v1/images/generations") {
		t.Fatalf("directory suggestion: %d %s", rec.Code, rec.Body.String())
	}
	markup := "0"
	selected, err := catalog.SaveOperatorPriceDraftForScope(ctx, operator, models.ChannelModelID(scope, model), scope, models.PriceDraftInput{SnapshotID: id, ModelID: model, Capability: "image_generation", MarkupPercent: &markup})
	if err != nil || selected.Version != 1 || checks != 1 {
		t.Fatalf("directory selection: %+v %v checks=%d", selected, err, checks)
	}
	config, err := modeltemplate.New(pool).PlatformOnly().Read(ctx, selected.PublicModelID)
	if err != nil || config.Version != 0 || len(config.Template.Capabilities) != 0 {
		t.Fatalf("directory defaults became saved configuration: %+v %v", config, err)
	}
}

func TestImportFreeModelHTTP(t *testing.T) {
	ctx, pool := importFixture(t, true)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterPublicModelRoutes(router.Group("/api/v1"), models.NewPublicStore(pool))
	admin := router.Group("/api/v1/admin", func(c *gin.Context) {
		c.Set(principalKey, auth.Principal{ID: "95000000-0000-4000-8000-000000000001", Domain: auth.Operator})
	})
	registerModelTemplateRoutes(admin, modeltemplate.New(pool).PlatformOnly(), nil)
	platformID := models.ChannelModelID("channel:isolated-import-check", "raw")
	const callName = "raw"
	const legacyID = "preserved-public-id"
	configPath := "/api/v1/admin/model-capability-templates/" + platformID
	request := func(method, path, body string, status int) string {
		t.Helper()
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx))
		if res.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	request("GET", configPath+"/suggestion?snapshot_id=fixture", "", 503)
	const importedScope, importedModel = "channel:directory-test", "catalog-image"
	importedID := models.ChannelModelID(importedScope, importedModel)
	importedConfig := request("GET", "/api/v1/admin/model-capability-templates/"+importedID, "", 200)
	if !strings.Contains(importedConfig, importedID) || !strings.Contains(importedConfig, `"source":"empty"`) {
		t.Fatalf("selected model lost its independent identity or inherited suggestions: %s", importedConfig)
	}
	const payload = `{"expected_version":0,"template":{"schema_version":1,"model_id":"preserved-public-id","capabilities":[{"id":"image_generation","label":"Offline image","adapter":"openai_image","parameters":[{"name":"prompt","label":"Prompt","type":"text"}],"inputs":[],"rules":[]}]}}`
	assertImportedRevision := func(want int64) {
		t.Helper()
		items, err := models.NewCatalogStore(pool).ListOperatorOfferings(ctx, "95000000-0000-4000-8000-000000000001", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.PublicID == importedID {
				if item.ConfigurationVersion != want {
					t.Fatalf("configuration version = %d, want %d", item.ConfigurationVersion, want)
				}
				return
			}
		}
		t.Fatal("imported model missing from operator catalog")
	}
	assertImportedRevision(0)
	request("PUT", "/api/v1/admin/model-capability-templates/"+importedID, strings.ReplaceAll(payload, "preserved-public-id", importedID), 200)
	assertImportedRevision(1)
	request("GET", "/api/v1/models/"+legacyID, "", 404)
	for _, path := range []string{"/api/v1/models", "/api/v1/models/" + platformID, "/api/v1/models/" + callName} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("GET", path, nil).WithContext(ctx))
		body := response.Body.String()
		if response.Code != 200 || !json.Valid(response.Body.Bytes()) || !strings.Contains(body, `"id":"`+callName+`"`) || strings.Contains(body, platformID) || strings.Contains(body, "channel:isolated-import-check") {
			var eligible bool
			probe := pool.QueryRow(ctx, `SELECT current_model_activation_id(id,upstream_snapshot_id,upstream_model_id,published_at,$1) IS NOT NULL FROM model_offerings`, time.Now()).Scan(&eligible)
			t.Logf("fixture eligible at Go clock: %v (query error: %v)", eligible, probe)
			t.Fatalf("%s: %d %s", path, response.Code, body)
		}
		if !strings.Contains(body, "1024x1024") {
			t.Fatalf("%s: missing published parameter", path)
		}
	}
	const operator = "95000000-0000-4000-8000-000000000001"
	const offering = "95000000-0000-4000-8000-000000000003"
	verified := 0
	catalog := models.NewCatalogStore(pool).WithAICostVisibility(func(_ context.Context, scope, model string) error {
		if scope != "channel:isolated-import-check" || model != "raw" {
			t.Fatalf("wrong bound target %q %q", scope, model)
		}
		verified++
		return nil
	})
	if err := catalog.SetOperatorOfferingEnabled(ctx, operator, offering, false); err != nil {
		t.Fatal(err)
	}
	config := strings.ReplaceAll(payload, legacyID, platformID)
	request("PUT", configPath, `{"public_description":"上游供应商",`+config[1:], 422)
	combined := request("PUT", configPath, `{"public_description":"适合创作插画。",`+config[1:], 200)
	if !strings.Contains(combined, `"public_description":"适合创作插画。"`) {
		t.Fatalf("description missing from combined save: %s", combined)
	}
	request("PUT", configPath, `{"public_description":"不能覆盖已保存说明。",`+config[1:], 409)
	if saved := request("GET", configPath, "", 200); !strings.Contains(saved, `"version":1`) || !strings.Contains(saved, `"source":"saved"`) {
		t.Fatalf("did not read saved revision: %s", saved)
	}
	if err := catalog.SetOperatorOfferingEnabled(ctx, operator, offering, true); err != nil {
		t.Fatal(err)
	}
	if verified != 0 {
		t.Fatalf("visibility calls=%d", verified)
	}
	current, err := models.ReadActivation(ctx, pool, platformID, time.Now())
	if err != nil || !strings.Contains(string(current.Constraints), `"platform_media_config_version": 1`) || current.UpstreamModel != "raw" {
		t.Fatalf("wrong frozen dispatch contract: %+v %v", current, err)
	}
	updated := request("GET", "/api/v1/models/"+platformID, "", 200)
	if strings.Contains(updated, "1024x1024") || !strings.Contains(updated, `"n"`) || !strings.Contains(updated, "适合创作插画。") {
		t.Fatalf("wrong public contract after publication: %s", updated)
	}
	quote := request("GET", "/api/v1/models/"+platformID+"/quote-parameters", "", 200)
	operatorRows, err := catalog.ListOperatorOfferings(ctx, operator, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var publishedDetail *models.PublicModel
	for _, row := range operatorRows {
		if row.OfferingID == offering {
			publishedDetail = row.PublishedCapability
		}
	}
	if publishedDetail == nil || publishedDetail.Parameters["n"] == nil || publishedDetail.Parameters["size"] != nil || len(publishedDetail.API) == 0 {
		t.Fatalf("operator details did not follow frozen public configuration: %+v", publishedDetail)
	}
	if strings.Contains(quote, `"size"`) || !strings.Contains(quote, `"n"`) {
		t.Fatalf("quote options do not match published contract: %s", quote)
	}
	t.Run("dispatch uses current frozen configuration", func(t *testing.T) {
		media := &catalogFreeMedia{t: t}
		ledger := &catalogFreeLedger{t: t}
		svc := generation.Service{DB: pool, Exits: map[string]generation.UpstreamClients{
			"channel:isolated-import-check": {Media: media, Ledger: ledger},
		}}
		const user = "95000000-0000-4000-8000-000000000008"
		keys := apikey.New(pool)
		issued, err := keys.Create(ctx, user, apikey.CreateInput{Alias: "offline", AllowedOfferingIDs: []string{offering}, PointsLimit: "100"})
		if err != nil {
			t.Fatalf("issue platform test key: %v", err)
		}
		key := issued.ID
		gateway := gin.New()
		RegisterKeyModelRoutes(gateway, keys, models.NewPublicStore(pool))
		// Use a fresh service for status reads, as after a restart.
		reader := generation.Service{DB: pool, Exits: svc.Exits}
		group := gateway.Group("/v1", requireGenerationKey(keys, ""), withPublicModelNames(models.NewPublicStore(pool)))
		group.POST("/images/generations", rawMediaSubmit(&svc, generation.RawImageGeneration))
		group.GET("/images/generations/:id", rawMediaStatus(&reader, generation.RawImageGeneration))
		call := func(method, path, secret, body string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
			if secret != "" {
				req.Header.Set("Authorization", "Bearer "+secret)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", "offline-valid")
			res := httptest.NewRecorder()
			gateway.ServeHTTP(res, req)
			return res
		}
		if denied := call("GET", "/v1/models", "", ""); denied.Code != 401 {
			t.Fatalf("unauthenticated discovery: %d", denied.Code)
		}
		if found := call("GET", "/v1/models", issued.Secret, ""); found.Code != 200 || !strings.Contains(found.Body.String(), `"id":"`+callName+`"`) || strings.Contains(found.Body.String(), platformID) {
			t.Fatalf("key discovery: %d %s", found.Code, found.Body.String())
		}
		other, err := keys.Create(ctx, user, apikey.CreateInput{Alias: "another key", AllowedOfferingIDs: []string{offering}})
		if err != nil {
			t.Fatal(err)
		}
		in := generation.RawMediaRequest{UserID: user, KeyID: key, Protocol: generation.RawImageGeneration, IdempotencyKey: "offline-invalid", Body: json.RawMessage(`{"model":"` + platformID + `","prompt":"fixture","size":"1024x1024"}`)}
		if _, err := svc.SubmitRawMedia(ctx, in); err == nil || media.calls != 0 {
			t.Fatalf("old size not rejected before dispatch: %v calls=%d", err, media.calls)
		}
		in.IdempotencyKey = "offline-valid"
		in.Body = json.RawMessage(`{"model":"` + platformID + `","prompt":"fixture","n":1}`)
		sent := call("POST", "/v1/images/generations", issued.Secret, strings.ReplaceAll(string(in.Body), platformID, callName))
		jobID := sent.Header().Get("X-Generation-Job-Id")
		if sent.Code != 202 || jobID == "" || !strings.Contains(sent.Body.String(), `"status":"processing"`) || media.calls != 1 {
			t.Fatalf("dispatch failed: %d %s calls=%d", sent.Code, sent.Body.String(), media.calls)
		}
		replay, err := svc.SubmitRawMedia(ctx, in)
		if err != nil || !replay.Replayed || replay.JobID != jobID || media.calls != 1 {
			t.Fatalf("repeat dispatched again: %+v %v calls=%d", replay, err, media.calls)
		}
		var task, activation string
		if err := pool.QueryRow(ctx, `SELECT upstream_task_id,dispatch_activation_id::text FROM upstream_calls WHERE job_id=$1`, jobID).Scan(&task, &activation); err != nil || task != "offline-image-task" || activation != current.ID {
			t.Fatalf("wrong persisted task: %s %s %v", task, activation, err)
		}
		markup := "100"
		edit := models.PriceDraftInput{
			SnapshotID: current.PriceSource.SnapshotID, ModelID: "raw", Capability: "image_generation", ExpectedVersion: 2, MarkupPercent: &markup, ReusePriceSource: true,
		}
		if _, err := catalog.SaveOperatorPriceDraft(ctx, operator, platformID, edit); !errors.Is(err, models.ErrPriceDraftConflict) {
			t.Fatalf("a draft-only write must not reprice a published model: %v", err)
		}
		edit.ApplyToPublished = true
		wrongSource := edit
		wrongSource.SnapshotID = "95000000-0000-4000-8000-000000000020"
		if _, err := catalog.SaveOperatorPriceDraft(ctx, operator, platformID, wrongSource); !errors.Is(err, models.ErrPriceDraftConflict) {
			t.Fatalf("live reprice accepted a different source: %v", err)
		}
		next, err := catalog.SaveOperatorPriceDraft(ctx, operator, platformID, edit)
		if err != nil || next.PublicModelID != platformID || next.Version != 3 || next.Rule.PerRequest != "2.000000" {
			t.Fatalf("live repricing: %+v %v", next, err)
		}
		nextPrice := next.VersionID
		newActivation, err := models.ReadActivation(ctx, pool, platformID, time.Now())
		if err != nil || newActivation.ID == current.ID || newActivation.Price.ID != nextPrice || newActivation.MaxPoints != "2.000000" ||
			string(newActivation.Constraints) != string(current.Constraints) || newActivation.CredentialScope != current.CredentialScope {
			t.Fatalf("new contract not current: %+v %v", newActivation, err)
		}
		if got := request("GET", "/api/v1/models/"+platformID, "", 200); !strings.Contains(got, `"max_points":"2.000000"`) || strings.Contains(got, "1024x1024") {
			t.Fatalf("public price or parameters not updated correctly: %s", got)
		}
		if q, err := models.NewPublicStore(pool).CreateQuote(ctx, user, platformID, json.RawMessage(`{"n":1}`)); err != nil || q.QuotedPoints != "2.000000" {
			t.Fatalf("new quote did not use new price: %+v %v", q, err)
		}
		if retry, err := catalog.SaveOperatorPriceDraft(ctx, operator, platformID, edit); err != nil || retry.VersionID != nextPrice {
			t.Fatalf("same save did not replay: %+v %v", retry, err)
		}
		staleMarkup := "200"
		edit.MarkupPercent = &staleMarkup
		if _, err := catalog.SaveOperatorPriceDraft(ctx, operator, platformID, edit); !errors.Is(err, models.ErrPriceDraftConflict) {
			t.Fatalf("stale edit overwrote the active price: %v", err)
		}
		if verified != 0 {
			t.Fatalf("repricing unexpectedly checked upstream visibility: %d", verified)
		}

		statusPath := "/v1/images/generations/" + jobID
		if denied := call("GET", statusPath, other.Secret, ""); denied.Code != 404 || media.reads != 0 || ledger.calls != 0 {
			t.Fatalf("unrelated key read: %d %s", denied.Code, denied.Body.String())
		}
		for range 2 {
			if got := call("GET", statusPath, issued.Secret, ""); got.Code != 200 || !strings.Contains(got.Body.String(), `"status":"succeeded"`) {
				t.Fatalf("status lookup: %d %s", got.Code, got.Body.String())
			}
		}
		var status, charged, priceID string
		if err := pool.QueryRow(ctx, `SELECT j.status,j.charged_points::text,j.price_version_id::text,c.dispatch_activation_id::text
			FROM generation_jobs j JOIN upstream_calls c ON c.job_id=j.id WHERE j.id=$1`, jobID).Scan(&status, &charged, &priceID, &activation); err != nil ||
			status != "succeeded" || charged != "1.200000" || priceID != current.Price.ID || activation != current.ID || media.calls != 1 || media.reads != 1 || ledger.calls != 1 {
			t.Fatalf("historical job changed or observed twice: %s %s %s %s; submit=%d read=%d ledger=%d; %v", status, charged, priceID, activation, media.calls, media.reads, ledger.calls, err)
		}
	})
	t.Run("manual addition and repricing without catalog", func(t *testing.T) {
		const scope, upstream = "channel:manual-offline", "manual-image-offline"
		checked := 0
		manual := models.NewCatalogStore(pool).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithAICostVisibility(func(_ context.Context, gotScope, gotModel string) error {
			if gotScope != scope || gotModel != upstream {
				t.Fatalf("manual target: %s/%s", gotScope, gotModel)
			}
			checked++
			return nil
		})
		input := models.ManualAICostModel{ModelID: upstream, Protocol: "openai_images", BillingGroup: "g", BillingUnit: "request", UpstreamUSD: "1", MarkupPercent: "0"}
		first, err := manual.SaveManualAICostModel(ctx, operator, scope, input)
		if err != nil || first.PublicModelID != models.ChannelModelID(scope, upstream) || first.Version != 1 || first.Rule.PerRequest != "1.000000" {
			t.Fatalf("manual create: %+v %v", first, err)
		}
		second, err := manual.SaveManualAICostModel(ctx, operator, scope, input)
		if err != nil || second.VersionID != first.VersionID || second.Source.SnapshotID != first.Source.SnapshotID {
			t.Fatalf("manual replay: %+v %v", second, err)
		}
		markup := "20"
		edit := models.PriceDraftInput{SnapshotID: first.Source.SnapshotID, ModelID: upstream, Capability: "image_generation", ExpectedVersion: 1, MarkupPercent: &markup, ReusePriceSource: true}
		next, err := manual.SaveOperatorPriceDraft(ctx, operator, first.PublicModelID, edit)
		if err != nil || next.Version != 2 || next.Source.SnapshotID != first.Source.SnapshotID || next.Rule.PerRequest != "1.200000" {
			t.Fatalf("manual reprice: %+v %v", next, err)
		}
		if checked != 2 {
			t.Fatalf("visibility checks=%d", checked)
		}
		listed, err := manual.ListOperatorOfferings(ctx, operator, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range listed {
			if item.PublicID != first.PublicModelID {
				continue
			}
			found = item.ManualSource && item.Version == 2 && item.SourceSnapshotID == first.Source.SnapshotID
		}
		if !found {
			t.Fatal("manual platform identity and new price not present in operator list")
		}
		var original string
		if err := pool.QueryRow(ctx, `SELECT pricing_rule->>'per_request' FROM price_versions WHERE id=$1`, first.VersionID).Scan(&original); err != nil || original != "1.000000" {
			t.Fatalf("historical price changed: %s %v", original, err)
		}
		request("PUT", "/api/v1/admin/model-capability-templates/"+first.PublicModelID,
			strings.ReplaceAll(payload, "preserved-public-id", first.PublicModelID), 200)
		var wait float64
		if err := pool.QueryRow(ctx, `SELECT GREATEST(EXTRACT(EPOCH FROM effective_at-clock_timestamp()),0)::float8 FROM price_versions WHERE id=$1`, next.VersionID).Scan(&wait); err != nil || wait > 2 {
			t.Fatalf("manual price boundary: %v %v", wait, err)
		}
		time.Sleep(time.Duration(wait*float64(time.Second)) + 20*time.Millisecond)
		if err := manual.SetOperatorOfferingEnabled(ctx, operator, first.OfferingID, true); err != nil {
			t.Fatalf("new configured model should publish without diagnostics: %v", err)
		}
		published, err := models.ReadActivation(ctx, pool, first.PublicModelID, time.Now())
		if err != nil || !strings.Contains(string(published.Constraints), `"platform_media_config_version": 1`) || checked != 2 {
			t.Fatalf("new activation did not freeze revision: %+v %v; visibility=%d", published, err, checked)
		}
		const unknown = "unconfirmed-media"
		declared := manual.WithAICostVisibility(func(_ context.Context, gotScope, gotModel string) error {
			if gotScope != scope || gotModel != unknown {
				t.Fatalf("unexpected unconfirmed model identity: %s/%s", gotScope, gotModel)
			}
			return nil
		})
		unpriced, err := declared.SaveManualAICostModel(ctx, operator, scope, models.ManualAICostModel{ModelID: unknown, Protocol: "openai_images", BillingGroup: "g", MarkupPercent: "15"})
		if err != nil || unpriced.Rule.Unit != "tiered" {
			t.Fatalf("store unconfirmed model without a fixed rate: %+v %v", unpriced, err)
		}
		request("PUT", "/api/v1/admin/model-capability-templates/"+unpriced.PublicModelID,
			strings.ReplaceAll(payload, "preserved-public-id", unpriced.PublicModelID), 200)
		probe := generation.Service{DB: pool, DisableModelImports: true, Exits: map[string]generation.UpstreamClients{scope: {Media: &catalogFreeMedia{t: t}}}}
		options, err := probe.ConfiguredProbeOptions(ctx, unpriced.PublicModelID, "")
		if err != nil || !strings.Contains(strings.Join(options.Modes, ","), "image_generation") {
			t.Fatalf("configured diagnosis must not require a fixed price: %+v %v", options, err)
		}
		if _, err := probe.PlanConfiguredProbe(ctx, unpriced.PublicModelID, "", "image_generation", generation.ConfiguredProbeInput{
			TemplateVersion: options.TemplateVersion, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"fixture"`)},
		}); err != nil {
			t.Fatalf("build diagnostic request from the saved configuration: %v", err)
		}
		if err := declared.SetOperatorOfferingEnabled(ctx, operator, unpriced.OfferingID, true); err != nil {
			t.Fatalf("unpriced media could not be listed: %v", err)
		}
		if _, err := models.ReadActivation(ctx, pool, unpriced.PublicModelID, time.Now()); !errors.Is(err, models.ErrActivationConfiguration) {
			t.Fatalf("unpriced media became executable: %v", err)
		}
	})
}

type catalogFreeMedia struct {
	generation.MediaUpstream
	t     *testing.T
	calls int
	reads int
}

func (m *catalogFreeMedia) CreateImage(_ context.Context, payload json.RawMessage) (aicost.ImageResult, error) {
	m.calls++
	var fields struct {
		Model string
		N     int
		Size  string
	}
	if err := json.Unmarshal(payload, &fields); err != nil || fields.Model != "raw" || fields.N != 1 || fields.Size != "" {
		m.t.Fatalf("unexpected mock adapter payload: %s (%v)", payload, err)
	}
	return aicost.ImageResult{TaskID: "offline-image-task", RequestID: "offline-request", Status: "processing"}, nil
}

func (m *catalogFreeMedia) GetImageStatus(_ context.Context, id string) (aicost.ImageResult, error) {
	m.reads++
	if id != "offline-image-task" {
		m.t.Fatalf("unexpected original task: %s", id)
	}
	return aicost.ImageResult{TaskID: id, Status: "succeeded"}, nil
}

type catalogFreeLedger struct {
	t     *testing.T
	calls int
}

func (l *catalogFreeLedger) ReconcileUsage(_ context.Context, request, model string) (aicosttest.UsageSummary, error) {
	l.calls++
	if request != "offline-request" || model != "raw" {
		l.t.Fatalf("unexpected old ledger lookup: %s %s", request, model)
	}
	return aicosttest.UsageSummary{QuotaPerUSD: big.NewInt(500000), USD: big.NewRat(1, 4), ConsumeUSD: big.NewRat(1, 4), RefundUSD: big.NewRat(0, 1), LogCount: 1}, nil
}
