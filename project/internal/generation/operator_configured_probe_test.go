package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/jackc/pgx/v5"
)

func configuredProbePreset(id string) modeltemplate.Capability {
	for _, c := range modeltemplate.Presets() {
		if c.ID == "image_generation" && id == "image_edit" {
			c.ID = id
			c.Inputs = []modeltemplate.MediaInput{{Name: "images", Label: "参考图片", Required: true, MaxCount: 1, MaxBytes: 8 << 20, MIMETypes: []string{"image/png"}}}
		}
		if c.ID == id {
			return c
		}
	}
	panic("missing test preset")
}

func configuredProbeTemplate(model string, c modeltemplate.Capability) modeltemplate.Template {
	return modeltemplate.Template{SchemaVersion: modeltemplate.SchemaVersion, ModelID: model, Capabilities: []modeltemplate.Capability{c}}
}

func configuredProbePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 190, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestConfiguredProbeOptionsOnlyUseExplicitSavedRevision(t *testing.T) {
	const model = "sample-model"
	mediaClient, err := aicost.NewClient("fake-offline-token")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := configuredProbeTemplate(model, configuredProbePreset("image_edit"))
	tmpl.Capabilities[0].Label = "配置中的编辑能力"
	raw, _ := json.Marshal(tmpl)
	savedSteps := func() []storeStep {
		return []storeStep{
			{sql: "model_capability_template_versions", row: storeRow{values: []any{int64(9), raw}}},
			{sql: "WHERE model_id=$1 AND (offering_id=o.id OR offering_id IS NULL)", row: storeRow{values: []any{"image", int64(0), []byte(nil), (*time.Time)(nil)}}},
			{sql: "o.upstream_model_id", row: storeRow{values: []any{model, PrimaryCredentialScope, "published", "image_edit"}}},
		}
	}
	service := func(steps []storeStep) *Service {
		return &Service{DB: rawMediaMockDB{tx: &storeTx{Tx: rawMediaLookupTx{}, t: t, steps: steps}},
			Exits: map[string]UpstreamClients{PrimaryCredentialScope: {Media: mediaClient, Ledger: &aicosttest.Client{}}}}
	}
	s := service(savedSteps())
	options, err := s.ConfiguredProbeOptions(t.Context(), model, "")
	if err != nil || options.TemplateVersion != 9 || !slices.Equal(options.Modes, []string{"image_edit"}) || options.Capabilities[0].Label != tmpl.Capabilities[0].Label ||
		options.Routes["image_edit"] != (modeltemplate.Route{Method: "POST", Path: "/v1/images/edits"}) {
		t.Fatalf("saved options = %+v, %v", options, err)
	}
	if _, err := service(savedSteps()).PlanConfiguredProbe(t.Context(), model, "", "image_edit", ConfiguredProbeInput{TemplateVersion: 8}); !errors.Is(err, ErrOperatorProbeTemplate) {
		t.Fatalf("stale revision was not rejected: %v", err)
	}
	if _, err := service([]storeStep{{sql: "model_capability_template_versions", row: storeRow{err: pgx.ErrNoRows}}}).ConfiguredProbeOptions(t.Context(), model, ""); !errors.Is(err, ErrOperatorProbeTemplate) {
		t.Fatalf("missing saved revision fell back to an inferred capability: %v", err)
	}
	if _, err := service(nil).ConfiguredProbeOptions(t.Context(), model, testPrice); !errors.Is(err, ErrOperatorProbePrice) {
		t.Fatalf("explicit price expectation must not access a price record: %v", err)
	}
}

func TestConfiguredProbeAliasSelectsBoundConnection(t *testing.T) {
	const alias, scope, raw = "mdl-alias", "channel:sandbox", "gemini-3-pro-image-preview"
	c := configuredProbePreset("image_generation")
	c.Adapter = "gemini_image"
	s := &Service{Exits: map[string]UpstreamClients{scope: {Media: recoveryReadOnlyMedia{}}, PrimaryCredentialScope: {Media: recoveryReadOnlyMedia{}}}}
	choice, err := s.configuredProbeChoice(alias, dispatchRecord{Model: raw, Scope: scope}, c)
	if err != nil || choice.config.target.Model != raw || choice.config.target.Scope != scope || choice.route.Path != "/v1beta/models/mdl-alias:generateContent" {
		t.Fatalf("choice: %+v %v", choice, err)
	}
	if _, err := s.configuredProbeChoice(alias, dispatchRecord{Model: raw, Scope: "channel:removed"}, c); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("wrong fallback: %v", err)
	}
}

