package modeltemplate

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func templateWith(c Capability) Template {
	return Template{SchemaVersion: SchemaVersion, ModelID: "gpt-image-2", Capabilities: []Capability{c}}
}
func TestCapabilityRouteChangesWithImageMode(t *testing.T) {
	presets := Presets()
	for i, path := range []string{"/v1/images/generations", "/v1/videos", "/v1/videos"} {
		c := presets[i]
		if err := Validate(templateWith(c)); err != nil {
			t.Fatal(err)
		}
		route, err := ResolveRoute(c, "gpt-image-2")
		if err != nil || route.Path != path {
			t.Fatalf("route %+v %v", route, err)
		}
	}
	c := presets[0]
	c.Adapter = "https://external.invalid"
	if Validate(templateWith(c)) == nil {
		t.Fatal("arbitrary adapter accepted")
	}
	if _, err := ResolveRoute(presets[0], "../model"); err == nil {
		t.Fatal("unsafe model path")
	}
	c = presets[0]
	c.Adapter = "gemini_image"
	if r, err := ResolveRoute(c, "gemini-3-pro-image-preview"); err != nil || r.Path != "/v1beta/models/gemini-3-pro-image-preview:generateContent" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestCapabilityMediaTransportAndModerationAreExecutionSettings(t *testing.T) {
	var edit, video, upscale Capability
	for _, capability := range Presets() {
		switch capability.ID {
		case "image_generation":
			edit = imageTemplate(true)
		case "video_generation":
			video = capability
			video.Inputs = []MediaInput{referenceImage(false)}
		case "video_upscale":
			upscale = capability
		}
	}
	edit.MediaInputTransport = "url"
	edit.Parameters = append(edit.Parameters, Field{Name: "moderation", Label: "审核", Type: "enum", Options: []string{"auto"}})
	if err := Validate(templateWith(edit)); err != nil {
		t.Fatal(err)
	}
	edit.Adapter = "gemini_image"
	video.MediaInputTransport = "https://provided-by-caller.example"
	upscale.MediaInputTransport = "multipart"
	for _, invalid := range []Capability{edit, video, upscale} {
		if err := Validate(templateWith(invalid)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unsupported transport accepted: %s (%v)", invalid.ID, err)
		}
	}
}
func TestParameterDefaultsRangeAndUnknownOptions(t *testing.T) {
	min, max, step := 5.0, 15.0, 5.0
	c := Presets()[1]
	c.Parameters[1].Minimum = &min
	c.Parameters[1].Maximum = &max
	c.Parameters[1].Step = &step
	c.Parameters[1].Default = json.RawMessage("10")
	tmpl := templateWith(c)
	values := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"hello"`)}}
	result, err := Check(tmpl, values)
	if err != nil || string(result.Parameters["duration_seconds"]) != "10" {
		t.Fatalf("%+v %v", result, err)
	}
	values.Parameters["duration_seconds"] = json.RawMessage("6")
	if _, err := Check(tmpl, values); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"4", "16", "5.5", "null"} {
		values.Parameters["duration_seconds"] = json.RawMessage(n)
		if _, err := Check(tmpl, values); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %s", n)
		}
	}
	values.Parameters["duration_seconds"] = json.RawMessage("5")
	values.Parameters["secret_url"] = json.RawMessage(`"https://external.invalid"`)
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("unlisted parameter accepted")
	}
	c.Parameters[1].Default = json.RawMessage("16")
	if Validate(templateWith(c)) == nil {
		t.Fatal("invalid default accepted")
	}
}
func referenceImage(required bool) MediaInput {
	return MediaInput{Name: "images", Label: "参考图片", Required: required, MaxCount: 1, MaxBytes: 8 << 20, MIMETypes: []string{"image/png", "image/jpeg"}}
}

func imageTemplate(required bool) Capability {
	c := Presets()[0]
	c.Inputs = []MediaInput{referenceImage(required)}
	return c
}

func TestFilesUseTheSameTemplateLimitsAsPublicForm(t *testing.T) {
	c := imageTemplate(true)
	tmpl := templateWith(c)
	values := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`)}}
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("edit without image accepted")
	}
	valid := File{Field: "images", MIME: "image/png", Bytes: 32}
	values.Files = []File{valid}
	if result, err := Check(tmpl, values); err != nil || result.Route.Path != "/v1/images/edits" {
		t.Fatalf("image edit: %+v %v", result, err)
	}
	for _, bad := range []File{{Field: "images", MIME: "image/svg+xml", Bytes: 32}, {Field: "images", MIME: "image/png", Bytes: 9 << 20}, {Field: "audios", MIME: "audio/mpeg", Bytes: 30}} {
		values.Files = []File{bad}
		if _, err := Check(tmpl, values); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	values.Files = []File{valid, valid}
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("count limit ignored")
	}
	raw, _ := json.Marshal(tmpl.Public())
	if strings.Contains(string(raw), "adapter") || strings.Contains(string(raw), "/v1/") {
		t.Fatal("public schema leaked upstream wiring")
	}
}

