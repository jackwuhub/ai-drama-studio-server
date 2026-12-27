package models

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAICostPlatformImageProjection(t *testing.T) {
	const offering = "95000000-0000-4000-8000-000000000001"
	c := activationCandidate{OfferingID: offering, PublicID: offering, Scope: AICostCatalogScope, UpstreamModel: "stage-three-same-model", Name: "stage-three-same-model", Capability: "image_generation"}
	spec := []byte(`{"schema_version":1,"model_id":"stage-three-same-model","platform_owned":true,"capabilities":[{"id":"image_generation","label":"图片生成","adapter":"openai_image","parameters":[{"name":"prompt","type":"text","label":"提示词"}]}],"channel_mapping":{"version":1,"request_fields":{"prompt":"text"},"submit_fields":{"image_url":"/result/image"}},"operator_request_protocol":"openai_images"}`)
	next, err := PlatformPriceTerms(CurrentConfiguration{OfferingID: offering, Specification: spec}, pricing.Rule{Unit: pricing.Request, PerRequest: "2.5"}, offering, c.UpstreamModel)
	if err != nil {
		t.Fatal(err)
	}
	var source PriceSource
	if err := json.Unmarshal(next.UpstreamReference, &source); err != nil {
		t.Fatal(err)
	}
	prepared, err := deriveCurrentConfiguration(c, CurrentConfiguration{}, next, false, true, source)
	if err != nil || !prepared.HasPublicationContract() {
		t.Fatalf("projection: %+v (%v)", prepared, err)
	}
	if _, ok := reviewedPublicModelWithUpscale(c.OfferingID, c.PublicID, c.Name, c.Description, c.Capability, prepared.PublicParameters,
		prepared.BillingUnit, prepared.PublicPriceRule, prepared.MaxPoints, ""); !ok {
		t.Fatalf("invalid public projection: %s %s %s %s", prepared.PublicParameters, prepared.BillingUnit, prepared.PublicPriceRule, prepared.MaxPoints)
	}
}

func TestPlatformOwnedSpecification(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		owned bool
	}{
		{`{"schema_version":1,"platform_owned":true}`, true},
		{`{"schema_version":1}`, false},
		{`null`, false},
		{`{`, false},
	} {
		if got := platformOwnedSpecification([]byte(tc.raw)); got != tc.owned {
			t.Errorf("owned = %v, want %v", got, tc.owned)
		}
	}
}

func TestSavedXiaoxiaoVideoUsesOnlyOperatorParameters(t *testing.T) {
	t.Setenv("XIAOXIAO_MEDIA_HOSTS", "media.example.net")
	const id = "95000000-0000-4000-8000-000000000001"
	c := activationCandidate{OfferingID: id, PriceID: id, Scope: XiaoxiaoCatalogScope,
		UpstreamModel: "h3-video", Capability: "video_generation"}
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "0.2"}
	// This older saved template has no platform_owned marker. The selected
	// values intentionally differ from the historical supplier specification.
	next := CurrentConfiguration{
		Specification: []byte(`{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text","required":true},{"name":"duration_seconds","type":"integer","allowed_values":[5,10,45]},{"name":"resolution","type":"enum","options":["1440p"]}]}]}`),
		PricingRule:   []byte(`{"unit":"second","per_second":"0.2"}`),
	}
	source := PriceSource{Provider: xiaoxiaoPriceProvider, ModelID: c.UpstreamModel}
	p, err := prepareOperatorExecution(c, next, source, true)
	if err != nil {
		t.Fatal(err)
	}
	p.Activation.ID = id
	q, err := activationQuoteContract(p.Activation)
	if err != nil {
		t.Fatal(err)
	}
	for _, seconds := range []int{5, 7, 44, 45} {
		raw := []byte(fmt.Sprintf(`{"count":%d,"resolution":"1440p"}`, seconds))
		if _, err := pricing.DeriveBounds(q, p.Activation.Price, raw); err != nil {
			t.Errorf("operator-configured %ds rejected: %v", seconds, err)
		}
	}
	if _, err := pricing.DeriveBounds(q, p.Activation.Price, []byte(`{"count":46,"resolution":"1440p"}`)); err == nil {
		t.Error("accepted duration outside operator range")
	}
	if q.Unit != rule.Unit || len(q.ParameterPairs) != 0 {
		t.Fatalf("unexpected supplier-derived restrictions: %+v", q)
	}
}

// An optional read-only audit of the locally restored catalog.
func TestPlatformCompileSavedPublished(t *testing.T) {
	dsn := os.Getenv("PLATFORM_CONFIG_TEST_DSN")
	if dsn == "" {
		t.Skip("set PLATFORM_CONFIG_TEST_DSN to audit a local database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rows, err := pool.Query(ctx, `SELECT id::text,capability,coalesce(channel_scope,''),upstream_model_id
		FROM public.model_offerings WHERE status='published' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	type item struct{ id, capability, scope, model string }
	var items []item
	for rows.Next() {
		var i item
		if err := rows.Scan(&i.id, &i.capability, &i.scope, &i.model); err != nil {
			t.Fatal(err)
		}
		items = append(items, i)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, i := range items {
		current, err := ReadCurrentConfiguration(ctx, pool, i.id)
		if err != nil {
			t.Errorf("%s read: %v", i.id, err)
			continue
		}
		var spec map[string]json.RawMessage
		if json.Unmarshal(current.Specification, &spec) != nil || spec == nil {
			t.Errorf("%s missing specification", i.id)
			continue
		}
		spec["platform_owned"] = json.RawMessage(`true`)
		next := current
		next.Specification, _ = json.Marshal(spec)
		var source PriceSource
		if json.Unmarshal(current.UpstreamReference, &source) != nil {
			t.Errorf("%s missing source", i.id)
			continue
		}
		c := activationCandidate{OfferingID: i.id, Capability: i.capability, Scope: i.scope, UpstreamModel: i.model}
		if _, err := preparePlatformExecution(c, current, next, source); err != nil {
			t.Errorf("%s (%s): %v", i.id, i.capability, err)
		}
	}
	t.Logf("audited %d published configurations", len(items))
}