func TestUnsavedProbeValidatesAgainstBoundModel(t *testing.T) {
	const model, scope = "mdl-example", "channel:test"
	makeService := func() *Service {
		return &Service{DB: rawMediaMockDB{tx: &storeTx{Tx: rawMediaLookupTx{}, t: t, steps: []storeStep{
			{sql: "o.upstream_model_id", row: storeRow{values: []any{"raw-image", scope, "draft", "image_generation"}}},
		}}}, Exits: map[string]UpstreamClients{scope: {Media: recoveryReadOnlyMedia{}}}}
	}
	tmpl := configuredProbeTemplate(model, configuredProbePreset("image_generation"))
	plan, err := makeService().PlanConfiguredProbe(t.Context(), model, "", "image_generation", ConfiguredProbeInput{Template: &tmpl, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"fixture"`)}})
	if err != nil || plan.prepared == nil || plan.prepared.target.Model != "raw-image" || plan.prepared.savedRevision != nil {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	tmpl.ModelID = "other"
	if _, err := makeService().PlanConfiguredProbe(t.Context(), model, "", "image_generation", ConfiguredProbeInput{Template: &tmpl}); !errors.Is(err, ErrOperatorProbeInput) {
		t.Fatalf("model mismatch: %v", err)
	}
}

func TestConfiguredProbeDispatchUsesFilledImageEditAndRealSource(t *testing.T) {
	s := &Service{}
	c := configuredProbePreset("image_edit")
	c.Parameters = append(c.Parameters, modeltemplate.Field{Name: "output_format", Label: "输出格式", Type: "enum", Options: []string{"png", "webp"}, Required: true})
	tmpl := configuredProbeTemplate("gpt-image-2", c)
	data := configuredProbePNG(t)
	const prompt = `"把参考图里的红色改成蓝色"`
	var posts int
	config := operatorProbeConfig{target: dispatchRecord{Capability: "image_edit", Model: tmpl.ModelID}, clients: operatorProbeClients{media: mockProbeMedia{
		imageEdit: func(_ context.Context, body map[string]json.RawMessage, got []byte, ext string) (upstreammedia.ImageResult, error) {
			posts++
			if !bytes.Equal(got, data) || ext != "png" || string(body["prompt"]) != prompt || string(body["size"]) != `"1024x1024"` || string(body["output_format"]) != `"webp"` || body["image"] != nil {
				t.Fatalf("wrong dispatch: %s, %s, %d", body, ext, len(got))
			}
			return upstreammedia.ImageResult{}, upstreammedia.ErrTransport
		},
	}}}
	choice := configuredProbeChoice{capability: c, config: config, mode: ProbeImageToImage}
	input := ConfiguredProbeInput{TemplateVersion: 15, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(prompt), "size": json.RawMessage(`"1024x1024"`), "output_format": json.RawMessage(`"webp"`)}, Files: map[string][][]byte{"images": {data}}}
	plan, err := s.buildConfiguredProbe(tmpl, choice, input)
	if err != nil || plan.Mode != "image_edit" || !plan.ReferenceImage || plan.Prompt != "" || plan.prepared.expectedImageMIME != "image/webp" {
		t.Fatalf("unexpected diagnostic plan: %+v %v", plan, err)
	}
	var status string
	s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { status = u.Stage })
	s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { t.Fatalf("test replay: %+v", u) })
	if posts != 1 || status != "submit_unknown" {
		t.Fatalf("posts=%d; status=%s", posts, status)
	}
	input.Files["images"] = [][]byte{[]byte("filename does not make this a picture")}
	if _, err := s.buildConfiguredProbe(tmpl, choice, input); !errors.Is(err, modeltemplate.ErrInvalid) {
		t.Fatalf("corrupt fixture not rejected: %v", err)
	}
	delete(input.Files, "images")
	if _, err := s.buildConfiguredProbe(tmpl, choice, input); !errors.Is(err, modeltemplate.ErrInvalid) {
		t.Fatalf("required image not rejected: %v", err)
	}
}

type configuredImageUnionProbe struct {
	mockProbeMedia
	edit   func([]upstreammedia.ImageEditReference)
	native func(json.RawMessage)
}

func (m configuredImageUnionProbe) EditImageReferences(_ context.Context, _ map[string]json.RawMessage, refs []upstreammedia.ImageEditReference) (upstreammedia.ImageResult, error) {
	m.edit(refs)
	return upstreammedia.ImageResult{}, upstreammedia.ErrTransport
}

func (m configuredImageUnionProbe) CreateGeminiImageNative(_ context.Context, _ string, payload json.RawMessage, _ bool) (upstreammedia.ImageResult, error) {
	m.native(payload)
	return upstreammedia.ImageResult{}, upstreammedia.ErrTransport
}

func TestConfiguredImageUnionProbeForwardsMultipleFilesAndNativeOptions(t *testing.T) {
	s := &Service{}
	data := configuredProbePNG(t)
	image := configuredProbePreset("image_edit")
	image.Inputs[0].MaxCount = 2
	posts := 0
	transport := configuredImageUnionProbe{edit: func(refs []upstreammedia.ImageEditReference) {
		posts++
		if len(refs) != 2 || !bytes.Equal(refs[0].Data, data) || !bytes.Equal(refs[1].Data, data) {
			t.Fatal("missing reference files")
		}
	}, native: func(payload json.RawMessage) {
		posts++
		if !bytes.Contains(payload, []byte(`"imageSize":"2K"`)) || !bytes.Contains(payload, []byte(`"aspectRatio":"16:9"`)) {
			t.Fatalf("wrong native options: %s", payload)
		}
	}}
	cfg := operatorProbeConfig{target: dispatchRecord{Capability: "image_edit", Model: "gpt-image-2"}, clients: operatorProbeClients{media: transport}}
	choice := configuredProbeChoice{capability: image, config: cfg, mode: ProbeImageToImage, wire: "openai_images"}
	input := ConfiguredProbeInput{Parameters: map[string]json.RawMessage{"prompt": []byte(`"fixture"`), "size": []byte(`"1024x1024"`)}, Files: map[string][][]byte{"images": {data, data}}}
	plan, err := s.buildConfiguredProbe(configuredProbeTemplate("gpt-image-2", image), choice, input)
	if err != nil {
		t.Fatal(err)
	}
	s.RunOperatorProbe(t.Context(), plan, func(OperatorProbeUpdate) {})
	if posts != 1 {
		t.Fatalf("expected one multipart request, got %d", posts)
	}
	p := &operatorProbePrepared{owner: s, mode: ProbeTextToImage, target: dispatchRecord{Capability: "image_generation", Model: "gemini-3-pro-image-preview"}, contract: dispatchContract{ImageWireProtocol: "gemini_generate_content"}, upstream: operatorProbeClients{media: transport}}
	if err := p.prepareConfiguredPayload(configuredProbeChoice{}, rawMediaObject(t, `{"prompt":"fixture","resolution":"2K","aspect_ratio":"16:9"}`), ""); err != nil {
		t.Fatal(err)
	}
	s.RunOperatorProbe(t.Context(), OperatorProbePlan{prepared: p}, func(OperatorProbeUpdate) {})
	if posts != 2 {
		t.Fatalf("expected one native request, got %d total", posts)
	}
}

type successfulSavedProbeText struct {
	TextUpstream
	stream func([]byte, func([]byte) error) (textstream.Result, error)
}

func (m successfulSavedProbeText) Native(_ context.Context, payload []byte, _, _ bool, emit func([]byte) error) (textstream.Result, error) {
	return m.stream(payload, emit)
}

func TestSavedProbeUsesBusinessConfigAndLocalReceiptOnly(t *testing.T) {
	const model, rawID, operator = "mdl-diagnostic", "raw-text", "11111111-1111-4111-8111-111111111111"
	receipt := strings.Repeat("a", 64)
	mode := "text_chat"
	tmpl := configuredProbeTemplate(model, configuredProbePreset(mode))
	raw, _ := json.Marshal(tmpl)
	for _, tc := range []struct {
		name         string
		version      int64
		token, scope string
		inactive     bool
		want         error
	}{
		{"current", 7, "token", PrimaryCredentialScope, false, nil},
		{"old revision", 8, "token", PrimaryCredentialScope, false, ErrOperatorProbeTemplate},
		{"changed token", 7, "new-token", PrimaryCredentialScope, false, ErrOperatorProbeTemplate},
		{"changed scope", 7, "token", "channel:other", false, ErrOperatorProbeTemplate},
		{"inactive operator", 7, "token", PrimaryCredentialScope, true, models.ErrCatalogForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := func(version int64, token string) []storeStep {
				return []storeStep{rowStep("to_regclass('public.model_current_configurations')", true),
					rowStep("FROM public.model_current_configurations", version, token, raw, time.Now(), rawID, "text", "published", testOffering, model)}
			}
			identity := func(scope string) storeStep {
				return rowStep("SELECT o.upstream_model_id", rawID, scope, "published", "text")
			}
			steps := append(config(7, "token"), identity(PrimaryCredentialScope), writeStep("SELECT public.lock_model_execution_configuration"))
			steps = append(steps, config(tc.version, tc.token)...)
			if tc.version == 7 && tc.token == "token" {
				steps = append(steps, identity(tc.scope))
				if tc.scope == PrimaryCredentialScope {
					if tc.inactive {
						steps = append(steps, storeStep{sql: "FROM public.operators", row: storeRow{err: pgx.ErrNoRows}})
					} else {
						steps = append(steps, rowStep("FROM public.operators", operator))
					}
				}
			}
			tx := &storeTx{Tx: rawMediaLookupTx{}, t: t, steps: steps}
			posts := 0
			text := successfulSavedProbeText{stream: func(body []byte, emit func([]byte) error) (textstream.Result, error) {
				posts++
				if !bytes.Contains(body, []byte(`"model":"raw-text"`)) || !bytes.Contains(body, []byte(`"content":"fixture"`)) {
					t.Fatalf("unexpected upstream body: %s", body)
				}
				return textstream.Result{Complete: true}, emit([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"verified\"}}]}\n\n"))
			}}
			s := &Service{DB: rawMediaMockDB{tx: tx}, Exits: map[string]UpstreamClients{PrimaryCredentialScope: {Text: text}}}
			plan, err := s.PlanConfiguredProbe(t.Context(), model, "", mode, ConfiguredProbeInput{TemplateVersion: 7, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"fixture"`)}})
			if err != nil || plan.prepared.savedRevision == nil {
				t.Fatalf("saved plan: %v", err)
			}
			var result OperatorProbeUpdate
			s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { result = u })
			if result.Stage != "failed" || plan.prepared.used.Load() {
				t.Fatalf("unreserved plan dispatched: %+v", result)
			}
			if err := s.BindConfiguredProbeReceipt(t.Context(), plan, operator, receipt); !errors.Is(err, tc.want) || len(tx.steps) != 0 || (plan.prepared.sourceReceipt == receipt) != (tc.want == nil) {
				t.Fatalf("bind: err=%v, SQL steps=%d, receipt=%q", err, len(tx.steps), plan.prepared.sourceReceipt)
			}
			if tc.want == nil {
				s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { result = u })
				s.RunOperatorProbe(t.Context(), plan, func(OperatorProbeUpdate) { t.Fatal("duplicate dispatch") })
				if posts != 1 || result.Stage != "succeeded" || result.Text != "verified" {
					t.Fatalf("unexpected result: posts=%d, stage=%s", posts, result.Stage)
				}
			}
		})
	}
}

