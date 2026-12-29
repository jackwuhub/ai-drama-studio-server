package models

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoManualPlatformTerms(t *testing.T) {
	for _, tc := range []struct {
		model, adapter, id string
		rule               pricing.Rule
	}{
		{"glm-5.3-flash", "openai_chat", "text_chat", pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "2", Per1000000Output: "4", Per1000000CacheRead: "2", Per1000000CacheWrite: "2"}},
		{"gpt-image-2.6", "openai_image", "image_generation", pricing.Rule{Unit: pricing.Request, PerRequest: "2"}},
		{"h3-video", "aicost_video", "video_generation", pricing.Rule{Unit: pricing.Second, PerSecond: "0.2"}},
	} {
		t.Run(tc.model, func(t *testing.T) {
			t.Setenv("XIAOXIAO_MEDIA_HOSTS", "media.example.net")
			protocol, capability, _ := xiaoxiaoLegacyPriceProtocol(tc.model)
			terms, err := xiaoxiaoOperatorTerms(PriceSource{ModelID: tc.model, Specification: json.RawMessage(`{"model_name":"` + tc.model + `","catalog_provider":"xiaoxiao"}`)}, capability, tc.rule)
			if err != nil {
				t.Fatal(err)
			}
			var source PriceSource
			if err := json.Unmarshal(terms.UpstreamReference, &source); err != nil || source.AICostBilling != nil || source.BillingMode != BillingResponseUsage {
				t.Fatalf("unexpected source: %+v (%v)", source, err)
			}
			terms.Specification = []byte(`{"schema_version":1,"operator_request_protocol":"` + protocol + `","capabilities":[{"id":"` + tc.id + `","adapter":"` + tc.adapter + `"}]}`)
			c := activationCandidate{UpstreamModel: tc.model, Capability: capability, Scope: XiaoxiaoCatalogScope, PriceID: "95000000-0000-4000-8000-000000000001"}
			c.OfferingID = c.PriceID
			prepared, err := prepareXiaoxiaoExecution(c, terms, source, tc.rule)
			if err != nil {
				t.Fatal(err)
			}
			prepared.Activation.ID = c.PriceID
			if _, err := activationValidationContract(prepared.Activation); err != nil {
				t.Fatal(err)
			}
			caps := apiCapabilities(capability, prepared.Activation.Constraints)
			if len(caps) != 1 || caps[0].Protocol != protocol || caps[0].Streaming || caps[0].Async != (tc.rule.Unit == pricing.Second) ||
				bytes.Contains(prepared.Activation.Constraints, []byte("aicost_billing")) {
				t.Fatalf("unexpected constraints or capabilities: %s %+v", prepared.Activation.Constraints, caps)
			}
			if tc.rule.Unit == pricing.Second {
				terms.Specification = []byte(`{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"resolution","type":"enum","options":["720p"]}]}]}`)
				if _, err := prepareXiaoxiaoExecution(c, terms, source, tc.rule); err == nil {
					t.Fatal("accepted a video resolution without matching price")
				}
			}
		})
	}
}

