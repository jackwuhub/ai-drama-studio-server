package models

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/videoduration"
)

func TestActivationConfigurationDoesNotRequireReviewEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, capability, raw, max string
		rule                       pricing.Rule
	}{
		{"token", "text", aicostTextPricingSpec + `,"supported_endpoint_types":["openai"]}`, "", pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "1", Per1000Output: "2"}},
		{"messages", "text", aicostTextPricingSpec + `,"supported_endpoint_types":["anthropic"]}`, "", pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "1", Per1000Output: "2"}},
		{"dynamic", "text", aicostTextPricingSpec + `,"supported_endpoint_types":["openai"],"billing_mode":"tiered_expr","billing_expr":"p*0.5"}`, "", pricing.Rule{Unit: pricing.Tiered}},
		{"image", "image_generation", `{"model_name":"test","model_type":"image","quota_type":1,"model_price":0.01,"enable_groups":["g"],"group_ratios":{"g":1},"supported_endpoint_types":["image-generation"]}`, "0.072000", pricing.Rule{Unit: pricing.Request, PerRequest: "0.072"}},
		{"video", "video_generation", `{"model_name":"test","model_type":"video","quota_type":1,"model_price":0.02,"enable_groups":["g"],"group_ratios":{"g":1},"video_billing_unit":"second","supported_endpoint_types":["openai-video"]}`, "2.160000", pricing.Rule{Unit: pricing.Second, PerSecond: "0.144"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			price := PriceSource{Provider: "aicost", ModelID: "test", PriceMultiplier: "1", Specification: json.RawMessage(tc.raw),
				AICostBilling: &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "7.2", MarkupPercent: "0"}}
			endpoint, constraints, params, rule, max, err := activationConfiguration(tc.capability, AICostPrimaryScope, price, tc.rule)
			if err != nil || max != tc.max || endpoint == "" || !safeReviewedParameters(params) || !validPublicCopy("Example", "", rule) {
				t.Fatalf("endpoint=%q params=%s rule=%q max=%q err=%v", endpoint, params, rule, max, err)
			}
			var config map[string]json.RawMessage
			if err := json.Unmarshal(constraints, &config); err != nil || config["aicost_billing"] == nil || config["test_passed"] != nil || config["usage_reconciled"] != nil {
				t.Fatalf("unexpected activation provenance: %s (%v)", constraints, err)
			}
			if (tc.name == "messages") != (string(config["text_wire_protocols"]) == `["anthropic_messages"]`) {
				t.Fatalf("incorrect wire protocol: %s", constraints)
			}
		})
	}
}

func TestDocumentedVideoCatalogTagIsNotChatProtocol(t *testing.T) {
	for _, tc := range []struct {
		id      string
		allowed bool
	}{
		{"seedance2.5-full-720p", true}, {"wan3.0-720p-3", true}, {"unrelated-video", false},
		{"seedance-2.0-lec-720p", true}, {"seedance2.0-fast-2", true},
		{"minimax-h3-768p-930-8-22", true}, {"minimax-h3-other", false},
		// Real /v1/videos evidence exists only for the 480p variant.
		{"kling-4.5-1080p", false}, {"kling-4.5-480p", true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			source := PriceSource{Provider: "aicost", ModelID: tc.id, PriceMultiplier: "1", AICostBilling: &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "7.2", MarkupPercent: "0"},
				Specification: json.RawMessage(`{"model_name":"` + tc.id + `","model_type":"video","quota_type":1,"model_price":4.3,"enable_groups":["g"],"group_ratios":{"g":1},"video_billing_unit":"request","supported_endpoint_types":["openai"]}`)}
			endpoint, constraints, _, _, maximum, err := activationConfiguration("video_generation", AICostPrimaryScope, source, pricing.Rule{Unit: pricing.Request, PerRequest: "30.96"})
			if tc.allowed != (err == nil) {
				t.Fatalf("unexpected protocol decision: %v", err)
			}
			if !tc.allowed {
				return
			}
			if endpoint != "video_generation" || maximum != "30.960000" {
				t.Fatalf("endpoint=%q estimate=%q", endpoint, maximum)
			}
			if tc.id == "seedance2.5-full-720p" {
				contract, err := loadQuoteContract(constraints, "id", pricing.Request, maximum)
				if err != nil || !reviewedVideoReference(constraints) || len(contract.AllowedParameters["resolution"].Values) != 1 || contract.AllowedParameters["resolution"].Values[0] != "720p" {
					t.Fatalf("invalid Seedance config: %s (%v)", constraints, err)
				}
			}
			if tc.id == "seedance-2.0-lec-720p" || tc.id == "seedance2.0-fast-2" {
				api := apiCapabilities("video_generation", constraints)
				if len(api) != 1 || publishedVideoImageInput(api) != (tc.id == "seedance-2.0-lec-720p") || api[0].MediaInputs["videos"] != 0 || api[0].MediaInputs["audios"] != 0 || api[0].MediaInputs["images"] > 1 {
					t.Fatalf("out-of-scope video reference capabilities for %s: %+v", tc.id, api)
				}
			}
		})
	}
}