func TestConfiguredProbeVideoUsesConfiguredFilesAndDuration(t *testing.T) {
	s := &Service{}
	c := configuredProbePreset("video_generation")
	c.Inputs = []modeltemplate.MediaInput{
		{Name: "start_frame", Label: "首帧", Required: true, MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}},
		{Name: "end_frame", Label: "尾帧", MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}},
	}
	c.Rules = []modeltemplate.Rule{{Type: "requires", Fields: []string{"end_frame", "start_frame"}}}
	tmpl := configuredProbeTemplate("test-video-model", c)
	choice := configuredProbeChoice{mode: ProbeTextToVideo, wire: "openai_videos", capability: c, config: operatorProbeConfig{
		target:   dispatchRecord{Capability: "video_generation", Model: tmpl.ModelID},
		contract: dispatchContract{RawVideoSources: map[string]int{"start_frame": 1, "end_frame": 1}, VideoDurationAs: "duration"},
	}}
	data := configuredProbePNG(t)
	input := ConfiguredProbeInput{Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"operator motion"`), "duration_seconds": json.RawMessage(`11`)},
		Files: map[string][][]byte{"start_frame": {data}, "end_frame": {data}}}
	plan, err := s.buildConfiguredProbe(tmpl, choice, input)
	if err != nil || !plan.ReferenceImage || plan.Mode != "video_generation" || plan.prepared.mode != ProbeImageToVideo || !slices.EqualFunc(plan.prepared.videoFile, []string{"start_frame", "end_frame"}, func(upload upstreammedia.VideoUpload, field string) bool {
		return field == upload.Field && upload.ContentType == "image/png" && bytes.Equal(data, upload.Data)
	}) || string(plan.prepared.body["duration"]) != "11" || plan.prepared.body["count"] != nil {
		t.Fatalf("incorrect frame or duration binding: %+v %v", plan, err)
	}
	input.Parameters["duration_seconds"] = json.RawMessage(`21`)
	if plan, err := s.buildConfiguredProbe(tmpl, choice, input); err != nil || string(plan.prepared.body["duration"]) != "21" {
		t.Fatalf("configured duration was rejected or replaced: %+v %v", plan, err)
	}
	input.Parameters["duration_seconds"] = json.RawMessage(`0`)
	if _, err := s.buildConfiguredProbe(tmpl, choice, input); !errors.Is(err, modeltemplate.ErrInvalid) {
		t.Fatalf("invalid duration accepted or silently replaced: %v", err)
	}
}

func TestConfiguredProbeProjectsImageRoutesFromOneSavedCapability(t *testing.T) {
	s := &Service{}
	c := configuredProbePreset("image_generation")
	c.Inputs = configuredProbePreset("image_edit").Inputs
	c.Inputs[0].Required = false
	c.FieldOrder = []string{"images", "prompt", "size"}
	tmpl := configuredProbeTemplate("gpt-image-2", c)
	forms := configuredProbeForms(c, false)
	if len(forms) != 2 || len(forms[0].Inputs) != 0 || !forms[1].Inputs[0].Required || c.Inputs[0].Required ||
		!slices.Equal(forms[0].FieldOrder, []string{"prompt", "size"}) || !slices.Equal(forms[1].FieldOrder, c.FieldOrder) {
		t.Fatalf("incorrect projected forms: %+v", forms)
	}
	input := ConfiguredProbeInput{Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`)}}
	for i, id := range []string{"image_generation", "image_edit"} {
		form := forms[i]
		route, _ := modeltemplate.ResolveRoute(form, tmpl.ModelID)
		choice := configuredProbeChoice{capability: form, templateID: c.ID, mode: ProbeTextToImage, route: route, wire: "openai_images",
			config: operatorProbeConfig{target: dispatchRecord{Capability: id}}}
		if i == 1 {
			choice.mode = ProbeImageToImage
			if _, err := s.buildConfiguredProbe(tmpl, choice, input); !errors.Is(err, modeltemplate.ErrInvalid) {
				t.Fatalf("edit probe accepted without an image: %v", err)
			}
			input.Files = map[string][][]byte{"images": {configuredProbePNG(t)}}
			delete(input.Parameters, "prompt") // A real reference can be sent without a prompt.
		}
		plan, err := s.buildConfiguredProbe(tmpl, choice, input)
		if err != nil || plan.Mode != id || plan.ReferenceImage != (i == 1) {
			t.Fatalf("%s: %+v %v", id, plan, err)
		}
		if i == 1 && plan.prepared.body["prompt"] != nil {
			t.Fatalf("reference-only request synthesized a prompt: %s", plan.prepared.body["prompt"])
		}
		if plan.Route == nil || *plan.Route != route || plan.prepared.target.Capability != id {
			t.Fatalf("incorrect endpoint or route for %s", id)
		}
	}
	referenceOnly := c
	referenceOnly.Parameters = c.Parameters[1:]
	if forms := configuredProbeForms(referenceOnly, false); len(forms) != 1 || forms[0].ID != "image_edit" {
		t.Fatalf("template without a prompt exposed text-to-image: %+v", forms)
	}
	c.Inputs[0].Required = true
	if forms := configuredProbeForms(c, false); len(forms) != 1 || forms[0].ID != "image_edit" {
		t.Fatalf("required image exposed prompt-only probe: %+v", forms)
	}
}