func TestXiaoxiaoConfigurationProjectsOnlyExecutableOptions(t *testing.T) {
	const id = "95000000-0000-4000-8000-000000000001"
	prepare := func(t *testing.T, model, adapter, capabilityID, fields string, rule pricing.Rule) (preparedActivation, error) {
		t.Helper()
		protocol, capability, _ := xiaoxiaoLegacyPriceProtocol(model)
		source := PriceSource{ModelID: model, Provider: xiaoxiaoPriceProvider, BillingMode: BillingResponseUsage}
		c := activationCandidate{OfferingID: id, PriceID: id, Scope: XiaoxiaoCatalogScope, UpstreamModel: model, Capability: capability}
		next := CurrentConfiguration{Revision: 4, Specification: []byte(`{"schema_version":1,"operator_request_protocol":"` + protocol + `","capabilities":[{"id":"` + capabilityID + `","adapter":"` + adapter + `","parameters":[` + fields + `]}]}`)}
		p, err := prepareXiaoxiaoExecution(c, next, source, rule)
		p.Activation.ID = id
		return p, err
	}
	t.Run("video duration choices and portrait defaults are quotable", func(t *testing.T) {
		const video = `{"name":"duration_seconds","type":"integer","allowed_values":[30,4,18],"default":18},{"name":"aspect_ratio","type":"enum","options":["9:16","1:1"],"default":"9:16"}`
		rule := pricing.Rule{Unit: pricing.Second, PerSecond: "0.2"}
		p, err := prepare(t, "h3-video", "aicost_video", "video_generation", video, rule)
		if err != nil || p.Activation.MaxPoints != "6.000000" {
			t.Fatalf("activation: %+v %v", p.Activation, err)
		}
		q, err := activationQuoteContract(p.Activation)
		if err != nil || q.AllowedParameters["count"].Default != "18" || q.AllowedParameters["aspect_ratio"].Default != "9:16" {
			t.Fatalf("quote contract: %+v %v", q, err)
		}
		for input, valid := range map[string]bool{
			`{"count":4,"resolution":"480p","aspect_ratio":"1:1"}`:   true,
			`{"count":30,"resolution":"480p","aspect_ratio":"9:16"}`: true,
			`{"count":19,"resolution":"480p","aspect_ratio":"9:16"}`: true,
			`{"count":18,"resolution":"720p","aspect_ratio":"9:16"}`: false,
			`{"count":18,"resolution":"480p","aspect_ratio":"16:9"}`: false,
		} {
			if b, err := pricing.DeriveBounds(q, p.Activation.Price, []byte(input)); (err == nil) != valid || valid && b.Maximum.Seconds != b.Expected.Seconds {
				t.Fatalf("quote %s: %+v %v", input, b, err)
			}
		}
		for _, invalid := range []string{
			`{"name":"duration_seconds","type":"integer","minimum":3}`,
			`{"name":"duration_seconds","type":"integer","maximum":31}`,
			`{"name":"duration_seconds","type":"integer","minimum":4,"maximum":30,"step":3,"default":31}`,
			`{"name":"duration_seconds","type":"integer","allowed_values":[4,4]}`,
			`{"name":"aspect_ratio","type":"enum","options":["adaptive"]}`,
			`{"name":"resolution","type":"enum","options":["480p","720p"]}`,
		} {
			if _, err := prepare(t, "h3-video", "aicost_video", "video_generation", invalid, rule); err == nil {
				t.Errorf("enabled unsupported configuration %s", invalid)
			}
		}
		p, err = prepare(t, "h3-video", "aicost_video", "video_generation", `{"name":"duration_seconds","type":"integer","minimum":16,"maximum":26,"step":4}`, rule)
		q, qErr := activationQuoteContract(p.Activation)
		count := q.AllowedParameters["count"]
		if err != nil || qErr != nil || q.FixedMaximum != 26 || p.Activation.MaxPoints != "5.200000" ||
			!count.AcceptsNumber(17) || !count.AcceptsNumber(26) || count.AcceptsNumber(27) ||
			!slices.Equal(count.Shortcuts, []uint64{16, 20, 24}) {
			t.Fatalf("stepped range: %+v %+v %v %v", p.Activation, q, err, qErr)
		}
	})
	t.Run("image choices preserve one request price and public default", func(t *testing.T) {
		p, err := prepare(t, "gpt-image-2.6", "openai_image", "image_generation", `{"name":"size","type":"enum","options":["1024x1024","1536x1024","2048x2048"],"default":"1536x1024"}`, pricing.Rule{Unit: pricing.Request, PerRequest: "2.5"})
		if err != nil {
			t.Fatal(err)
		}
		q, err := activationQuoteContract(p.Activation)
		if err != nil || q.AllowedParameters["size"].Default != "1536x1024" || len(q.AllowedParameters["size"].Values) != 3 || p.Activation.MaxPoints != "2.500000" {
			t.Fatalf("image quote: %+v %v", q, err)
		}
		item := PublicModel{Capability: "image_generation", OfferingID: id}
		item.Price.Unit, item.Price.MaxPoints = string(pricing.Request), p.Activation.MaxPoints
		item.API = apiCapabilities(item.Capability, p.Activation.Constraints)
		_ = json.Unmarshal(p.params, &item.Parameters)
		projectPublicCapabilities(&item, p.Activation.Constraints, false)
		size, ok := item.Parameters["size"].(map[string]any)
		if !ok || size["default"] != "1536x1024" || size["required"] != false {
			t.Fatalf("public parameters: %+v", item.Parameters)
		}
	})
	t.Run("text narrows cap and applies defaults without enabling streaming", func(t *testing.T) {
		rule := pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "1000", Per1000000Output: "2000", Per1000000CacheRead: "1000", Per1000000CacheWrite: "1000"}
		p, err := prepare(t, "glm-5.3-flash", "openai_chat", "text_chat", `{"name":"max_output_tokens","type":"integer","maximum":256,"default":64},{"name":"temperature","type":"number","minimum":0.1,"maximum":0.7,"default":0.3}`, rule)
		if err != nil || !bytes.Contains(p.Activation.Constraints, []byte(`"activation_max_output_tokens":256`)) ||
			!bytes.Contains(p.Activation.Constraints, []byte(`"platform_text_default_output_tokens":64`)) ||
			!bytes.Contains(p.Activation.Constraints, []byte(`"xiaoxiao_text_temperature_default":0.3`)) {
			t.Fatalf("text contract: %s %v", p.Activation.Constraints, err)
		}
		for _, invalid := range []string{
			`{"name":"max_output_tokens","type":"integer","maximum":0}`,
			`{"name":"max_output_tokens","type":"integer","maximum":256,"default":257}`,
			`{"name":"temperature","type":"number","minimum":-0.1}`,
			`{"name":"temperature","type":"number","maximum":2.1}`,
		} {
			if _, err := prepare(t, "glm-5.3-flash", "openai_chat", "text_chat", invalid, rule); err == nil {
				t.Errorf("enabled unsupported configuration %s", invalid)
			}
		}
	})
}

