package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/xiaoxiao"
)

type xiaoxiaoProbeTransport func(*http.Request) (*http.Response, error)

func (f xiaoxiaoProbeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type unexpectedXiaoxiaoLedger struct{ t *testing.T }

func (l unexpectedXiaoxiaoLedger) ReconcileUsage(context.Context, string, string) (aicosttest.UsageSummary, error) {
	l.t.Fatal("Xiaoxiao probe must not use a provider ledger")
	return aicosttest.UsageSummary{}, nil
}

func assertXiaoxiaoNoActualCost(t *testing.T, u OperatorProbeUpdate) {
	t.Helper()
	if u.BillingStatus != "unavailable" || u.ConsumeUSD != "" || u.RefundUSD != "" || u.NetUSD != "" || u.Stage == "reconciling" {
		t.Fatalf("invented billing: %+v", u)
	}
}

func TestConfiguredXiaoxiaoStreamUsesEditedDraftWithoutPublicationEvidence(t *testing.T) {
	const model = "gpt-6"
	posts := 0
	client, err := xiaoxiao.NewClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
		return xiaoxiaoProbeTransport(func(r *http.Request) (*http.Response, error) {
			posts++
			var got map[string]json.RawMessage
			if r.Method != "POST" || r.URL.String() != xiaoxiao.BaseURL+"/v1/chat/completions" ||
				json.NewDecoder(r.Body).Decode(&got) != nil || !rawStringIn(got["model"], model) || string(got["top_p"]) != "0.7" || string(got["stream"]) != "true" {
				t.Fatalf("wrong configured request: %s %s %v", r.Method, r.URL, got)
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"OK\"},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: client, Text: client, Ledger: unexpectedXiaoxiaoLedger{t}}}}
	form := configuredProbePreset("text_chat")
	form.Parameters = []modeltemplate.Field{{Name: "prompt", Type: "text", Label: "提示词"}, {Name: "top_p", Type: "number", Label: "Top P"}}
	stream := true
	plan, err := s.planDraftProbe(t.Context(), configuredProbeTemplate("mdl-operator-alias", form), "text_chat",
		dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Model: model, Capability: "text"},
		ConfiguredProbeInput{Stream: &stream, Parameters: rawMediaObject(t, `{"prompt":"fixture","top_p":0.7}`)})
	if err != nil {
		t.Fatal(err)
	}
	var last OperatorProbeUpdate
	s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { last = u; assertXiaoxiaoNoActualCost(t, u) })
	s.RunOperatorProbe(t.Context(), plan, func(OperatorProbeUpdate) { t.Fatal("replayed POST") })
	if last.Stage != "succeeded" || last.Text != "OK" || posts != 1 || plan.prepared.verified.Load() {
		t.Fatalf("result=%+v posts=%d", last, posts)
	}
}

func TestConfiguredXiaoxiaoVideoUsesSelectedModelAndSeconds(t *testing.T) {
	const model = "magi-2"
	var requests []string
	client, err := xiaoxiao.NewClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
		return xiaoxiaoProbeTransport(func(r *http.Request) (*http.Response, error) {
			requests = append(requests, r.Method+" "+r.URL.Path)
			body := `{"id":"original-task","status":"failed"}`
			if r.Method == "POST" {
				var fields map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&fields) != nil || !rawStringIn(fields["model"], model) || !rawStringIn(fields["resolution"], "1080p") || string(fields["seconds"]) != "8" || fields["duration"] != nil {
					t.Fatalf("bad video payload: %v", fields)
				}
				body = `{"id":"original-task","status":"queued"}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: client, Text: client}}}
	form := configuredProbePreset("video_generation")
	form.Inputs, form.Rules = nil, nil
	form.Parameters = []modeltemplate.Field{{Name: "prompt", Type: "text", Label: "提示词"}, {Name: "duration_seconds", Type: "integer", Label: "时长"}, {Name: "resolution", Type: "enum", Label: "分辨率", Options: []string{"1080p"}}}
	plan, err := s.planDraftProbe(t.Context(), configuredProbeTemplate("mdl-operator-alias", form), form.ID,
		dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Model: model, Capability: "video_generation"},
		ConfiguredProbeInput{Parameters: rawMediaObject(t, `{"prompt":"fixture","duration_seconds":8,"resolution":"1080p"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var last OperatorProbeUpdate
	s.runOperatorProbeWithObservation(t.Context(), plan, time.Second, time.Second, time.Second, time.Millisecond, func(u OperatorProbeUpdate) { last = u })
	if last.Stage != "failed" || last.UpstreamTaskID != "original-task" || !slices.Equal(requests, []string{"POST /v1/videos", "GET /v1/videos/original-task"}) || plan.Observation() == nil || !plan.Observation().XiaoxiaoConfigured {
		t.Fatalf("result=%+v requests=%v", last, requests)
	}
}

func TestXiaoxiaoGenericProbeRequiresBoundExecutionReceipt(t *testing.T) {
	const rawModel, alias = "glm-5.4", "mdl-operator-alias"
	const catalog = `{"model_name":"glm-5.4","catalog_provider":"xiaoxiao","catalog_category":"chat","endpoint":"/v1/chat/completions","xiaoxiao_execution_basis":"chat_token_usage"}`
	posts := 0
	client := configuredTextProbeUpstream{call: func(wire string, body []byte, streaming bool, emit func([]byte) error) (textstream.Result, error) {
		posts++
		if wire != wireOpenAIChat || streaming || !rawStringIn(rawMediaObject(t, string(body))["model"], rawModel) {
			t.Fatalf("non-exact dispatch: %s %v %s", wire, streaming, body)
		}
		return textstream.Result{Complete: true, RequestID: "verified-request"}, emit([]byte(`{"choices":[{"index":0,"message":{"content":"verified"}}]}`))
	}}
	s := &Service{Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Text: client, Ledger: unexpectedXiaoxiaoLedger{t}}}}
	target := dispatchRecord{Capability: "text", Model: rawModel, Scope: models.XiaoxiaoCatalogScope}
	mode := configuredProbePreset("text_chat")
	for _, raw := range []string{"", strings.Replace(catalog, rawModel, "another-model", 1), strings.Replace(catalog, "/v1/chat/completions", "/v1/responses", 1)} {
		target.Catalog = json.RawMessage(raw)
		if _, err := s.configuredProbeChoice(alias, target, mode); !errors.Is(err, ErrOperatorProbeMode) {
			t.Fatalf("unbound route: %v", err)
		}
	}
	target.Catalog = json.RawMessage(catalog)
	choice, err := s.configuredProbeChoice(alias, target, mode)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.buildConfiguredProbe(configuredProbeTemplate(alias, mode), choice, ConfiguredProbeInput{Parameters: rawMediaObject(t, `{"prompt":"fixture"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var last OperatorProbeUpdate
	s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { assertXiaoxiaoNoActualCost(t, u); last = u })
	if posts != 1 || last.Stage != "succeeded" || last.UpstreamRequestID != "verified-request" {
		t.Fatalf("posts=%d result=%+v", posts, last)
	}
}

func TestXiaoxiaoProbeTextDispatchAndResponse(t *testing.T) {
	for _, tc := range []struct {
		name, reply, stage, text string
	}{
		{"valid", `{"object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`, "succeeded", "hello"},
		{"incomplete", `{"object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":null}]}`, "failed", ""},
		{"noVisibleText", `{"object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":" "},"finish_reason":"stop"}]}`, "failed", " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const rawModel, alias = "glm-5.3-flash", "mdl-operator-alias"
			requests := 0
			client, err := xiaoxiao.NewClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
				return xiaoxiaoProbeTransport(func(r *http.Request) (*http.Response, error) {
					requests++
					var fields map[string]json.RawMessage
					if r.Method != http.MethodPost || r.URL.String() != xiaoxiao.BaseURL+"/v1/chat/completions" ||
						json.NewDecoder(r.Body).Decode(&fields) != nil || !rawStringIn(fields["model"], rawModel) ||
						string(fields["stream"]) != "false" || fields["stream_options"] != nil || string(fields["max_tokens"]) != "64" || string(fields["temperature"]) != "0.3" {
						t.Fatalf("unexpected request: %s %s %+v", r.Method, r.URL, fields)
					}
					return &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": {"request_1"}}, Body: io.NopCloser(strings.NewReader(tc.reply))}, nil
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			s := &Service{OperatorProbeQuotaPerUSD: 100, Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Text: client, Ledger: unexpectedXiaoxiaoLedger{t}}}}
			target := dispatchRecord{Model: rawModel, Scope: models.XiaoxiaoCatalogScope}
			c := configuredProbePreset("text_chat")
			maxTokens, maxTemp := 256.0, 0.75
			c.Parameters = []modeltemplate.Field{
				{Name: "prompt", Type: "text", Label: "提示词"},
				{Name: "max_output_tokens", Type: "integer", Label: "输出 Token", Maximum: &maxTokens, Default: json.RawMessage(`64`)},
				{Name: "temperature", Type: "number", Label: "采样温度", Maximum: &maxTemp, Default: json.RawMessage(`0.3`)},
			}
			choice, err := s.configuredProbeChoice(alias, target, c)
			if err != nil || choice.config.clients.ledger != nil || choice.config.contract.Billing.QuotaPerUSD != 0 {
				t.Fatalf("probe choice: %+v %v", choice, err)
			}
			for _, wrong := range []string{"text_claude", "text_responses", "text_gemini"} {
				if _, err := s.configuredProbeChoice(alias, target, configuredProbePreset(wrong)); !errors.Is(err, ErrOperatorProbeMode) {
					t.Fatalf("accepted unsupported protocol %s: %v", wrong, err)
				}
			}
			tmpl := configuredProbeTemplate(alias, c)
			input := ConfiguredProbeInput{Parameters: rawMediaObject(t, `{"prompt":"fixture"}`)}
			stream := true
			input.Stream = &stream
			if _, err := s.buildConfiguredProbe(tmpl, choice, input); !errors.Is(err, modeltemplate.ErrInvalid) || requests != 0 {
				t.Fatalf("streaming was not rejected before provider work: %v / %d requests", err, requests)
			}
			stream = false
			for _, raw := range []string{`{"prompt":"fixture","max_output_tokens":257}`, `{"prompt":"fixture","temperature":1}`} {
				if _, err := s.buildConfiguredProbe(tmpl, choice, ConfiguredProbeInput{Parameters: rawMediaObject(t, raw)}); !errors.Is(err, modeltemplate.ErrInvalid) {
					t.Fatalf("out-of-bound probe %s accepted: %v", raw, err)
				}
			}
			for _, requested := range []*bool{nil, &stream} {
				input.Stream = requested
				plan, err := s.buildConfiguredProbe(tmpl, choice, input)
				if err != nil || plan.Route == nil || plan.Route.Path != "/v1/chat/completions" || !plan.prepared.nonStreamingText {
					t.Fatalf("plan=%+v err=%v", plan, err)
				}
				if stream, text := plan.TextStreaming(); stream || !text {
					t.Fatalf("receipt would misreport stream: %v / text=%v", stream, text)
				}
				var last OperatorProbeUpdate
				s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { assertXiaoxiaoNoActualCost(t, u); last = u })
				s.RunOperatorProbe(t.Context(), plan, func(OperatorProbeUpdate) { t.Fatal("replayed plan") })
				if last.Stage != tc.stage || last.Text != tc.text || last.UpstreamRequestID != "request_1" {
					t.Fatalf("last diagnostic = %+v", last)
				}
			}
			if requests != 2 {
				t.Fatalf("requests = %d", requests)
			}
		})
	}
}

func TestXiaoxiaoProbePublishedWithoutLedger(t *testing.T) {
	const model = "glm-5.3-flash"
	now := time.Now()
	activation := func() []storeStep {
		return []storeStep{
			{sql: "to_regclass('public.model_activation_contracts')", row: storeRow{values: []any{true}}},
			{sql: "a.endpoint_type", row: storeRow{values: []any{testActivation, "text", "chat", models.XiaoxiaoCatalogScope, model, "",
				[]byte(`{"text_wire_protocols":["openai_chat"],"platform_text_config_version":1,"activation_max_output_tokens":4096}`), []byte(nil), []byte(`{"unit":"token"}`),
				testPrice, testOffering, 1, now, (*time.Time)(nil), models.PriceSource{BillingMode: models.BillingResponseUsage}}}},
		}
	}
	steps := []storeStep{
		{sql: "clock_timestamp()", row: storeRow{values: []any{now}}},
		{sql: "to_regclass('public.quote_usage_evidence')", row: storeRow{values: []any{true}}},
		{sql: "AND status='published' FOR SHARE", row: storeRow{values: []any{testOffering}}},
	}
	steps = append(steps, activation()...)
	steps = append(steps, activation()...)
	tx := &storeTx{Tx: rawMediaLookupTx{}, t: t, steps: steps}
	calls := 0
	client := configuredTextProbeUpstream{call: func(wire string, body []byte, stream bool, emit func([]byte) error) (textstream.Result, error) {
		calls++
		fields := rawMediaObject(t, string(body))
		if wire != wireOpenAIChat || stream || !rawStringIn(fields["model"], model) || string(fields["stream"]) != "false" || fields["stream_options"] != nil {
			t.Fatalf("incorrect published diagnostic request: %s %v %s", wire, stream, body)
		}
		return textstream.Result{Complete: true, RequestID: "published_test"}, emit([]byte(`{"choices":[{"index":0,"message":{"content":"verified"}}]}`))
	}}
	s := &Service{DB: rawMediaMockDB{tx: tx}, Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Text: client}}}
	plan, err := s.PlanOperatorProbe(t.Context(), testOffering, ProbeText)
	if err != nil || len(tx.steps) != 0 {
		t.Fatalf("published plan did not load the bound activation: %v / %d pending steps", err, len(tx.steps))
	}
	var last OperatorProbeUpdate
	s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { assertXiaoxiaoNoActualCost(t, u); last = u })
	if calls != 1 || last.Stage != "succeeded" || last.Text != "verified" {
		t.Fatalf("calls=%d; result=%+v", calls, last)
	}
}

type xiaoxiaoProbeMedia struct {
	MediaUpstream
	postImage func(json.RawMessage) (upstreammedia.ImageResult, error)
	postVideo func(json.RawMessage) (upstreammedia.VideoResult, error)
	getVideo  func(string) (upstreammedia.VideoStatus, error)
	content   func(string) ([]byte, error)
}

func (c xiaoxiaoProbeMedia) CreateImage(_ context.Context, raw json.RawMessage) (upstreammedia.ImageResult, error) {
	return c.postImage(raw)
}
func (c xiaoxiaoProbeMedia) CreateVideoTracked(_ context.Context, raw json.RawMessage) (upstreammedia.VideoResult, error) {
	return c.postVideo(raw)
}
func (c xiaoxiaoProbeMedia) GetVideoStatus(_ context.Context, id string) (upstreammedia.VideoStatus, error) {
	return c.getVideo(id)
}
func (c xiaoxiaoProbeMedia) GetVideoContent(_ context.Context, id string) ([]byte, error) {
	return c.content(id)
}

func TestXiaoxiaoProbeImageTrustAndOutput(t *testing.T) {
	t.Setenv("XIAOXIAO_MEDIA_HOSTS", "cdn.test.example.org, objects.test.example.org")
	var valid bytes.Buffer
	if err := png.Encode(&valid, image.NewGray(image.Rect(0, 0, 1536, 1024))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, stage string
		result      upstreammedia.ImageResult
	}{
		{"untrustedURL", "failed", upstreammedia.NewSynchronousImageResult("request_2", "https://aicost.me/image.png", nil)},
		{"differentDimensions", "succeeded", upstreammedia.NewSynchronousImageResult("request_2", "", configuredProbePNG(t))},
		{"notSynchronous", "failed", upstreammedia.ImageResult{RequestID: "request_2", TaskID: "task_invalid", Status: "queued"}},
		{"valid", "succeeded", upstreammedia.NewSynchronousImageResult("request_2", "", valid.Bytes())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const model = "gpt-image-2.6"
			posts := 0
			client := xiaoxiaoProbeMedia{postImage: func(raw json.RawMessage) (upstreammedia.ImageResult, error) {
				posts++
				body := rawMediaObject(t, string(raw))
				if body["n"] != nil || !rawStringIn(body["size"], "1536x1024") || !rawStringIn(body["model"], model) {
					t.Fatalf("incorrect image body: %s", raw)
				}
				return tc.result, nil
			}}
			s := &Service{Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: client}}}
			c := configuredProbePreset("image_generation")
			c.Parameters[1].Options = append(c.Parameters[1].Options, "1536x1024", "4000x4000")
			target := dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Model: model}
			choice, err := s.configuredProbeChoice(model, target, c)
			hosts := choice.config.contract.ResultHosts
			if err != nil || !slices.Equal(hosts, []string{"xiaoxiao.lat", "api.xiaoxiao.lat", "cdn.test.example.org", "objects.test.example.org"}) {
				t.Fatalf("incorrect result hosts %v: %v", hosts, err)
			}
			for _, unsafe := range []string{"https://sub.cdn.test.example.org/output.png", "https://aicost.me/output.png"} {
				if media.ValidateURL(unsafe, hosts) == nil {
					t.Fatalf("trusted %q", unsafe)
				}
			}
			if media.ValidateURL("https://cdn.test.example.org/output.png", hosts) != nil {
				t.Fatal("configured file host was not trusted")
			}
			tmpl := configuredProbeTemplate(model, c)
			input := ConfiguredProbeInput{Parameters: rawMediaObject(t, `{"prompt":"fixture","size":"4000x4000"}`)}
			if _, err := s.buildConfiguredProbe(tmpl, choice, input); err != nil || posts != 0 {
				t.Fatalf("configured image size rejected during planning: %v", err)
			}
			input.Parameters["size"] = json.RawMessage(`"1536x1024"`)
			plan, err := s.buildConfiguredProbe(tmpl, choice, input)
			if err != nil {
				t.Fatal(err)
			}
			var last OperatorProbeUpdate
			s.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { assertXiaoxiaoNoActualCost(t, u); last = u })
			if last.Stage != tc.stage || (len(last.Media) != 0) != (tc.stage == "succeeded") || posts != 1 {
				t.Fatalf("stage=%s bytes=%d posts=%d", last.Stage, len(last.Media), posts)
			}
		})
	}
}

