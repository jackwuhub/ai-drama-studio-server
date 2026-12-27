package models

import (
	"encoding/json"
	"slices"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestConfiguredVideoSlotChecksMediaTypeNotModelSupport(t *testing.T) {
	for _, tc := range []struct {
		field, mime string
		ok          bool
	}{
		{"style_references", "image/png", true},
		{"style_references", "audio/wav", false},
		{"input_video", "video/mp4", true},
		{"input_video", "image/png", false},
		{"audio_url", "audio/wav", true},
		{"audio_url", "application/octet-stream", false},
	} {
		input := VideoUploadInput{Name: tc.field, MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{tc.mime}}
		if got := input.ValidConfiguredVideo(); got != tc.ok {
			t.Errorf("%s %s: %v", tc.field, tc.mime, got)
		}
	}
}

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
	t.Run("duration shortcuts allow intermediate seconds and preserve explicit pairs", func(t *testing.T) {
		p := makeBase()
		raw := []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"},{"name":"duration_seconds","type":"integer","allowed_values":[5,10,15],"default":8},{"name":"resolution","type":"enum","options":["720p","1080p"]}],"rules":[{"type":"allowed_pairs","fields":["resolution","duration_seconds"],"pairs":[["720p","8"],["1080p","15"]]}]}]}`)
		if err := freezeConfiguredVideo(&p, 2, raw, true); err != nil {
			t.Fatal(err)
		}
		p.Activation.ID = "current"
		contract, err := activationQuoteContract(p.Activation)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(contract.AllowedParameters["count"].Shortcuts, []uint64{5, 10, 15}) {
			t.Fatal("missing shortcuts")
		}
		for _, tc := range []struct {
			raw   string
			valid bool
		}{
			{`{"count":8,"resolution":"720p"}`, true},
			{`{"count":9,"resolution":"720p"}`, false},
			{`{"count":8,"resolution":"1080p"}`, false},
			{`{"count":15,"resolution":"1080p"}`, true},
			{`{"count":16,"resolution":"1080p"}`, false},
		} {
			_, err := pricing.DeriveBounds(contract, p.Activation.Price, []byte(tc.raw))
			if (err == nil) != tc.valid {
				t.Errorf("%s: %v", tc.raw, err)
			}
		}
	})

	t.Run("reference video price projects a private boolean", func(t *testing.T) {
		p := makeBase()
		p.Activation.Price.Rule.MediaPrices = &pricing.MediaPrices{
			Fields: []string{"reference_video"},
			Rows: []pricing.MediaPriceRow{
				{Values: map[string]string{"reference_video": "false"}, Rate: "1"},
				{Values: map[string]string{"reference_video": "true"}, Rate: "2"},
			},
		}
		raw := []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"}],"inputs":[{"name":"reference_videos","max_count":1,"max_bytes":1048576,"mime_types":["video/mp4"]}]}]}`)
		if err := freezeConfiguredVideo(&p, 2, raw, true); err != nil {
			t.Fatal(err)
		}
		contract, err := parseQuoteContract(p.Activation.Constraints, "price", pricing.Second, p.Activation.MaxPoints)
		if err != nil || !contract.AllowedParameters["reference_video"].Boolean {
			t.Fatalf("missing reference video dimension: %+v %v", contract, err)
		}
		selected, err := pricing.SelectMediaRule(p.Activation.Price.Rule, []byte(`{"reference_video":true}`))
		if err != nil || selected.PerSecond != "2" {
			t.Fatalf("wrong reference video rate: %+v %v", selected, err)
		}
	})
	t.Run("typed options and distinct material fields", func(t *testing.T) {
		p := makeBase()
		raw := []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"},{"name":"quality","type":"enum","options":["channel-grade"]},{"name":"reference_mode","type":"enum","options":["element"]},{"name":"audio","type":"boolean","default":false}],"inputs":[{"name":"audio_url","max_count":1,"max_bytes":1048576,"mime_types":["audio/wav"]}]}]}`)
		if err := freezeConfiguredVideo(&p, 2, raw, true); err != nil {
			t.Fatal(err)
		}
		m := PublicModel{Capability: "video_generation", API: apiCapabilities("video_generation", p.Activation.Constraints)}
		if len(m.API) != 1 || m.API[0].VideoUploads["audio_url"].MaxCount != 1 {
			t.Fatalf("reference audio slot lost: %+v", m.API)
		}
		var projected map[string]json.RawMessage
		if err := json.Unmarshal(p.params, &projected); err != nil || string(projected["audio"]) != `{"default":false,"required":false,"type":"boolean"}` || projected["quality"] == nil || projected["reference_mode"] == nil {
			t.Fatalf("typed options lost: %s (%v)", p.params, err)
		}
	})
	for _, tc := range []struct {
		inputs   string
		modes    []string
		required bool
		count    uint
	}{
		{`[{"name":"images","required":false,"max_count":90,"max_bytes":1048576,"mime_types":["image/png"]}]`, []string{"text_to_video", "image_to_video"}, false, 90},
		{`[{"name":"images","required":true,"max_count":1,"max_bytes":1048576,"mime_types":["image/png"]}]`, []string{"image_to_video"}, true, 1},
		{`[]`, []string{"text_to_video"}, false, 0},
	} {
		p := makeBase()
		raw := []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"},{"name":"duration_seconds","type":"integer","minimum":5,"maximum":15,"step":2,"default":2,"allowed_values":[2,45]},{"name":"resolution","type":"enum","default":"480p","options":["480p","540p"]},{"name":"aspect_ratio","type":"enum","options":["16:9","21:9"]}],"inputs":` + tc.inputs + `}]}`)
		if err := freezeConfiguredVideo(&p, 2, raw, true); err != nil {
			t.Fatal(err)
		}
		routes := apiCapabilities("video_generation", p.Activation.Constraints)
		m := PublicModel{Capability: "video_generation", OfferingID: "offering", API: routes}
		m.Price.Unit, m.Price.MaxPoints = "second", p.Activation.MaxPoints
		if err := json.Unmarshal(p.params, &m.Parameters); err != nil {
			t.Fatal(err)
		}
		projectPublicCapabilities(&m, p.Activation.Constraints, false)
		if !slices.Equal(tc.modes, m.Modes) || len(routes) != 1 || routes[0].MediaInputs["images"] != tc.count || routes[0].VideoUploads["images"].Required != tc.required {
			t.Fatalf("wrong public modes or uploads: %+v", m)
		}
		if count, ok := m.Parameters["seconds"].(map[string]any); !ok || count["default"] != float64(2) || count["maximum"] != float64(45) || count["step"] != nil || len(count["values"].([]any)) != 2 || p.Activation.MaxPoints != "90.000000" {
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
			{`{"count":2,"resolution":"480p"}`, true}, {`{"count":45,"resolution":"540p","aspect_ratio":"21:9"}`, true},
			{`{"count":7,"resolution":"480p"}`, true}, {`{"count":46,"resolution":"480p"}`, false}, {`{"count":2,"resolution":"720p"}`, false},
		} {
			if _, err := pricing.DeriveBounds(contract, p.Activation.Price, []byte(tc.raw)); (err == nil) != tc.valid {
				t.Fatalf("%s: %v", tc.raw, err)
			}
		}
	}
	p := makeBase()
	if err := freezeConfiguredVideo(&p, 2, []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"}]}]}`), true); err != nil {
		t.Fatal(err)
	}
	p.Activation.ID = "current"
	contract, err := activationQuoteContract(p.Activation)
	if err != nil || !contract.OptionalSeconds || !contract.AllowedParameters["count"].Optional || string(p.params) != `{"prompt":"text"}` {
		t.Fatalf("disabled duration must remain absent from the public template: %s %+v %v", p.params, contract, err)
	}
	for _, tc := range []struct {
		raw     string
		seconds uint64
	}{{`{}`, 0}, {`{"count":3}`, 3}} {
		bounds, err := pricing.DeriveBounds(contract, p.Activation.Price, []byte(tc.raw))
		if err != nil || bounds.Expected.Seconds != tc.seconds || tc.seconds != 0 && bounds.Maximum.Seconds != tc.seconds {
			t.Fatalf("%s: %+v %v", tc.raw, bounds, err)
		}
	}
}

