package models

import (
	"encoding/json"
	"slices"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestPublishedMediaConfigurationNarrowsQuoteAndPublicParameters(t *testing.T) {
	base := preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
		Capability: "video_generation", Endpoint: "video_generation", MaxPoints: "1",
		Price:       pricing.Version{ID: "price", OfferingID: "offering", Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "1"}},
		Constraints: []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{"aspect_ratio":{"values":["16:9","9:16"]},"count":{"minimum":5,"maximum":15}}}}`),
	}}, params: []byte(`{"aspect_ratio":["16:9","9:16"],"count":{"minimum":5,"maximum":15}}`)}
	settings := func(option string) []byte {
		return []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"aspect_ratio","type":"enum","options":["` + option + `"]}]}]}`)
	}
	p := base
	if err := freezeMediaConfiguration(&p, 2, settings("21:9")); err == nil {
		t.Fatal("expanded upstream choices")
	}
	if err := freezeMediaConfiguration(&p, 2, settings("9:16")); err != nil {
		t.Fatal(err)
	}
	q, err := activationQuoteContract(func() Activation { a := p.Activation; a.ID = "activation"; return a }())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pricing.DeriveBounds(q, p.Activation.Price, []byte(`{"aspect_ratio":"16:9","count":5}`)); err == nil {
		t.Fatal("old ratio accepted")
	}
	if _, err := pricing.DeriveBounds(q, p.Activation.Price, []byte(`{"aspect_ratio":"9:16","count":5}`)); err != nil {
		t.Fatal(err)
	}
	m := PublicModel{OfferingID: "offering", Capability: "video_generation", API: apiCapabilities("video_generation", p.Activation.Constraints)}
	m.Price.Unit, m.Price.MaxPoints = "request", "1"
	if err := json.Unmarshal(p.params, &m.Parameters); err != nil {
		t.Fatal(err)
	}
	projectPublicCapabilities(&m, p.Activation.Constraints, false)
	if got, _ := json.Marshal(m.Parameters["aspect_ratio"]); string(got) != `{"required":true,"values":["9:16"]}` {
		t.Fatalf("directory mismatch: %s", got)
	}
}

func TestMediaPublicationAcceptsOnlyExecutableFixedDefaults(t *testing.T) {
	for _, tc := range []struct {
		options, value string
		ok             bool
	}{
		{`["1024x1024"]`, `"1024x1024"`, true},
		{`["1024x1024","1536x1024"]`, `"1024x1024"`, false},
		{`["1024x1024"]`, `"1536x1024"`, false},
		{`["2048x2048"]`, `"2048x2048"`, false},
	} {
		prepared := preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
			Capability: "image_generation", Endpoint: "image_generation", MaxPoints: "1", Price: pricing.Version{ID: "price", OfferingID: "offering", Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "1"}},
			Constraints: []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{"size":{"values":["1024x1024","1536x1024"]},"moderation":{"values":["auto"]}}}}`),
		}}, params: []byte(`{"size":["1024x1024","1536x1024"],"moderation":"auto"}`)}
		spec := []byte(`{"schema_version":1,"capabilities":[{"id":"image_generation","adapter":"openai_image","parameters":[{"name":"size","type":"enum","options":` + tc.options + `,"default":` + tc.value + `},{"name":"moderation","type":"enum","options":["auto"],"default":"auto"}]}]}`)
		err := freezeMediaConfiguration(&prepared, 1, spec)
		if (err == nil) != tc.ok {
			t.Fatalf("options %s default %s: %v", tc.options, tc.value, err)
		}
		if !tc.ok {
			continue
		}
		var public map[string]any
		if err := json.Unmarshal(prepared.params, &public); err != nil || public["size"].(map[string]any)["default"] != "1024x1024" {
			t.Fatalf("published parameters: %s %v", prepared.params, err)
		}
	}
}

func TestPublishedVideoPairAndDurationBoundTheSameQuote(t *testing.T) {
	base := preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
		ID: "activation", Capability: "video_generation", Endpoint: "video_generation", MaxPoints: "15",
		Price:       pricing.Version{ID: "price", OfferingID: "offering", Rule: pricing.Rule{Unit: pricing.Second, PerSecond: "1"}},
		Constraints: []byte(`{"quote_contract":{"fixed_maximum":15,"platform_maximum":15,"request_seconds":true,"parameters":{"aspect_ratio":{"values":["16:9","9:16"]},"resolution":{"values":["1080p","720p"]},"count":{"minimum":5,"maximum":15}}}}`),
	}}, params: []byte(`{}`)}
	config := []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"aspect_ratio","type":"enum","options":["16:9","9:16"]},{"name":"resolution","type":"enum","options":["1080p","720p"]},{"name":"duration_seconds","type":"integer","minimum":5,"maximum":10}],"rules":[{"type":"allowed_pairs","fields":["resolution","aspect_ratio"],"pairs":[["1080p","16:9"],["720p","9:16"]]},{"type":"allowed_pairs","fields":["resolution","duration_seconds"],"pairs":[["1080p","5"],["720p","10"]]}]}]}`)
	if err := freezeMediaConfiguration(&base, 3, config); err != nil {
		t.Fatal(err)
	}
	q, err := activationQuoteContract(base.Activation)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		raw string
		ok  bool
	}{
		{`{"resolution":"720p","aspect_ratio":"9:16","count":10}`, true},
		{`{"resolution":"1080p","aspect_ratio":"9:16","count":10}`, false},
		{`{"resolution":"1080p","aspect_ratio":"16:9","count":10}`, false},
		{`{"resolution":"1080p","aspect_ratio":"16:9","count":11}`, false},
	} {
		got, e := pricing.DeriveBounds(q, base.Activation.Price, []byte(tt.raw))
		if (e == nil) != tt.ok || tt.ok && got.Maximum.Seconds != 10 {
			t.Fatalf("%s = %+v %v", tt.raw, got, e)
		}
	}
	m := PublicModel{OfferingID: "offering", Capability: "video_generation", API: apiCapabilities("video_generation", base.Activation.Constraints)}
	m.Price.Unit, m.Price.MaxPoints = "second", "15"
	if err := json.Unmarshal(base.params, &m.Parameters); err != nil {
		t.Fatal(err)
	}
	projectPublicCapabilities(&m, base.Activation.Constraints, false)
	if len(m.ParameterPairs) != 2 || m.ParameterPairs[1].Fields[1] != "seconds" || m.Parameters["seconds"].(map[string]any)["maximum"] != float64(10) || m.Parameters["count"] != nil {
		t.Fatalf("wrong public contract: %+v", m)
	}
}