func TestXiaoxiaoTextImageInputUsesPlatformConfiguration(t *testing.T) {
	t.Setenv("XIAOXIAO_MEDIA_HOSTS", "media.example.net")
	const id = "95000000-0000-4000-8000-000000000001"
	rule := pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "2", Per1000000Output: "4", Per1000000CacheRead: "2", Per1000000CacheWrite: "2"}
	source := PriceSource{Provider: xiaoxiaoPriceProvider, ModelID: "glm-5.3-flash", BillingMode: BillingResponseUsage}
	candidate := activationCandidate{OfferingID: id, PriceID: id, Scope: XiaoxiaoCatalogScope, UpstreamModel: source.ModelID, Capability: "text"}
	config := CurrentConfiguration{Revision: 1, Specification: []byte(`{"schema_version":1,"operator_request_protocol":"openai_chat","capabilities":[{"id":"text_chat","adapter":"openai_chat","parameters":[{"name":"prompt","type":"text"}],"inputs":[{"name":"images","label":"参考图片","required":false,"max_count":2,"max_bytes":4096,"mime_types":["image/png"]}]}]}`)}
	prepared, err := prepareXiaoxiaoExecution(candidate, config, source, rule)
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Images map[string]TextImageInput `json:"platform_text_images"`
	}
	if json.Unmarshal(prepared.Activation.Constraints, &contract) != nil || contract.Images["openai_chat"].MaxCount != 2 {
		t.Fatalf("missing configured image input: %s", prepared.Activation.Constraints)
	}
}