func TestOptionalImageReferenceSwitchesRoutesAfterValidation(t *testing.T) {
	c := imageTemplate(false)
	tmpl := templateWith(c)
	values := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`)}}
	for _, tc := range []struct {
		files []File
		path  string
	}{
		{nil, "/v1/images/generations"},
		{[]File{{Field: "images", MIME: "image/png", Bytes: 32}}, "/v1/images/edits"},
		{[]File{{Field: "images", MIME: "image/svg+xml", Bytes: 32}}, ""},
		{nil, "/v1/images/generations"},
	} {
		values.Files = tc.files
		result, err := Check(tmpl, values)
		if (err != nil) != (tc.path == "") || result.Route.Path != tc.path {
			t.Fatalf("route = %+v, err = %v; want %q", result.Route, err, tc.path)
		}
	}
}

func TestMediaCombinationRules(t *testing.T) {
	c := Presets()[1]
	// Use a required tail frame plus an optional first frame to exercise the
	// co-requirement without exhausting the required reference slot first.
	c.Inputs = []MediaInput{referenceImage(false),
		{Name: "start_frame", Label: "首帧", MaxCount: 1, MaxBytes: 100, MIMETypes: []string{"image/png"}},
		{Name: "end_frame", Label: "尾帧", Required: true, MaxCount: 1, MaxBytes: 100, MIMETypes: []string{"image/png"}}}
	c.Rules = []Rule{{Type: "requires", Fields: []string{"end_frame", "start_frame"}}, {Type: "exclusive", Fields: []string{"images", "start_frame"}}}
	tmpl := templateWith(c)
	values := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`)}, Files: []File{{Field: "end_frame", MIME: "image/png", Bytes: 10}}}
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("tail without first accepted")
	}
	values.Files = append(values.Files, File{Field: "start_frame", MIME: "image/png", Bytes: 10})
	if _, err := Check(tmpl, values); err != nil {
		t.Fatal(err)
	}
	values.Files = append(values.Files, File{Field: "images", MIME: "image/png", Bytes: 10})
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("conflicting references accepted")
	}
}

func TestDraftModelTypeOnlyAllowsMatchingModes(t *testing.T) {
	for _, c := range Presets() {
		if err := Validate(templateWith(c)); err != nil {
			t.Fatalf("invalid preset %s: %v", c.ID, err)
		}
		for _, kind := range []string{"text", "image", "video", "other"} {
			valid := strings.HasPrefix(c.ID, kind+"_") && c.ID != "video_upscale"
			if err := ValidateModelType(templateWith(c), kind); (err == nil) != valid {
				t.Errorf("%s / %s: %v", kind, c.ID, err)
			}
		}
		upscale := templateWith(c)
		upscale.ModelID = "火山-超分-720p"
		if err := ValidateModelType(upscale, "video"); (err == nil) != (c.ID == "video_upscale") {
			t.Errorf("upscale / %s: %v", c.ID, err)
		}
	}
}