func TestFrozenVideoUploadSlotsNarrowAndProject(t *testing.T) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"raw_video_sources":{"reference_images":5,"videos":5}}`), &fields); err != nil {
		t.Fatal(err)
	}
	input := VideoUploadInput{Name: "images", Required: true, MaxCount: 2, MaxBytes: 1024, MIMETypes: []string{"image/png"}}
	if !freezeVideoUploads(fields, []VideoUploadInput{input}, "multipart") {
		t.Fatal("supported local slot rejected")
	}
	wire, _ := json.Marshal(fields)
	routes := apiCapabilities("video_generation", wire)
	if len(routes) != 1 || routes[0].MediaInputs["reference_images"] != 2 || routes[0].MediaInputs["videos"] != 0 || !routes[0].VideoUploads["reference_images"].Required {
		t.Fatalf("invalid projection: %+v", routes)
	}
	if freezeVideoUploads(fields, []VideoUploadInput{{Name: "videos", MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"video/mp4"}}}, "") {
		t.Fatal("widened the frozen surface")
	}
}

func TestPublishUpscaleFPSSubsetKeepsFixedSource(t *testing.T) {
	p := preparedActivation{params: []byte(`{"resolution":"1080p","videos":{"required":true}}`)}
	p.Activation.Capability = "video_generation"
	p.Activation.Constraints = []byte(`{"video_upscale":"1080p","media_input_transport":"url","raw_video_sources":{"videos":1}}`)
	spec := []byte(`{"schema_version":1,"capabilities":[{"id":"video_upscale","adapter":"aicost_video","parameters":[{"name":"resolution","type":"enum","options":["1080p"]},{"name":"fps","type":"integer","allowed_values":[60,120]}],"inputs":[{"name":"videos","required":true,"max_count":1,"max_bytes":80000000,"mime_types":["video/mp4","video/quicktime"]}]}]}`)
	if err := freezeMediaConfiguration(&p, 2, spec); err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := json.Unmarshal(p.params, &params); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(publicParameterValue("fps", params["fps"]))
	if string(got) != `{"required":true,"values":[60,120]}` {
		t.Fatalf("bad public fps: %s", got)
	}
}

func TestImageEditSlotOnlyNarrowsExistingEditEndpoint(t *testing.T) {
	base := preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
		Capability: "image_edit", Endpoint: "image_edit", MaxPoints: "1",
		Price:       pricing.Version{ID: "price", OfferingID: "offering", Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "1"}},
		Constraints: []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{}}}`),
	}}, params: []byte(`{}`)}
	spec := []byte(`{"schema_version":1,"capabilities":[{"id":"image_generation","adapter":"openai_image","inputs":[{"name":"images","max_count":1,"max_bytes":4096,"mime_types":["image/png"]}]}]}`)
	p := base
	if err := freezeMediaConfiguration(&p, 2, spec); err != nil {
		t.Fatal(err)
	}
	api := apiCapabilities("image_edit", p.Activation.Constraints)
	if len(api) != 1 || api[0].ImageUpload == nil || api[0].ImageUpload.MaxBytes != 4096 || !api[0].ImageUpload.Required {
		t.Fatalf("bad image edit projection: %+v", api)
	}
	p = base
	p.Activation.Capability = "image_generation"
	if freezeMediaConfiguration(&p, 2, spec) == nil {
		t.Fatal("generation-only model incorrectly gained edit input")
	}
}