func TestVerifiedVideoQuoteUsesRequestSecondsOnlyForPerSecondPricing(t *testing.T) {
	for _, id := range []string{"KL-magi-2-1080p-2", "kling-4.5-480p", "seedance2.0-480p-100%", "seedance2.0-720p-100%", "seedance2.0-guanzhuan-480p", "seedance2.0-guanzhuan-720p"} {
		unit, resolution := verifiedVideoSpec(id)
		typeTag, videoUnit := `"model_type":"video",`, `,"video_billing_unit":"`+string(unit)+`"`
		if id == "KL-magi-2-1080p-2" {
			typeTag, videoUnit = `"model_type":"language",`, ""
		}
		raw := json.RawMessage(`{"model_name":"` + id + `",` + typeTag + `"quota_type":1,"model_price":1,"enable_groups":["g"],"group_ratios":{"g":1},"supported_endpoint_types":["openai"]` + videoUnit + `}`)
		billing := &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "1", MarkupPercent: "0"}
		rule, _, err := billing.lowestPricingRule(raw, "1")
		if err != nil || rule.Unit != unit {
			t.Fatalf("%s: no valid price: %v %v", id, rule, err)
		}
		source := PriceSource{Provider: "aicost", ModelID: id, Group: "g", Specification: raw, PriceMultiplier: "1", AICostBilling: billing}
		_, locked, _, _, maximum, err := activationConfiguration("video_generation", AICostPrimaryScope, source, rule)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		contract, err := parseQuoteContract(locked, "contract", unit, maximum)
		if err != nil {
			t.Fatalf("%s: invalid quote contract: %v", id, err)
		}
		if (id == "seedance-2.5-480p-2" || id == "seedance-2.5-720p-2" || id == "seedance2.5-bl-480p" || id == "seedance2.5-bl-720p" || id == "seedance2.5-wd-480p" || id == "seedance2.5-wd-720p") && !reviewedVideoReference(locked) {
			t.Fatalf("%s: invalid or overbroad contract: %v", id, err)
		}
		contract.Configured = true
		version := pricing.Version{ID: "price", OfferingID: "offering", Rule: rule}
		params := func(count uint64) []byte {
			b, _ := json.Marshal(map[string]any{"count": count, "resolution": resolution, "aspect_ratio": "16:9"})
			return b
		}
		if unit == pricing.Second && contract.AllowedParameters["count"].Minimum != 1 && (contract.AllowedParameters["count"].Minimum != videoduration.MinimumSeconds || contract.AllowedParameters["count"].Maximum != videoduration.MaximumSeconds) {
			t.Fatalf("%s: expected common 5–15 second duration: %+v", id, contract.AllowedParameters["count"])
		}
		if unit == pricing.Request && (contract.AllowedParameters["count"].Minimum != 1 || contract.AllowedParameters["count"].Maximum != 1) {
			t.Fatalf("%s: request-priced video contract must pin one request: %+v", id, contract.AllowedParameters["count"])
		}
		for _, seconds := range []uint64{1, 4, 5, 15, 16} {
			got, err := pricing.DeriveBounds(contract, version, params(seconds))
			valid := unit == pricing.Request && seconds == 1 || unit == pricing.Second && ((contract.AllowedParameters["count"].Minimum == 1 && seconds == 1) || seconds >= 5 && seconds <= 15)
			if (err == nil) != valid {
				t.Fatalf("%s seconds=%d: range validation mismatch: %+v %v", id, seconds, got, err)
			}
			if !valid {
				continue
			}
			if unit == pricing.Request && got.Expected.Requests != 1 ||
				unit == pricing.Second && (got.Expected.Seconds != seconds || got.Maximum.Seconds != seconds) {
				t.Fatalf("%s seconds=%d: quote evidence inconsistent: %+v", id, seconds, got)
			}
		}
	}
}