func TestLegacyTextImageSlotsAreReadableButNotEditable(t *testing.T) {
	chat := Capability{ID: "text_chat", Adapter: "openai_chat", Label: "Chat",
		Parameters: []Field{{Name: "prompt", Type: "text", Label: "Prompt"}},
		Inputs:     []MediaInput{referenceImage(true)},
		FieldOrder: []string{"images", "prompt"},
		Rules:      []Rule{{Type: "requires", Fields: []string{"prompt", "images"}}}}
	legacy := templateWith(chat)
	if err := Validate(legacy); err != nil {
		t.Fatalf("historical configuration no longer readable: %v", err)
	}
	if err := ValidateEditable(legacy); !errors.Is(err, ErrInvalid) {
		t.Fatalf("text image configuration accepted in a new save: %v", err)
	}
	projected := legacy.WithoutTextImageInputs()
	if err := ValidateEditable(projected); err != nil {
		t.Fatalf("projected configuration cannot be edited: %v", err)
	}
	if got := legacy.Public()[0]; len(got.Inputs) != 0 || len(got.Rules) != 0 || strings.Join(got.FieldOrder, ",") != "prompt" {
		t.Fatalf("legacy image fields leaked: %+v", got)
	}
	if got := legacy.Capabilities[0]; len(got.Inputs) != 1 || len(got.Rules) != 1 || got.FieldOrder[0] != "images" {
		t.Fatalf("historical input mutated: %+v", got)
	}
}