func TestOperatorImageModesUseSavedSlotsNotOfferingCategory(t *testing.T) {
	for _, category := range []string{"image_generation", "image_edit"} {
		for _, tc := range []struct {
			name, inputs string
			text, edit   bool
		}{
			{"disabled", `[]`, true, false},
			{"optional", `[{"name":"images","required":false,"max_count":1,"max_bytes":8388608,"mime_types":["image/png"]}]`, true, true},
			{"required", `[{"name":"images","required":true,"max_count":1,"max_bytes":8388608,"mime_types":["image/png"]}]`, false, true},
		} {
			t.Run(category+"/"+tc.name, func(t *testing.T) {
				p := preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
					Capability: category, Endpoint: category, MaxPoints: "1", CurrentConfiguration: true,
					Price:       pricing.Version{ID: "price", OfferingID: "offering", Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "1"}},
					Constraints: []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{}}}`),
				}}, params: []byte(`{}`)}
				spec := []byte(`{"schema_version":1,"capabilities":[{"id":"image_generation","adapter":"openai_image","parameters":[{"name":"prompt","type":"text","required":false}],"inputs":` + tc.inputs + `}]}`)
				if err := freezeMediaConfigurationWithOperatorOptions(&p, 2, spec, true); err != nil {
					t.Fatal(err)
				}
				if p.Activation.SupportsDispatchRoute("image_generation", "image_generation") != tc.text || p.Activation.SupportsDispatchRoute("image_edit", "image_edit") != tc.edit ||
					p.Activation.SupportsDispatchRoute("image_edit", "image_generation") {
					t.Fatalf("incorrect runtime permissions: %s", p.Activation.Constraints)
				}
				item := PublicModel{Capability: category, API: apiCapabilities(category, p.Activation.Constraints)}
				projectPublicCapabilities(&item, p.Activation.Constraints, false)
				if slices.Contains(item.Modes, "text_to_image") != tc.text || slices.Contains(item.Modes, "image_to_image") != tc.edit {
					t.Fatalf("wrong public modes: %+v", item)
				}
				for _, route := range item.API {
					if route.Endpoint == "/v1/images/edits" && (route.ImageUpload == nil || route.ImageUpload.MaxBytes != 8388608 || !route.ImageUpload.Required) {
						t.Fatalf("wrong edit route: %+v", route)
					}
				}
			})
		}
	}
}

func TestOperatorImageRejectsMultipleReferenceImages(t *testing.T) {
	p := preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
		Capability: "image_generation", Endpoint: "image_generation", MaxPoints: "1", CurrentConfiguration: true,
		Price:       pricing.Version{ID: "price", OfferingID: "offering", Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "1"}},
		Constraints: []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{}}}`),
	}}, params: []byte(`{}`)}
	spec := []byte(`{"schema_version":1,"capabilities":[{"id":"image_generation","adapter":"openai_image","inputs":[{"name":"images","max_count":2,"max_bytes":4096,"mime_types":["image/png"]}]}]}`)
	if freezeMediaConfigurationWithOperatorOptions(&p, 2, spec, true) == nil {
		t.Fatal("multiple reference images accepted for a platform image configuration")
	}
}
