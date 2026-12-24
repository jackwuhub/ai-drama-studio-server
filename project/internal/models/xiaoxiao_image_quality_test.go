package models

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoImageQualityPublication(t *testing.T) {
	const id = "95000000-0000-4000-8000-000000000001"
	const model = "gpt-image-2.6"
	const upstream = `{"currency":"CNY","count":1,"data":[{"id":"gpt-image-2.6","category":"image","endpoint":"/v1/images/generations · /v1/images/edits","billing_mode":"per_request","pricing_cny":"¥0.00439/次","parameters":{"model":"gpt-image-2.6","prompt":"必填","n":"1-4","response_format":"url / b64_json","size":"1024x1024","quality":"standard / high"}}]}`
	snapshot, err := ImportXiaoxiaoSnapshot([]byte(upstream), XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw := snapshot.Models[model]
	if !slices.Equal(XiaoxiaoImageQualityOptions(model, raw), []string{"standard", "high"}) || len(XiaoxiaoImageQualityOptions("other-model", raw)) != 0 {
		t.Fatal("quality evidence is missing or not bound to exact model")
	}
	for _, replacement := range []string{"only prose", "standard / high 等", "standard / standard", "standard / website"} {
		unsupported := strings.ReplaceAll(string(raw), "standard / high", replacement)
		if len(XiaoxiaoImageQualityOptions(model, []byte(unsupported))) != 0 {
			t.Fatalf("non-enum evidence accepted: %q", replacement)
		}
	}
	legacy := json.RawMessage(`{"model_name":"gpt-image-2.6","catalog_provider":"xiaoxiao","parameters":{"model":"gpt-image-2.6","quality":"high"}}`)
	c := activationCandidate{OfferingID: id, PriceID: id, Scope: XiaoxiaoCatalogScope, UpstreamModel: model, Capability: "image_generation"}
	rule := pricing.Rule{Unit: pricing.Request, PerRequest: "2.5"}
	for _, tc := range []struct {
		name, field, fallback string
		catalog               json.RawMessage
		valid, optional       bool
	}{
		{"default", `{"name":"quality","type":"enum","required":true,"options":["standard","high"],"default":"high"}`, "high", raw, true, true},
		{"required", `{"name":"quality","type":"enum","required":true,"options":["high"]}`, "", raw, true, false},
		{"optional", `{"name":"quality","type":"enum","options":["high"]}`, "", raw, true, true},
		{"bad value", `{"name":"quality","type":"enum","options":["hd"]}`, "", raw, false, false},
		{"bad default", `{"name":"quality","type":"enum","options":["high"],"default":"standard"}`, "", raw, false, false},
		{"legacy", `{"name":"quality","type":"enum","options":["high"]}`, "", legacy, false, false},
		{"transport", `{"name":"response_format","type":"enum","options":["url"]}`, "", raw, false, false},
		{"codec", `{"name":"output_format","type":"enum","options":["png"]}`, "", raw, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := PriceSource{ModelID: model, Provider: xiaoxiaoPriceProvider, BillingMode: BillingResponseUsage, Specification: tc.catalog}
			next := CurrentConfiguration{Revision: 8, Specification: []byte(`{"schema_version":1,"operator_request_protocol":"openai_images","capabilities":[{"id":"image_generation","adapter":"openai_image","parameters":[` + tc.field + `]}]}`)}
			p, err := prepareXiaoxiaoExecution(c, next, source, rule)
			if !tc.valid {
				var blocked *ActivationBlocker
				if !errors.As(err, &blocked) {
					t.Fatalf("expected activation blocker, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			p.Activation.ID = id
			q, err := activationQuoteContract(p.Activation)
			spec := q.AllowedParameters["quality"]
			if err != nil || q.FixedMaximum != 1 || q.PlatformMaximum != 1 || p.Activation.MaxPoints != "2.500000" ||
				spec.Optional != tc.optional || spec.Default != tc.fallback || q.AllowedParameters["n"].Maximum != 1 {
				t.Fatalf("unexpected frozen quote %+v: %v", q, err)
			}
			for input, valid := range map[string]bool{
				`{"n":1,"size":"1024x1024"}`:                  tc.optional,
				`{"n":1,"size":"1024x1024","quality":"high"}`: true,
				`{"n":2,"size":"1024x1024","quality":"high"}`: false,
				`{"n":1,"size":"1024x1024","quality":"hd"}`:   false,
			} {
				b, err := pricing.DeriveBounds(q, p.Activation.Price, []byte(input))
				if (err == nil) != valid || valid && (b.Expected.Requests != 1 || b.Maximum.Requests != 1) {
					t.Fatalf("quote for %s: %+v %v", input, b, err)
				}
			}
			item := PublicModel{Capability: "image_generation", OfferingID: id}
			item.Price.Unit, item.Price.MaxPoints = string(pricing.Request), p.Activation.MaxPoints
			item.API = apiCapabilities(item.Capability, p.Activation.Constraints)
			_ = json.Unmarshal(p.params, &item.Parameters)
			projectPublicCapabilities(&item, p.Activation.Constraints, false)
			quality, ok := item.Parameters["quality"].(map[string]any)
			fallback, _ := quality["default"].(string)
			if !ok || quality["required"] != !tc.optional || fallback != tc.fallback || item.Parameters["output_format"] != nil || item.Parameters["response_format"] != nil {
				t.Fatalf("unexpected public parameters: %+v", item.Parameters)
			}
		})
	}
}

func TestXiaoxiaoImageReferenceModesFollowSavedTemplate(t *testing.T) {
	const model = "gpt-image-2.6"
	const upstream = `{"currency":"CNY","count":1,"data":[{"id":"gpt-image-2.6","category":"image","endpoint":"/v1/images/generations · /v1/images/edits","billing_mode":"per_request","pricing_cny":"¥0.00439/次","parameters":{"model":"gpt-image-2.6","prompt":"必填","n":"1","response_format":"url","size":"1024x1024"}}]}`
	snapshot, err := ImportXiaoxiaoSnapshot([]byte(upstream), XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, input    string
		generate, edit bool
	}{
		{"off", "", true, false},
		{"optional", `{"name":"images","required":false,"max_count":1,"max_bytes":10000,"mime_types":["image/png"]}`, true, true},
		{"required", `{"name":"images","required":true,"max_count":1,"max_bytes":10000,"mime_types":["image/png"]}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := activationCandidate{UpstreamModel: model, Capability: "image_generation", Scope: XiaoxiaoCatalogScope}
			source := PriceSource{ModelID: model, Provider: xiaoxiaoPriceProvider, BillingMode: BillingXiaoxiaoStatement,
				XiaoxiaoStatementMarkup: "10", Specification: snapshot.Models[model]}
			next := CurrentConfiguration{Specification: []byte(`{"schema_version":1,"operator_request_protocol":"openai_images","capabilities":[{"id":"image_generation","adapter":"openai_image","inputs":[` + tc.input + `]}]}`)}
			prepared, err := prepareXiaoxiaoExecution(candidate, next, source, pricing.Rule{Unit: pricing.Request, PerRequest: "0.004829"})
			if err != nil {
				t.Fatal(err)
			}
			prepared.Activation.CurrentConfiguration = true
			if prepared.Activation.SupportsDispatchRoute("image_generation", "image_generation") != tc.generate ||
				prepared.Activation.SupportsDispatchRoute("image_edit", "image_edit") != tc.edit {
				t.Fatalf("runtime modes differ from saved settings: %s", prepared.Activation.Constraints)
			}
		})
	}
}