func TestXiaoxiaoProbeRejectsInvalidResultHostConfiguration(t *testing.T) {
	t.Setenv("XIAOXIAO_MEDIA_HOSTS", "download.local")
	const model = "gpt-image-2.6"
	s := &Service{Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: xiaoxiaoProbeMedia{}}}}
	if _, err := s.configuredProbeChoice(model, dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Model: model}, configuredProbePreset("image_generation")); !errors.Is(err, models.ErrActivationConfiguration) {
		t.Fatalf("accepted invalid result host: %v", err)
	}
}

func TestXiaoxiaoProbeOmittedEnumsUseOnlyConfiguredChoices(t *testing.T) {
	for _, tc := range []struct {
		model, capability, field, parameters string
		options                              []string
	}{
		{"gpt-image-2.6", "image_generation", "size", `{"prompt":"fixture"}`, []string{"1536x1024", "2048x2048"}},
		{"h3-video", "video_generation", "aspect_ratio", `{"prompt":"fixture","duration_seconds":5}`, []string{"9:16", "3:4"}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			s := &Service{Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: xiaoxiaoProbeMedia{}}}}
			for _, selection := range []struct {
				options  []string
				fallback string
				want     string
			}{{tc.options, "", ""}, {tc.options[:1], "", tc.options[0]}, {tc.options, tc.options[1], tc.options[1]}} {
				c := configuredProbePreset(tc.capability)
				for i := range c.Parameters {
					if f := &c.Parameters[i]; f.Name == tc.field {
						f.Options, f.Default, f.Required = selection.options, nil, false
						if selection.fallback != "" {
							f.Default, _ = json.Marshal(selection.fallback)
						}
					}
				}
				choice, err := s.configuredProbeChoice(tc.model, dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Model: tc.model}, c)
				if err != nil {
					t.Fatal(err)
				}
				plan, err := s.buildConfiguredProbe(configuredProbeTemplate(tc.model, c), choice, ConfiguredProbeInput{Parameters: rawMediaObject(t, tc.parameters)})
				if tc.capability == "image_generation" && selection.fallback == "" {
					if err != nil || plan.prepared.body[tc.field] != nil {
						t.Fatalf("omitted optional image parameter changed: %v", err)
					}
				} else if selection.want == "" {
					if !errors.Is(err, modeltemplate.ErrInvalid) {
						t.Fatalf("omission unexpectedly fell back for a multi-choice without a default: %v", err)
					}
				} else if err != nil || !rawStringIn(plan.prepared.body[tc.field], selection.want) {
					t.Fatalf("omission did not resolve to %s: %v", selection.want, err)
				}
			}
		})
	}
}