func TestConfiguredVideoProbeKeepsExplicitReferenceWireNames(t *testing.T) {
	s := &Service{}
	c := configuredProbePreset("video_generation")
	c.Inputs = []modeltemplate.MediaInput{
		{Name: "images", Label: "通用参考", MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}},
		{Name: "style_references", Label: "风格参考", MaxCount: 2, MaxBytes: 1024, MIMETypes: []string{"image/png"}},
	}
	c.Parameters = append(c.Parameters,
		modeltemplate.Field{Name: "quality", Label: "质量", Type: "enum", Options: []string{"channel-tier"}},
		modeltemplate.Field{Name: "audio", Label: "生成音轨", Type: "boolean", Default: json.RawMessage(`false`)})
	tmpl := configuredProbeTemplate("minimax-h3-768p-930-8-22", c)
	choice := configuredProbeChoice{mode: ProbeTextToVideo, wire: "openai_videos", capability: c, config: operatorProbeConfig{
		target:   dispatchRecord{Capability: "video_generation", Model: tmpl.ModelID},
		contract: dispatchContract{RawVideoSources: map[string]int{"images": 1, "style_references": 2}, PlatformVideoUploads: map[string]models.VideoUploadInput{}, VideoDurationAs: "duration"},
	}}
	data := configuredProbePNG(t)
	plan, err := s.buildConfiguredProbe(tmpl, choice, ConfiguredProbeInput{
		Parameters: rawMediaObject(t, `{"prompt":"fixture","duration_seconds":11,"quality":"channel-tier"}`),
		Files:      map[string][][]byte{"images": {data}, "style_references": {data, data}},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := plan.prepared
	if !slices.EqualFunc(p.videoFile, []string{"images", "style_references", "style_references"}, func(f upstreammedia.VideoUpload, want string) bool { return f.Field == want }) ||
		string(p.body["audio"]) != "false" || string(p.body["quality"]) != `"channel-tier"` || string(p.body["duration"]) != "11" {
		t.Fatalf("operator settings were not preserved: files=%d settings=%s", len(p.videoFile), p.payload)
	}
}

type configuredClaudeUpstream struct{ TextUpstream }

func TestConfiguredTextProbeUsesNativeImageParts(t *testing.T) {
	for _, tc := range []struct{ capability, wire, field, imagePart string }{
		{"text_chat", wireOpenAIChat, "messages", "image_url"},
		{"text_responses", wireOpenAIResponses, "input", "input_image"},
		{"text_claude", wireAnthropic, "", ""},
	} {
		t.Run(tc.capability, func(t *testing.T) {
			c := configuredProbePreset(tc.capability)
			c.Inputs = []modeltemplate.MediaInput{{Name: "images", Label: "Image", Required: true, MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}}}
			model := configuredProbeTemplate("offline-text", c)
			choice := configuredProbeChoice{capability: c, mode: ProbeText, wire: tc.wire, config: operatorProbeConfig{
				target: dispatchRecord{Model: model.ModelID, Capability: "text"}, contract: dispatchContract{MaxOutputTokens: 4096}, text: configuredClaudeUpstream{},
			}}
			in := ConfiguredProbeInput{Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"fixture"`)}, Files: map[string][][]byte{"images": {configuredProbePNG(t)}}}
			plan, err := (&Service{}).buildConfiguredProbe(model, choice, in)
			if tc.field == "" {
				if err == nil {
					t.Fatal("unsupported media passed")
				}
				return
			}
			if err != nil || !plan.ReferenceImage || !bytes.Contains(plan.prepared.body[tc.field], []byte(`"type":"`+tc.imagePart+`"`)) || !bytes.Contains(plan.prepared.body[tc.field], []byte("data:image/png;base64,")) {
				t.Fatalf("inline native request not created: %+v %v", plan, err)
			}
		})
	}
}

func (configuredClaudeUpstream) Native(_ context.Context, body []byte, anthropic, stream bool, emit func([]byte) error) (textstream.Result, error) {
	if !anthropic || !stream || !bytes.Contains(body, []byte(`"content":"custom"`)) || !bytes.Contains(body, []byte(`"max_tokens":73`)) || !bytes.Contains(body, []byte(`"temperature":0.3`)) {
		return textstream.Result{}, errors.New("wrong Claude request")
	}
	err := emit([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"done\"}}\n\n"))
	return textstream.Result{Complete: err == nil}, err
}

func TestConfiguredProbeClaudeKeepsTemperatureAndExtractsNativeText(t *testing.T) {
	s := &Service{}
	c := configuredProbePreset("text_claude")
	c.Parameters = append(c.Parameters, modeltemplate.Field{Name: "temperature", Label: "温度", Type: "number"},
		modeltemplate.Field{Name: "max_output_tokens", Label: "输出上限", Type: "integer", Default: json.RawMessage("73")})
	tmpl := configuredProbeTemplate("test-claude", c)
	config := operatorProbeConfig{target: dispatchRecord{Model: tmpl.ModelID, Capability: "text"}, contract: dispatchContract{MaxOutputTokens: 4096}, text: configuredClaudeUpstream{}}
	plan, err := s.buildConfiguredProbe(tmpl, configuredProbeChoice{capability: c, config: config, mode: ProbeText, wire: wireAnthropic},
		ConfiguredProbeInput{Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"custom"`), "temperature": json.RawMessage("0.3")}})
	if err != nil {
		t.Fatal(err)
	}
	var got OperatorProbeUpdate
	s.runOperatorProbe(t.Context(), plan, time.Second, time.Second, time.Millisecond, func(u OperatorProbeUpdate) { got = u })
	if got.Stage != "succeeded" || got.Text != "done" {
		t.Fatalf("unexpected text result: %+v", got)
	}
}