func TestVerifiedOpenAIImagesDoNotInheritUnmeasuredVariants(t *testing.T) {
	for _, id := range []string{"gpt-image-2-4k", "gpt-image-2.5-flare-4k", "gpt-image-2.5-sunburst-4k", "gpt-image-2.6-flare", "gpt-image-2.6-flare-4k", "gpt-image-2.6-sunburst-4k", "gpt-image-2.6-flare-max"} {
		spec := aicostModelSpec{ID: id, Type: "language", EndpointTypes: []string{"openai"}}
		_, _, params, err := imageConfiguration(spec, "image_generation")
		if id == "gpt-image-2.6-flare-max" {
			if err == nil {
				t.Fatal("unmeasured variant received an executable image contract")
			}
			continue
		}
		if err != nil || !slices.Equal(params["size"].Values, []string{verifiedOpenAIImageSize(id)}) || !slices.Equal(params["output_format"].Values, []string{"png"}) {
			t.Fatalf("unexpected measured parameters for %s: %+v %v", id, params, err)
		}
		if _, _, _, err := imageConfiguration(spec, "image_edit"); err == nil {
			t.Fatalf("unverified editing enabled for %s", id)
		}
	}
}

func TestExactGeminiImageModelsUseNativeImageAdapter(t *testing.T) {
	for _, id := range []string{"gemini-3-pro-image-preview", "gemini-3.1-flash-image-preview", "gemini-nano-banana-2.1"} {
		raw := json.RawMessage(`{"model_name":"` + id + `","model_type":"language","quota_type":1,"model_price":0.01,"enable_groups":["g"],"group_ratios":{"g":1},"supported_endpoint_types":["gemini"]}`)
		var spec aicostModelSpec
		if err := json.Unmarshal(raw, &spec); err != nil {
			t.Fatal(err)
		}
		editAllowed := id != "gemini-nano-banana-2.1"
		source := PriceSource{Provider: "aicost", ModelID: id, PriceMultiplier: "1", Specification: raw, AICostBilling: &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "7.2", MarkupPercent: "0"}}
		rule := pricing.Rule{Unit: pricing.Request, PerRequest: "0.072"}
		for _, mode := range []string{"image_generation", "image_edit"} {
			allowed := mode == "image_generation" || editAllowed
			if spec.allowsDraft(mode, "g", pricing.Request) != allowed || spec.allowsDraft(mode, "other", pricing.Request) || spec.allowsDraft(mode, "g", pricing.Token) {
				t.Fatalf("unexpected draft capability for %s (%s)", id, mode)
			}
			endpoint, constraints, public, _, maximum, err := activationConfiguration(mode, AICostPrimaryScope, source, rule)
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(constraints, &fields)
			if allowed != (err == nil) || allowed && (endpoint != mode || string(fields["image_wire_protocol"]) != `"gemini_generate_content"` ||
				string(public) != `{"n":1,"resolution":"1024x1024"}` || maximum != "0.072000") {
				t.Fatalf("%s (%s) got %s %s %s %s %v", id, mode, endpoint, constraints, public, maximum, err)
			}
		}
		configured, issue := catalogModeReadiness(spec, raw, "7.2", 500000)
		want := []string{"text_to_image"}
		if editAllowed {
			want = append(want, "image_to_image")
		}
		if !slices.Equal(configured, want) || issue != "" {
			t.Fatalf("%s got configured modes %v, issue %q", id, configured, issue)
		}
		if editAllowed {
			source.ModelID = "different-model"
			if _, _, _, _, _, err := activationConfiguration("image_edit", AICostPrimaryScope, source, rule); !errors.Is(err, ErrActivationConfiguration) {
				t.Fatalf("%s activated with a mismatched source: %v", id, err)
			}
		}
	}
}

func TestImageConfigurationSelectsWireWithoutRequiringPricing(t *testing.T) {
	spec := aicostModelSpec{ID: "gemini-3-pro-image-preview", Type: "language", EndpointTypes: []string{"gemini"}}
	contract, _, _, err := imageConfiguration(spec, "image_edit")
	if err != nil || contract["image_wire_protocol"] != "gemini_generate_content" {
		t.Fatalf("Gemini wire selection requires pricing: %v, %v", contract, err)
	}
	if spec.allowsDraft("image_edit", "g", pricing.Request) {
		t.Fatal("wire support cannot grant approval or pricing")
	}
}

