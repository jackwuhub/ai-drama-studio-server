package modeltemplate

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
)

func TestMisclassifiedMediaSuggestionsIncludeEvidenceWithoutInventingRoutes(t *testing.T) {
	for _, tc := range []struct{ model, tag, category string }{
		{"gpt-image-2.6-flare-max", "openai", "image"},
		{"gemini-nano-banana-3-8K", "gemini", "image"},
		{"seedream-5.5", "openai", "image"},
		{"KL-magi-2-1080p-2", "openai", "video"},
	} {
		payload := []byte(`{"success":true,"data":{"catalog_version":"fixture","models":[{"model_name":"` + tc.model + `","model_type":"language","supported_endpoint_types":["` + tc.tag + `"]}]}}`)
		s, err := SuggestFromCatalog("fixture", tc.model, payload)
		if err != nil || s.ModelType != tc.category || len(s.OfficialSpecs) == 0 || len(s.Capabilities) != 0 {
			t.Fatalf("%s: category and reference should be available without speculative capability: %+v, %v", tc.model, s, err)
		}
	}
}

func TestCatalogSuggestionDoesNotPromoteUnknownRoutesOrProse(t *testing.T) {
	const catalog = `{"success":true,"data":{"catalog_version":"test","supported_endpoint":{
		"openai":{"method":"GET","path":"https://invalid.example"},
		"anthropic":{"method":"POST","path":"/v1/messages"}},"models":[
		{"model_name":"text-a","model_type":"language","supported_endpoint_types":["openai","anthropic"]},
		{"model_name":"seedance-2.5-new","model_type":"video","supported_endpoint_types":["openai"],"description":"4–30秒，720p，30张图，10个音频，不支持参考视频"},
		{"model_name":"future-video","model_type":"video","supported_endpoint_types":["future-endpoint"]}
	]}}`
	get := func(id string) CatalogSuggestion {
		t.Helper()
		s, err := SuggestFromCatalog("snapshot", id, []byte(catalog))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := get("text-a")
	if len(s.Capabilities) != 1 || s.Capabilities[0].ID != "text_claude" || s.Bindings[0].Path != "/v1/chat/completions" || len(s.Bindings[0].CapabilityIDs) != 0 {
		t.Fatalf("changed endpoint should only block the affected protocol: %+v", s)
	}
	s = get("seedance-2.5-new")
	if len(s.Capabilities) != 1 || s.Capabilities[0].ID != "video_generation" || !reflect.DeepEqual(s.Capabilities[0].Inputs, []MediaInput{starterImageInput(false)}) ||
		len(s.Capabilities[0].Parameters) != 3 || s.Capabilities[0].Parameters[0].Name != "prompt" ||
		!reflect.DeepEqual(s.ParameterHints["duration"], []string{"4–30秒"}) || s.Description == "" {
		t.Fatalf("expected family association, with prose as evidence only: %+v", s)
	}
	for _, f := range s.Capabilities[0].Parameters[1:] {
		if f.Required || f.Minimum != nil || f.Maximum != nil || len(f.AllowedValues) != 0 || len(f.Options) != 0 || len(f.Default) != 0 {
			t.Errorf("prose turned into a validation rule: %+v", f)
		}
	}
	s = get("future-video")
	if len(s.Capabilities) != 0 || !slices.Contains(s.Issues, "binding_requires_review:video") {
		t.Fatalf("unverified video became a draft: %+v", s)
	}
	if _, err := SuggestFromCatalog("snapshot", "../bad", []byte(catalog)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted invalid model ID: %v", err)
	}
	if _, err := SuggestFromCatalog("snapshot", "ok", []byte("   ")); !errors.Is(err, ErrStorage) {
		t.Fatalf("accepted corrupt catalog: %v", err)
	}
}

func TestCatalogSuggestionSeparatesGeminiMediaAndTextProtocols(t *testing.T) {
	const catalog = `{"success":true,"data":{"catalog_version":"test","supported_endpoint":{
		"openai":{"method":"POST","path":"/v1/chat/completions"},
		"openai-response":{"method":"POST","path":"/v1/responses"},
		"gemini":{"method":"POST","path":"/v1beta/models/example:generateContent"}},"models":[
		{"model_name":"gemini-3-pro-image-preview","model_type":"language","supported_endpoint_types":["gemini","openai"]},
		{"model_name":"text-model","model_type":"language","supported_endpoint_types":["openai","openai-response","gemini"]},
		{"model_name":"gpt-image-mj","model_type":"language","supported_endpoint_types":["openai"]}
	]}}`
	for _, tc := range []struct {
		model string
		ids   []string
		paths []string
	}{
		{"gemini-3-pro-image-preview", []string{"image_generation"}, []string{"/v1beta/models/gemini-3-pro-image-preview:generateContent"}},
		{"text-model", []string{"text_chat", "text_responses", "text_gemini"}, []string{"/v1/chat/completions", "/v1/responses", "/v1beta/models/text-model:generateContent"}},
		{"gpt-image-mj", nil, nil},
	} {
		s, err := SuggestFromCatalog("snapshot", tc.model, []byte(catalog))
		if err != nil || len(s.Capabilities) != len(tc.ids) {
			t.Fatalf("%s: unexpected suggestion %+v %v", tc.model, s, err)
		}
		if tc.model == "gpt-image-mj" && len(s.Bindings) != 2 {
			t.Fatalf("missing MJ evidence: %+v", s)
		}
		for i, c := range s.Capabilities {
			path, err := ResolveRoute(c, tc.model)
			if err != nil || c.ID != tc.ids[i] || path.Path != tc.paths[i] {
				t.Errorf("%s: unexpected capability %s, path %+v, error %v", tc.model, c.ID, path, err)
			}
		}
	}
}

func TestCatalogSuggestionVerifiedVideoUsesExactSuccessfulShapes(t *testing.T) {
	const catalog = `{"success":true,"data":{"catalog_version":"test","supported_endpoint":{
		"openai":{"method":"POST","path":"/v1/chat/completions"},"openai-video":{"method":"POST","path":"/v1/videos"}},"models":[
		{"model_name":"KL-magi-2-1080p-2","model_type":"language","quota_type":1,"supported_endpoint_types":["openai"],"description":"10至12秒、2K"},
		{"model_name":"kling-4.5-480p","model_type":"video","quota_type":1,"video_billing_unit":"request","supported_endpoint_types":["openai"]},
		{"model_name":"seedance2.0-480p-100%","model_type":"video","quota_type":1,"video_billing_unit":"second","supported_endpoint_types":["openai"]},
		{"model_name":"seedance2.0-guanzhuan-720p","model_type":"video","quota_type":1,"video_billing_unit":"second","supported_endpoint_types":["openai"]},
		{"model_name":"kling-4.5-1080p","model_type":"video","quota_type":1,"video_billing_unit":"request","supported_endpoint_types":["openai-video"],"description":"1080p"},
		{"model_name":"kling-4.5-480p-future","model_type":"video","quota_type":1,"video_billing_unit":"request","supported_endpoint_types":["openai"]},
		{"model_name":"seedance2.0-guanzhuan-480p","model_type":"video","quota_type":1,"video_billing_unit":"request","supported_endpoint_types":["openai"]}
	]}}`
	for _, tc := range []struct{ id, seconds, resolution string }{
		{"KL-magi-2-1080p-2", "4", "1080p"},
		{"kling-4.5-480p", "5", "480p"},
		{"seedance2.0-480p-100%", "5", "480p"},
		{"seedance2.0-guanzhuan-720p", "5", "720p"},
	} {
		s, err := SuggestFromCatalog("snapshot", tc.id, []byte(catalog))
		if err != nil || s.ModelType != "video" || len(s.Capabilities) != 1 || len(s.Bindings) != 1 || s.Bindings[0].Path != "/v1/videos" || s.Bindings[0].Status != "verified" {
			t.Fatalf("%s: expected verified video binding: %+v %v", tc.id, s, err)
		}
		c := s.Capabilities[0]
		if c.ID != "video_generation" || !reflect.DeepEqual(c.Inputs, []MediaInput{starterImageInput(false)}) || len(c.Parameters) != 4 ||
			!slices.Equal(c.Parameters[2].Options, []string{tc.resolution}) || !slices.Equal(c.Parameters[3].Options, []string{"16:9"}) {
			t.Fatalf("%s: wrong video shape: %+v", tc.id, c)
		}
		duration := c.Parameters[1]
		if duration.Name != "duration_seconds" || string(duration.Default) != tc.seconds || duration.Minimum != nil || duration.Maximum != nil || len(duration.AllowedValues) != 0 {
			t.Fatalf("%s: duration defaults to verified sample, without inferring a limit: %+v", tc.id, duration)
		}
	}
	for _, id := range []string{"kling-4.5-1080p", "kling-4.5-480p-future", "seedance2.0-guanzhuan-480p"} {
		s, err := SuggestFromCatalog("snapshot", id, []byte(catalog))
		if err != nil || len(s.Bindings) != 1 || s.Bindings[0].Status == "verified" {
			t.Fatalf("%s: unverified route, nearby ID, or stale billing was promoted: %+v %v", id, s, err)
		}
		if id == "kling-4.5-1080p" && (len(s.Capabilities) != 0 || !slices.Contains(s.Issues, "video_resolution_verification_failed")) {
			t.Fatalf("failed resolution became a baseline: %+v", s)
		}
	}
}

func TestCatalogSuggestionVerifiedImagesDoNotInferEditing(t *testing.T) {
	const catalog = `{"success":true,"data":{"catalog_version":"test","models":[
		{"model_name":"gemini-nano-banana-2.1","model_type":"language","supported_endpoint_types":["gemini"]},
		{"model_name":"gpt-image-2.6-flare-4k","model_type":"language","supported_endpoint_types":["openai"]}
	]}}`
	for _, tc := range []struct{ id, adapter, size string }{
		{"gemini-nano-banana-2.1", "gemini_image", "1K"},
		{"gpt-image-2.6-flare-4k", "openai_image", "2880x2880"},
	} {
		s, err := SuggestFromCatalog("snapshot", tc.id, []byte(catalog))
		if err != nil || len(s.Capabilities) != 1 || s.Capabilities[0].ID != "image_generation" || s.Capabilities[0].Adapter != tc.adapter || len(s.Capabilities[0].Inputs) != 0 ||
			!slices.Equal(s.Capabilities[0].Parameters[1].Options, []string{tc.size}) {
			t.Fatalf("%s: expected verified image generation only: %+v %v", tc.id, s, err)
		}
	}
}

func TestCatalogSuggestionMergesOnlyDeclaredImageRoutes(t *testing.T) {
	const catalog = `{"success":true,"data":{"catalog_version":"test","supported_endpoint":{
		"image-generation":{"method":"POST","path":"/v1/images/generations"},
		"image-edit":{"method":"POST","path":"/v1/images/edits"}},"models":[
		{"model_name":"dual","model_type":"image","supported_endpoint_types":["image-edit","image-generation"]},
		{"model_name":"edit","model_type":"image","supported_endpoint_types":["image-edit"]},
		{"model_name":"gpt-image-2.6-flare-4k","model_type":"language","supported_endpoint_types":["openai","image-edit"]},
		{"model_name":"text","model_type":"image","supported_endpoint_types":["image-generation"]}
	]}}`
	for _, tc := range []struct {
		id                       string
		inputCount, bindingCount int
		required                 bool
	}{{"dual", 1, 2, false}, {"edit", 1, 1, true}, {"text", 0, 1, false}, {"gpt-image-2.6-flare-4k", 1, 2, false}} {
		s, err := SuggestFromCatalog("snapshot", tc.id, []byte(catalog))
		if err != nil || len(s.Capabilities) != 1 || s.Capabilities[0].ID != "image_generation" || len(s.Bindings) != tc.bindingCount {
			t.Fatalf("%s: %+v %v", tc.id, s, err)
		}
		inputs := s.Capabilities[0].Inputs
		if len(inputs) != tc.inputCount || len(inputs) > 0 && inputs[0].Required != tc.required {
			t.Fatalf("%s: unexpected inputs %+v", tc.id, inputs)
		}
		for _, b := range s.Bindings {
			if !slices.Equal(b.CapabilityIDs, []string{"image_generation"}) {
				t.Fatalf("%s: missing route evidence %+v", tc.id, b)
			}
		}
	}
}

func TestOfficialBaselinePrefillsExactModelReferenceValues(t *testing.T) {
	const catalog = `{"success":true,"data":{"catalog_version":"official-fixture","supported_endpoint":{"openai":{"method":"POST","path":"/v1/chat/completions"},"image-generation":{"method":"POST","path":"/v1/images/generations"}},"models":[
		{"model_name":"wan3.0-720p-3","model_type":"video","supported_endpoint_types":["openai"]},
		{"model_name":"wan3.0-720p-3-unknown","model_type":"video","supported_endpoint_types":["openai"]},
		{"model_name":"gpt-image-2","model_type":"image","supported_endpoint_types":["image-generation"]},
		{"model_name":"gpt-image-2-unknown","model_type":"image","supported_endpoint_types":["image-generation"]}
	]}}`
	get := func(model string) CatalogSuggestion {
		t.Helper()
		s, err := SuggestFromCatalog("snapshot", model, []byte(catalog))
		if err != nil || len(s.Capabilities) != 1 {
			t.Fatalf("%s: %v %+v", model, err, s)
		}
		return s
	}
	wan := get("wan3.0-720p-3")
	if len(wan.OfficialSpecs) != 1 || len(wan.Capabilities[0].Inputs) != 3 || wan.Capabilities[0].Inputs[0].MaxCount != 10 ||
		wan.Capabilities[0].Inputs[2].Name != "audios" || wan.Capabilities[0].Inputs[2].MaxCount != 5 || wan.Capabilities[0].Inputs[2].Required {
		t.Fatalf("missing video baseline: %+v", wan)
	}
	cap := wan.Capabilities[0]
	duration := cap.Parameters[len(cap.Parameters)-1]
	if duration.Name != "duration_seconds" || duration.Maximum == nil || *duration.Maximum != 30 {
		t.Fatalf("documented duration not prefilled: %+v", duration)
	}
	image := get("gpt-image-2")
	if len(image.OfficialSpecs) != 1 || !slices.Contains(image.Capabilities[0].Parameters[1].Options, "3840x2160") || len(image.Capabilities[0].Inputs) != 0 {
		t.Fatalf("image baseline should add sizes, not an undeclared edit route: %+v", image)
	}
	for _, alias := range []string{"wan3.0-720p-3-unknown", "gpt-image-2-unknown"} {
		if s := get(alias); len(s.OfficialSpecs) != 0 || len(s.Capabilities[0].Parameters) != 1 {
			t.Fatalf("nearby alias inherited official specs: %+v", s)
		}
	}
}

// Test the provided dated catalog offline when present. Its account-specific
// model/price export is not needed to build or deploy the service.
func TestCatalogSuggestionFromDatedSnapshot(t *testing.T) {
	path := os.Getenv("AICOST_SUGGESTION_TEST_CATALOG")
	if path == "" {
		t.Skip("set AICOST_SUGGESTION_TEST_CATALOG to the dated wrapped catalog export")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Catalog json.RawMessage `json:"catalog"`
		Visible []string        `json:"visible_models"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	snapshot, err := models.ImportAICostSnapshot(fixture.Catalog, models.AICostPrimaryScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	get := func(id string) CatalogSuggestion {
		t.Helper()
		s, err := SuggestFromCatalog("snapshot", id, fixture.Catalog)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return s
	}
	suggested, onlyVisible, visibleSuggested := 0, 0, 0
	withSuggestions := map[string]bool{}
	for id := range snapshot.Models {
		s := get(id)
		if len(s.Capabilities) > 0 {
			suggested++
			withSuggestions[id] = true
		}
	}
	for _, id := range fixture.Visible {
		if withSuggestions[id] {
			visibleSuggested++
		}
		if _, present := snapshot.Models[id]; !present {
			onlyVisible++
			if s := get(id); len(s.Capabilities) != 0 || !slices.Contains(s.Issues, "catalog_model_missing") {
				t.Fatalf("only-visible model %s was guessed: %+v", id, s)
			}
		}
	}
	if len(snapshot.Models) != 124 || onlyVisible != 6 || suggested < 100 {
		t.Fatalf("unexpected coverage: catalog=%d suggested=%d visibility-only=%d", len(snapshot.Models), suggested, onlyVisible)
	}
	t.Logf("catalog=%d suggested=%d review-only=%d visible-suggested=%d visibility-only=%d", len(snapshot.Models), suggested, len(snapshot.Models)-suggested, visibleSuggested, onlyVisible)
	for _, tc := range []struct {
		id      string
		want    []string
		adapter string
	}{
		{"gpt-image-2", []string{"image_generation"}, "openai_image"},
		{"gemini-3-pro-image-preview", []string{"image_generation"}, "gemini_image"},
		{"claude-fable-5", []string{"text_claude"}, "claude_messages"},
		{"gpt-image-2.6-sunburst", []string{"image_generation"}, "openai_image"},
		{"wan3.0-720p-3", []string{"video_generation"}, "aicost_video"},
		{"火山-超分-1080p", []string{"video_upscale"}, "aicost_video"},
		{"gpt-image-mj", []string{}, ""},
		{"gemini-nano-banana-2.1", []string{"image_generation"}, "gemini_image"},
	} {
		s := get(tc.id)
		ids := []string{}
		for _, c := range s.Capabilities {
			ids = append(ids, c.ID)
			if c.Adapter != tc.adapter {
				t.Errorf("%s: adapter %s, want %s", tc.id, c.Adapter, tc.adapter)
			}
		}
		slices.Sort(ids)
		if !slices.Equal(ids, tc.want) {
			t.Errorf("%s: capabilities %v, want %v", tc.id, ids, tc.want)
		}
	}
	upscale := get("火山-超分-720p").Capabilities[0]
	if !slices.Equal(upscale.Parameters[0].Options, []string{"720p"}) ||
		!slices.Equal(upscale.Parameters[1].AllowedValues, []float64{30, 60, 120, 240}) || string(upscale.Parameters[1].Default) != "30" {
		t.Errorf("lost exact upscale documentation: %+v", upscale)
	}
}