func TestConfiguredVideoAcceptsOperatorSelectedMixedFrames(t *testing.T) {
	images := VideoUploadInput{Name: "images", MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}}
	frame := VideoUploadInput{Name: "start_frame", MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}}
	for _, inputs := range [][]VideoUploadInput{
		{images, frame},
		{{Name: images.Name, Required: true, MaxCount: 1, MaxBytes: 1024, MIMETypes: images.MIMETypes}, frame},
		{images, {Name: frame.Name, Required: true, MaxCount: 1, MaxBytes: 1024, MIMETypes: frame.MIMETypes}},
	} {
		if !freezeConfiguredVideoUploads(map[string]json.RawMessage{}, inputs, "multipart") {
			t.Fatalf("configured slots rejected: %+v", inputs)
		}
	}
}

func TestConfiguredVideoAudioDoesNotUseCatalogCountsOrCombinations(t *testing.T) {
	frozen := map[string]json.RawMessage{"raw_video_sources": json.RawMessage(`{"reference_images":5,"audio_reference":3}`)}
	chosen := []VideoUploadInput{
		{Name: "audios", MaxCount: 20, MaxBytes: 40 << 20, MIMETypes: []string{"audio/wav"}},
		{Name: "audio_reference", MaxCount: 27, MaxBytes: 8 << 20, MIMETypes: []string{"audio/mpeg"}},
	}
	if !freezeConfiguredVideoUploads(frozen, chosen, "multipart") {
		t.Fatal("catalog defaults must not reject operator audio settings")
	}
	raw, _ := json.Marshal(frozen)
	routes := apiCapabilities("video_generation", raw)
	if len(routes) != 1 || routes[0].MediaInputs["audios"] != 20 || routes[0].MediaInputs["audio_reference"] != 27 || routes[0].MediaInputs["reference_images"] != 0 {
		t.Fatalf("unexpected projected audio settings: %+v", routes)
	}
}
