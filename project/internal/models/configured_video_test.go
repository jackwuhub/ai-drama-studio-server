package models

import (
	"encoding/json"
	"slices"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestConfiguredVideoProjectionAcceptsOperatorInputsWithoutCatalogSupport(t *testing.T) {
	const id = "video-with-incomplete-catalog"
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "2.000000"}
	source := PriceSource{Provider: "aicost", ModelID: id, PriceMultiplier: "1",
		Specification: json.RawMessage(`{"model_name":"` + id + `","model_type":"video","quota_type":1,"model_price":0.1,"enable_groups":["g"],"group_ratios":{"g":1},"video_billing_unit":"second","supported_endpoint_types":["openai"]}`),
		AICostBilling: &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "7.2", MarkupPercent: "0"}}
	if _, _, _, _, _, err := activationConfiguration("video_generation", AICostPrimaryScope, source, rule); err == nil {
		t.Fatal("unconfigured catalog must not be mistaken for an operator declaration")
	}
	makeBase := func() preparedActivation {
		ep, frozen, public, label, ceiling, err := activationConfigurationForTemplate("video_generation", AICostPrimaryScope, source, rule, true)
		if err != nil {
			t.Fatal(err)
		}
		return preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
			Capability: "video_generation", Endpoint: ep, Constraints: frozen, MaxPoints: ceiling,
			Price: pricing.Version{ID: "price", OfferingID: "offering", Rule: rule},
		}}, params: public, publicRule: label}
	}
	for _, tc := range []struct {
		inputs   string
		modes    []string
		required bool
	}{
		{`[{"name":"images","required":false,"max_count":1,"max_bytes":1048576,"mime_types":["image/png"]}]`, []string{"text_to_video", "image_to_video"}, false},
		{`[{"name":"images","required":true,"max_count":1,"max_bytes":1048576,"mime_types":["image/png"]}]`, []string{"image_to_video"}, true},
		{`[]`, []string{"text_to_video"}, false},
	} {
		p := makeBase()
		raw := []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"},{"name":"duration_seconds","type":"integer","default":5,"allowed_values":[5,10]},{"name":"resolution","type":"enum","default":"480p","options":["480p","540p"]},{"name":"aspect_ratio","type":"enum","options":["16:9","21:9"]}],"inputs":` + tc.inputs + `}]}`)
		if err := freezeConfiguredVideo(&p, 2, raw); err != nil {
			t.Fatal(err)
		}
		routes := apiCapabilities("video_generation", p.Activation.Constraints)
		m := PublicModel{Capability: "video_generation", OfferingID: "offering", API: routes}
		m.Price.Unit, m.Price.MaxPoints = "second", p.Activation.MaxPoints
		if err := json.Unmarshal(p.params, &m.Parameters); err != nil {
			t.Fatal(err)
		}
		projectPublicCapabilities(&m, p.Activation.Constraints, false)
		if !slices.Equal(tc.modes, m.Modes) || len(routes) != 1 || (routes[0].MediaInputs["images"] == 1) != (tc.inputs != `[]`) || routes[0].VideoUploads["images"].Required != tc.required {
			t.Fatalf("wrong public modes or uploads: %+v", m)
		}
		if count, ok := m.Parameters["count"].(map[string]any); !ok || count["default"] != float64(5) || len(count["values"].([]any)) != 2 {
			t.Fatalf("missing configured duration: %+v", m.Parameters)
		}
		p.Activation.ID = "current"
		contract, err := activationQuoteContract(p.Activation)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			raw   string
			valid bool
		}{
			{`{"count":5,"resolution":"480p"}`, true}, {`{"count":10,"resolution":"540p","aspect_ratio":"21:9"}`, true},
			{`{"count":7,"resolution":"480p"}`, false}, {`{"count":5,"resolution":"720p"}`, false},
		} {
			if _, err := pricing.DeriveBounds(contract, p.Activation.Price, []byte(tc.raw)); (err == nil) != tc.valid {
				t.Fatalf("%s: %v", tc.raw, err)
			}
		}
	}
}

func TestConfiguredVideoRejectsUnusableMixedFrames(t *testing.T) {
	images := VideoUploadInput{Name: "images", MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}}
	frame := VideoUploadInput{Name: "start_frame", MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}}
	for _, inputs := range [][]VideoUploadInput{
		{images, frame},
		{{Name: images.Name, Required: true, MaxCount: 1, MaxBytes: 1024, MIMETypes: images.MIMETypes}, frame},
		{images, {Name: frame.Name, Required: true, MaxCount: 1, MaxBytes: 1024, MIMETypes: frame.MIMETypes}},
	} {
		want := !inputs[0].Required && !inputs[1].Required
		if got := freezeConfiguredVideoUploads(map[string]json.RawMessage{}, inputs, "multipart"); got != want {
			t.Fatalf("configured slots %+v, accepted=%v want=%v", inputs, got, want)
		}
	}
}