type configuredTextProbeUpstream struct {
	TextUpstream
	call func(string, []byte, bool, func([]byte) error) (textstream.Result, error)
}

func (u configuredTextProbeUpstream) Native(_ context.Context, body []byte, anthropic, stream bool, emit func([]byte) error) (textstream.Result, error) {
	wire := wireOpenAIChat
	if anthropic {
		wire = wireAnthropic
	}
	return u.call(wire, body, stream, emit)
}

func (u configuredTextProbeUpstream) Responses(_ context.Context, body []byte, stream bool, emit func([]byte) error) (textstream.Result, error) {
	return u.call(wireOpenAIResponses, body, stream, emit)
}

func (u configuredTextProbeUpstream) Gemini(_ context.Context, body []byte, stream bool, emit func([]byte) error) (textstream.Result, error) {
	return u.call(wireGeminiText, body, stream, emit)
}

func TestConfiguredTextProbeSelectsNativeResponseMode(t *testing.T) {
	const model = "offline-text"
	const chatJSON = `{"choices":[{"index":1,"message":{"content":"other choice"}},{"index":0,"message":{"content":"hello world"}}]}`
	const responsesJSON = `{"object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello world"}]}]}`
	const geminiJSON = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello world"}]},"finishReason":"STOP"}]}`
	const claudeJSON = `{"content":[{"type":"text","text":"hello "},{"type":"thinking","text":"ignored"},{"type":"text","text":"world"}]}`
	for _, tc := range []struct {
		mode, wire, path, json string
		frames                 []string
		images                 bool
	}{
		{"text_chat", wireOpenAIChat, "/v1/chat/completions", chatJSON,
			[]string{"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello \"}}]}\n\n", "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"world\"}}]}\n\n"}, false},
		{"text_chat", wireOpenAIChat, "/v1/chat/completions", chatJSON,
			[]string{"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello world\"}}]}\n\n"}, true},
		{"text_responses", wireOpenAIResponses, "/v1/responses", responsesJSON,
			[]string{"data: {\"type\":\"response.completed\",\"response\":" + responsesJSON + "}\n\n"}, false},
		{"text_responses", wireOpenAIResponses, "/v1/responses", responsesJSON,
			[]string{"data: {\"type\":\"response.completed\",\"response\":" + responsesJSON + "}\n\n"}, true},
		{"text_gemini", wireGeminiText, "/v1beta/models/" + model + ":generateContent", geminiJSON, []string{"data: " + geminiJSON + "\n\n"}, false},
		{"text_claude", wireAnthropic, "/v1/messages", claudeJSON,
			[]string{"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello world\"}}\n\n"}, false},
	} {
		name := tc.mode
		if tc.images {
			name += "_images"
		}
		for _, requested := range []string{"default", "true", "false"} {
			t.Run(name+"/"+requested, func(t *testing.T) {
				stream := requested != "false"
				input := ConfiguredProbeInput{Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"fixture"`)}}
				if requested != "default" {
					input.Stream = &stream
				}
				c := configuredProbePreset(tc.mode)
				if tc.images {
					c.Inputs = []modeltemplate.MediaInput{{Name: "images", Label: "Image", Required: true, MaxCount: 1, MaxBytes: 1024, MIMETypes: []string{"image/png"}}}
					input.Files = map[string][][]byte{"images": {configuredProbePNG(t)}}
				}
				calls, liveUpdates := 0, 0
				client := configuredTextProbeUpstream{call: func(wire string, body []byte, streamed bool, emit func([]byte) error) (textstream.Result, error) {
					calls++
					fields := bridgeTestBody(t, string(body))
					if wire != tc.wire || streamed != stream || string(fields["stream"]) != strconv.FormatBool(stream) ||
						(tc.wire == wireOpenAIChat && (fields["stream_options"] != nil) != stream) ||
						(tc.images && !bytes.Contains(body, []byte("data:image/png;base64,"))) {
						t.Fatalf("incorrect provider dispatch: %s %v %s", wire, streamed, body)
					}
					frames := tc.frames
					if !stream {
						frames = []string{tc.json}
					}
					for _, frame := range frames {
						if err := emit([]byte(frame)); err != nil {
							t.Fatal(err)
						}
					}
					return textstream.Result{Complete: true, RequestID: "probe-1"}, nil
				}}
				s := &Service{Exits: map[string]UpstreamClients{PrimaryCredentialScope: {Text: client}}}
				choice, err := s.configuredProbeChoice(model, dispatchRecord{Model: model, Scope: PrimaryCredentialScope}, c)
				if err != nil {
					t.Fatal(err)
				}
				plan, err := s.buildConfiguredProbe(configuredProbeTemplate(model, c), choice, input)
				path := tc.path
				if tc.mode == "text_gemini" && stream {
					path = strings.TrimSuffix(path, ":generateContent") + ":streamGenerateContent?alt=sse"
				}
				if err != nil || plan.Route == nil || plan.Route.Path != path {
					t.Fatalf("wrong planned endpoint: %+v, %v", plan, err)
				}
				var got OperatorProbeUpdate
				s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) {
					got = u
					if u.Stage == "running" && u.Text != "" {
						liveUpdates++
					}
				})
				if calls != 1 || got.Stage != "succeeded" || got.Text != "hello world" || got.UpstreamRequestID != "probe-1" || (liveUpdates > 0) != stream {
					t.Fatalf("incorrect probe result: %+v, calls=%d, live updates=%d", got, calls, liveUpdates)
				}
			})
		}
	}
}