func TestUnifiedVideoAllowsOptionalSourcesAndKeepsLegacyReadable(t *testing.T) {
	c := Presets()[1]
	c.Inputs = []MediaInput{referenceImage(false), {Name: "videos", Label: "参考视频", MaxCount: 1, MaxBytes: 20 << 20, MIMETypes: []string{"video/mp4"}}}
	values := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`)}}
	img, vid := File{"images", "image/png", 10}, File{"videos", "video/mp4", 10}
	for _, files := range [][]File{nil, {img}, {vid}, {img, vid}} {
		values.Files = files
		if result, err := Check(templateWith(c), values); err != nil || result.Route.Path != "/v1/videos" {
			t.Fatalf("sources %v: %+v %v", files, result, err)
		}
	}
	c.Inputs = []MediaInput{referenceImage(true)}
	c.ID = "video_image_to_video"
	if err := Validate(templateWith(c)); err != nil {
		t.Fatal(err)
	}
	if err := ValidateEditable(templateWith(c)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("legacy mode accepted in a new save: %v", err)
	}
}

func TestEditableLegacyDraftMergesOnlyCompatibleModes(t *testing.T) {
	video := Presets()[1]
	video.Inputs = nil // Legacy prompt-only templates did not prefill reference images.
	image, source := video, video
	image.ID, image.Inputs = "video_image_to_video", []MediaInput{referenceImage(true)}
	source.ID, source.Inputs = "video_to_video", []MediaInput{{Name: "videos", Label: "参考视频", Required: true, MaxCount: 1, MaxBytes: 100, MIMETypes: []string{"video/mp4"}}}
	tmpl := Template{SchemaVersion: SchemaVersion, ModelID: "test-video", Capabilities: []Capability{video, image, source}}
	merged := editableLegacyDraft(tmpl)
	if len(merged.Capabilities) != 1 || len(merged.Capabilities[0].Inputs) != 2 || len(merged.Capabilities[0].Rules) != 1 ||
		merged.Capabilities[0].Inputs[0].Required || merged.Capabilities[0].Inputs[1].Required || !tmpl.Capabilities[1].Inputs[0].Required {
		t.Fatalf("wrong merge: %+v; original %+v", merged.Capabilities, tmpl.Capabilities)
	}
	tmpl.Capabilities[1].MediaInputTransport = "url"
	if kept := editableLegacyDraft(tmpl); len(kept.Capabilities) != 3 {
		t.Fatalf("merged conflicting transports: %+v", kept.Capabilities)
	}
}

func TestOptionalOrOmittedPromptAndCrossFieldOrder(t *testing.T) {
	c := imageTemplate(false)
	c.FieldOrder = []string{"images", "size", "prompt"}
	values := Values{Capability: c.ID, Files: []File{{Field: "images", MIME: "image/png", Bytes: 32}}}
	if v, err := Check(templateWith(c), values); err != nil || v.Parameters["prompt"] != nil || v.Route.Path != "/v1/images/edits" {
		t.Fatalf("reference without prompt: %+v %v", v, err)
	}
	c.Parameters = c.Parameters[1:]
	c.FieldOrder = []string{"images", "size"}
	if err := ValidateEditable(templateWith(c)); err != nil {
		t.Fatal(err)
	}
	for _, order := range [][]string{{"images"}, {"size", "size"}, {"images", "prompt"}} {
		c.FieldOrder = order
		if err := ValidateEditable(templateWith(c)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted wrong order %v: %v", order, err)
		}
	}
}

func TestInvalidEditableTemplateIsRejected(t *testing.T) {
	for _, mutate := range []func(*Capability){
		func(c *Capability) { c.Parameters = append(c.Parameters, c.Parameters[0]) },
		func(c *Capability) { c.Parameters[1].Options = []string{"x", "x"} },
		func(c *Capability) { c.Inputs[0].MaxCount = 0 },
		func(c *Capability) { c.Rules = []Rule{{Type: "requires", Fields: []string{"images", "absent"}}} },
		func(c *Capability) { c.Inputs[0].MIMETypes = []string{"video/mp4"} },
	} {
		c := imageTemplate(true)
		mutate(&c)
		if Validate(templateWith(c)) == nil {
			t.Fatalf("invalid edit accepted: %+v", c)
		}
	}
	if Validate(Template{SchemaVersion: SchemaVersion, ModelID: "../bad", Capabilities: []Capability{}}) == nil {
		t.Fatal("invalid empty template ID")
	}
}

func TestOperatorFieldsDoNotRequireModelCompatibility(t *testing.T) {
	c := Presets()[1]
	c.Adapter = "openai_chat"
	tmpl := templateWith(c)
	if err := ValidateOperatorFields(tmpl); err != nil {
		t.Fatalf("valid editor values rejected: %v", err)
	}
	if Validate(tmpl) == nil {
		t.Fatal("incompatible configuration became executable")
	}
	c.Label = ""
	if ValidateOperatorFields(templateWith(c)) == nil {
		t.Fatal("invalid field accepted")
	}
}

func TestNumericChoicesAndLinkedSizeRatio(t *testing.T) {
	c := Presets()[1]
	minSeconds, maxSeconds, step := float64(5), float64(15), float64(2)
	c.Parameters[1].Minimum, c.Parameters[1].Maximum, c.Parameters[1].Step = &minSeconds, &maxSeconds, &step
	c.Parameters[1].AllowedValues = []float64{5, 10, 15, 45}
	c.Parameters[1].Default = json.RawMessage("45")
	tmpl := templateWith(c)
	if err := Validate(tmpl); err != nil {
		t.Fatalf("explicit durations should override stale range and step: %v", err)
	}
	v := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`), "duration_seconds": json.RawMessage("6")}}
	if _, err := Check(tmpl, v); err != nil {
		t.Fatalf("intermediate duration rejected: %v", err)
	}
	for _, seconds := range []string{"5", "11", "44", "45"} {
		v.Parameters["duration_seconds"] = json.RawMessage(seconds)
		if _, err := Check(tmpl, v); err != nil {
			t.Fatalf("duration %s inside configured range rejected: %v", seconds, err)
		}
	}
	for _, seconds := range []string{"4", "46", "10.5"} {
		v.Parameters["duration_seconds"] = json.RawMessage(seconds)
		if _, err := Check(tmpl, v); err == nil {
			t.Fatalf("invalid duration %s accepted", seconds)
		}
	}
	v.Parameters["duration_seconds"] = json.RawMessage("10")
	if _, err := Check(tmpl, v); err != nil {
		t.Fatal(err)
	}
	c = Presets()[0]
	c.Parameters[1].Options = []string{"1024x1024", "1536x864"}
	c.Parameters = append(c.Parameters, Field{Name: "aspect_ratio", Label: "比例", Type: "enum", Required: true, Options: []string{"1:1", "16:9"}})
	c.Rules = []Rule{{Type: "allowed_pairs", Fields: []string{"size", "aspect_ratio"}, Pairs: [][]string{{"1024x1024", "1:1"}, {"1536x864", "16:9"}}}}
	tmpl = templateWith(c)
	v = Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`), "size": json.RawMessage(`"1024x1024"`), "aspect_ratio": json.RawMessage(`"16:9"`)}}
	if _, err := Check(tmpl, v); err == nil {
		t.Fatal("incompatible size and ratio accepted")
	}
	v.Parameters["size"] = json.RawMessage(`"1536x864"`)
	if _, err := Check(tmpl, v); err != nil {
		t.Fatal(err)
	}
}