func TestXiaoxiaoProbeVideoValidation(t *testing.T) {
	for _, tc := range []struct {
		name, stage   string
		aspect        string
		width, height int
		seconds       uint64
		goodMP4       bool
		wantFile      bool
	}{
		{"differentResolution", "succeeded", "16:9", 0, 720, 4, true, true},
		{"longerOutput", "succeeded", "16:9", 0, 480, 6, true, true},
		{"noDuration", "succeeded", "16:9", 0, 480, 0, true, true},
		{"incorrectContent", "failed", "16:9", 0, 480, 4, false, true},
		{"valid", "succeeded", "16:9", 0, 480, 4, true, true},
		{"validPortrait", "succeeded", "9:16", 480, 854, 4, true, true},
		{"differentPortrait", "succeeded", "9:16", 854, 480, 4, true, true},
		{"missingPortraitWidth", "succeeded", "9:16", 0, 854, 4, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const model, id = "h3-video", "original-task"
			posts, statusCalls, fileCalls := 0, 0, 0
			client := xiaoxiaoProbeMedia{
				postVideo: func(raw json.RawMessage) (upstreammedia.VideoResult, error) {
					posts++
					body := rawMediaObject(t, string(raw))
					if string(body["duration"]) != "5" || !rawStringIn(body["aspect_ratio"], tc.aspect) || !rawStringIn(body["resolution"], "480p") {
						t.Fatalf("incorrect video body: %s", raw)
					}
					return upstreammedia.VideoResult{TaskID: id, RequestID: "request_3", Status: "completed"}, nil
				},
				getVideo: func(taskID string) (upstreammedia.VideoStatus, error) {
					statusCalls++
					if taskID != id {
						t.Fatalf("wrong task %q", taskID)
					}
					return upstreammedia.VideoStatus{TaskID: id, Status: "completed", Width: tc.width, Height: tc.height, DurationSeconds: tc.seconds}, nil
				},
				content: func(taskID string) ([]byte, error) {
					fileCalls++
					if taskID != id || statusCalls != 1 {
						t.Fatalf("mismatched or unchecked task: %q / %d", taskID, statusCalls)
					}
					if !tc.goodMP4 {
						return []byte("not MP4"), nil
					}
					return testProbeMP4(), nil
				},
			}
			s := &Service{Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: client}}}
			c := configuredProbePreset("video_generation")
			choice, err := s.configuredProbeChoice(model, dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Model: model}, c)
			if err != nil {
				t.Fatal(err)
			}
			tmpl := configuredProbeTemplate(model, c)
			for _, raw := range []string{`{"prompt":"fixture"}`, `{"prompt":"fixture","duration_seconds":31}`,
				`{"prompt":"fixture","duration_seconds":5,"aspect_ratio":"adaptive"}`, `{"duration_seconds":5}`} {
				in := ConfiguredProbeInput{Parameters: rawMediaObject(t, raw)}
				if _, err := s.buildConfiguredProbe(tmpl, choice, in); !errors.Is(err, modeltemplate.ErrInvalid) {
					t.Fatalf("unsupported body allowed: %s / %v", raw, err)
				}
			}
			input := ConfiguredProbeInput{Parameters: rawMediaObject(t, `{"prompt":"fixture","duration_seconds":5,"aspect_ratio":"`+tc.aspect+`"}`), Files: map[string][][]byte{"images": {configuredProbePNG(t)}}}
			if _, err := s.buildConfiguredProbe(tmpl, choice, input); !errors.Is(err, modeltemplate.ErrInvalid) || posts != 0 {
				t.Fatalf("reference files not blocked during planning: %v", err)
			}
			input.Files = nil
			plan, err := s.buildConfiguredProbe(tmpl, choice, input)
			if err != nil || plan.Observation() == nil || plan.Observation().RequestedVideoSeconds != 5 || plan.Observation().RequestedVideoAspect != tc.aspect {
				t.Fatalf("plan: %+v %v", plan, err)
			}
			var last OperatorProbeUpdate
			s.runOperatorProbe(t.Context(), plan, time.Second, time.Second, time.Millisecond, func(u OperatorProbeUpdate) { assertXiaoxiaoNoActualCost(t, u); last = u })
			if last.Stage != tc.stage || (len(last.Media) != 0) != (tc.stage == "succeeded") || posts != 1 || statusCalls != 1 || (fileCalls == 1) != tc.wantFile {
				t.Fatalf("stage=%s bytes=%d posts=%d status=%d file=%d", last.Stage, len(last.Media), posts, statusCalls, fileCalls)
			}
		})
	}
}

func TestXiaoxiaoProbeRecoveryNeverUsesReceiptCostOrResubmits(t *testing.T) {
	// Invalid attempt metadata should not defer to a nominally matched ledger
	// receipt, or permit using the image result path for a synchronous model.
	s := Service{Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: xiaoxiaoProbeMedia{}, Ledger: unexpectedXiaoxiaoLedger{t}}}}
	s.ResumeOperatorProbe(t.Context(), OperatorProbeObservation{Scope: models.XiaoxiaoCatalogScope, Mode: ProbeTextToImage, Model: "gpt-image-2.6", QuotaPerUSD: 100},
		OperatorProbeUpdate{UpstreamTaskID: "unexpected", UpstreamRequestID: "previous", BillingStatus: "matched", ConsumeUSD: "1", NetUSD: "1"}, func(u OperatorProbeUpdate) {
			assertXiaoxiaoNoActualCost(t, u)
			if u.Stage != "failed" {
				t.Fatalf("unexpected recovery: %+v", u)
			}
		})
}