func TestSeedanceDurationQuoteUsesCommonFiveToFifteenSecondRange(t *testing.T) {
	const id = "seedance2.0-example-without-range"
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "2.000000"}
	source := PriceSource{Provider: "aicost", ModelID: id, PriceMultiplier: "1",
		Specification: json.RawMessage(`{"model_name":"` + id + `","model_type":"video","quota_type":1,"model_price":0.1,"enable_groups":["g"],"group_ratios":{"g":1},"video_billing_unit":"second","supported_endpoint_types":["openai"]}`),
		AICostBilling: &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "7.2", MarkupPercent: "0"}}
	_, constraints, params, _, maximum, err := activationConfiguration("video_generation", AICostPrimaryScope, source, rule)
	if err != nil || maximum == "" || reviewedVideoReference(constraints) || !json.Valid(params) {
		t.Fatalf("unexpected config: %s %s %q %v", constraints, params, maximum, err)
	}
	contract, err := parseQuoteContract(constraints, "test", pricing.Second, maximum)
	contract.Configured = true
	if err != nil || !contract.RequestSeconds || contract.AllowedParameters["count"].Minimum != 5 || contract.AllowedParameters["count"].Maximum != 15 {
		t.Fatalf("unexpected contract: %+v %v", contract, err)
	}
	for _, example := range []struct {
		body    string
		seconds uint64
	}{{`{"count":5}`, 5}, {`{"count":15}`, 15}, {`{"count":4}`, 0}, {`{"count":16}`, 0}, {`{"count":0}`, 0}, {`{"count":6.5}`, 0}, {`{}`, 0}, {`{"count":6,"video":"x"}`, 0}} {
		bounds, err := pricing.DeriveBounds(contract, pricing.Version{ID: "1", OfferingID: "offering", Rule: rule}, []byte(example.body))
		if (err == nil) != (example.seconds != 0) || example.seconds != 0 && (bounds.Expected.Seconds != example.seconds || bounds.Maximum.Seconds != example.seconds) {
			t.Fatalf("%s: %+v %v", example.body, bounds, err)
		}
	}
}

func TestTemporaryInputTransportIsFrozenAndCannotBeAppliedToTextOrGemini(t *testing.T) {
	raw := json.RawMessage(`{"model_name":"test","model_type":"video","quota_type":1,"model_price":0.02,"enable_groups":["g"],"group_ratios":{"g":1},"video_billing_unit":"second","supported_endpoint_types":["openai-video"]}`)
	source := PriceSource{Provider: "aicost", ModelID: "test", PriceMultiplier: "1", Specification: raw, MediaInputTransport: "url", AICostBilling: &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "7.2", MarkupPercent: "0"}}
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "0.144"}
	_, frozen, _, _, _, err := activationConfiguration("video_generation", AICostPrimaryScope, source, rule)
	var config map[string]json.RawMessage
	_ = json.Unmarshal(frozen, &config)
	if err != nil || string(config["media_input_transport"]) != `"url"` {
		t.Fatalf("missing frozen transport: %s %v", frozen, err)
	}
	source.MediaInputTransport = "automatic-paid-retry"
	if _, _, _, _, _, err = activationConfiguration("video_generation", AICostPrimaryScope, source, rule); !errors.Is(err, ErrActivationConfiguration) {
		t.Fatal("unknown transport accepted")
	}
	source.MediaInputTransport = "url"
	source.ModelID = "gemini-3-pro-image-preview"
	source.Specification = json.RawMessage(`{"model_name":"gemini-3-pro-image-preview","model_type":"language","quota_type":1,"model_price":0.01,"enable_groups":["g"],"group_ratios":{"g":1},"supported_endpoint_types":["gemini"]}`)
	if _, _, _, _, _, err = activationConfiguration("image_edit", AICostPrimaryScope, source, pricing.Rule{Unit: pricing.Request, PerRequest: "0.072"}); !errors.Is(err, ErrActivationConfiguration) {
		t.Fatal("Gemini URL mode accepted")
	}
	source.ModelID = "test"
	source.Specification = json.RawMessage(aicostTextPricingSpec + `,"supported_endpoint_types":["openai"]}`)
	if _, _, _, _, _, err = activationConfiguration("text", AICostPrimaryScope, source, pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "1", Per1000Output: "2"}); !errors.Is(err, ErrActivationConfiguration) {
		t.Fatal("text URL mode accepted")
	}
}
