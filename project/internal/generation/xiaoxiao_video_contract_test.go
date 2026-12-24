package generation

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/xiaoxiao"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

func TestXiaoxiaoVideoAdmissionSharesExactWireBoundaries(t *testing.T) {
	const base = `{"model":"h3-video","prompt":"fixture"`
	for suffix, valid := range map[string]bool{
		`,"seconds":4}`: true, `,"duration":30,"aspect_ratio":"21:9","resolution":"480p"}`: true, `,"seconds":4,"seed":42}`: true,
		`}`: false, `,"seconds":3}`: false, `,"seconds":31}`: false, `,"seconds":4.0}`: false,
		`,"seconds":4,"duration":4}`: false, `,"seconds":4,"resolution":"720p"}`: false,
		`,"seconds":4,"aspect_ratio":"adaptive"}`: false, `,"seconds":4,"audio":true}`: false,
		`,"seconds":4,"size":"480p"}`: false, `,"seconds":4,"quality":"high"}`: false,
	} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(base+suffix), &fields); err != nil {
			t.Fatal(err)
		}
		if err := validateXiaoxiaoMediaRequest("video_generation", fields); valid && err != nil || !valid && !errors.Is(err, ErrStoreInput) {
			t.Errorf("request %s: expected valid=%v, got %v", suffix, valid, err)
		}
	}
}

func omniVideoContract() xiao.VideoContract {
	return xiao.VideoContract{Model: "Gemini Omni 1.2 Flash", BillingUnit: pricing.Request, PromptMaxRunes: 25000,
		Resolutions:  map[string]xiao.VideoDurationBounds{"360p": {Minimum: 3, Maximum: 15}, "720p": {Minimum: 3, Maximum: 15}, "1080p": {Minimum: 3, Maximum: 11}},
		AspectRatios: []string{"16:9", "9:16"}, DefaultResolution: "720p", DefaultSeconds: 5}
}

func omniVideoCatalog() json.RawMessage {
	spec := omniVideoContract()
	catalog, _ := json.Marshal(map[string]any{"model_name": spec.Model, "catalog_provider": "xiaoxiao", "catalog_category": "video",
		"endpoint":    "POST /v1/videos · GET /v1/videos/{id}",
		"description": "Gemini Omni 1.2 Flash 原生音视频生成线路（POST /v1/videos · 一口价 ¥0.4/次，自带同步音轨）。\n• 清晰度与时长：360P / 720P 支持 3–15 整数秒，1080P 支持 3–11 整数秒（默认 720P、5 秒）；画幅支持 16:9 / 9:16。\n• 支持模式：文生视频（0 图）、首帧图生（1 图）。\n• 提示词与保障：提示词 1–25,000 字；一口价 ¥0.4/次。"})
	return catalog
}

func TestXiaoxiaoNativeVideoQuoteAndWireKeepSeparateFields(t *testing.T) {
	video := omniVideoContract()
	const options = `{"effects":["ink",true],"seed":9}`
	body, admission, err := prepareGeneration(SubmitRequest{
		ModelID: video.Model, Capability: "video_generation", IdempotencyKey: "fixture", rawMedia: RawVideo,
		Body: json.RawMessage(`{"prompt":"fixture","seconds":8,"resolution":"720p","vendor_option":` + options + `}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	quote, err := normalizeRawMediaQuoteParameters("video_generation", admission.RequestParameters, map[string]pricing.ParameterSpec{
		"count": {Minimum: 3, Maximum: 15}, "resolution": {Values: []string{"720p"}},
	}, true)
	if err != nil || string(quote) != `{"count":8,"resolution":"720p"}` {
		t.Fatalf("incorrect quote projection: %s (%v)", quote, err)
	}
	req := SubmitRequest{rawMedia: RawVideo, Capability: "video_generation"}
	if err := bindRawMediaContract(t.Context(), req, body, quote, dispatchContract{XiaoxiaoVideo: &video}); err != nil {
		t.Fatal(err)
	}
	body["model"], _ = json.Marshal(video.Model)
	if err := validateXiaoxiaoMediaRequest(req.Capability, body, &video); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	client, err := xiaoxiao.NewClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
		return xiaoxiaoProbeTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			var fields map[string]json.RawMessage
			if req.Method != http.MethodPost || req.URL.Path != "/v1/videos" || json.NewDecoder(req.Body).Decode(&fields) != nil ||
				string(fields["vendor_option"]) != options || string(fields["seconds"]) != "8" || fields["count"] != nil {
				t.Fatalf("incorrect Xiaoxiao video payload: %s %v", req.URL.Path, fields)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"fixture-task","status":"queued"}`))}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := client.CreateVideoWithContract(t.Context(), video, payload); err != nil || got.TaskID != "fixture-task" || calls != 1 {
		t.Fatalf("unexpected transport outcome: %+v, %v, calls=%d", got, err, calls)
	}
}

func TestXiaoxiaoVideoReservationDoesNotCoverReferenceMedia(t *testing.T) {
	video := omniVideoContract()
	contract := dispatchContract{XiaoxiaoVideo: &video}
	for _, tc := range []struct {
		body  string
		files []upstreammedia.VideoUpload
	}{
		{`{"videos":["https://example.com/ref.mp4"]}`, nil},
		{`{"input_video":"https://example.com/ref.mp4"}`, nil},
		{`{}`, []upstreammedia.VideoUpload{{Field: "videos", ContentType: "video/mp4", Data: []byte{1}}}},
	} {
		req := SubmitRequest{Capability: "video_generation", rawMedia: RawVideo, videoFiles: tc.files}
		body := rawMediaObject(t, tc.body)
		if err := bindRawMediaContract(t.Context(), req, body, []byte(`{"count":5,"resolution":"720p"}`), contract); !errors.Is(err, ErrAdmission) {
			t.Fatalf("unsupported secondary billing dimension accepted: body=%s files=%d err=%v", tc.body, len(tc.files), err)
		}
	}
}

func TestBoundXiaoxiaoVideoRuntime(t *testing.T) {
	spec := omniVideoContract()
	d := dispatchRecord{Model: spec.Model, Scope: models.XiaoxiaoCatalogScope, BillingMode: models.BillingResponseUsage,
		Capability: "video_generation", TaskID: "t1", Catalog: omniVideoCatalog(), RequestParameters: json.RawMessage(`{"count":15,"resolution":"720p"}`)}
	d.Constraints, _ = json.Marshal(dispatchContract{XiaoxiaoVideo: &spec, ResponseUnit: pricing.Request})
	contract, _, err := readContract(d)
	if err != nil || contract.XiaoxiaoVideo == nil || !contract.XiaoxiaoVideo.Equal(spec) || contract.ResponseUnit != pricing.Request {
		t.Fatalf("frozen contract rejected: %+v %v", contract, err)
	}
	statement := d
	statement.BillingMode = models.BillingXiaoxiaoStatement
	if _, _, err := readContract(statement); !errors.Is(err, ErrAdmission) {
		t.Fatalf("statement route admitted without frozen terms: %v", err)
	}
	if probe, _, err := readDiagnosticContract(statement); err != nil || probe.XiaoxiaoVideo == nil || probe.XiaoxiaoStatement != nil {
		t.Fatalf("published video diagnostics require settlement terms or lost the route: %+v %v", probe, err)
	}
	statement.XiaoxiaoTerms = &xiaoxiaoStatementTerms{QuotaPerCNY: 500000, Markup: "10"}
	contract, _, err = readContract(statement)
	if err != nil || contract.XiaoxiaoStatement == nil || contract.ResponseUnit != pricing.Request || !contract.XiaoxiaoVideo.Equal(spec) {
		t.Fatalf("statement lost bound request-priced video route: %+v %v", contract, err)
	}
	for _, corrupt := range []json.RawMessage{
		json.RawMessage(`{}`),
		json.RawMessage(strings.Replace(string(d.Constraints), `"default_seconds":5`, `"default_seconds":6`, 1)),
		json.RawMessage(strings.Replace(string(d.Constraints), `"response_billing_unit":"request"`, `"response_billing_unit":"second"`, 1)),
	} {
		broken := d
		broken.Constraints = corrupt
		if _, _, err := readContract(broken); !errors.Is(err, ErrAdmission) {
			t.Fatalf("accepted corrupted contract %s: %v", corrupt, err)
		}
		broken = statement
		broken.Constraints = corrupt
		if _, _, err := readContract(broken); !errors.Is(err, ErrAdmission) {
			t.Fatalf("statement accepted corrupted contract %s: %v", corrupt, err)
		}
	}
	validPrompt, _ := json.Marshal(strings.Repeat("剧", 25000))
	tooLongPrompt, _ := json.Marshal(strings.Repeat("剧", 25001))
	body := map[string]json.RawMessage{"model": json.RawMessage(`"Gemini Omni 1.2 Flash"`), "prompt": validPrompt, "vendor_option": json.RawMessage(`{"style":"ink"}`)}
	if err := validateXiaoxiaoMediaRequest(d.Capability, body, &spec); err != nil || string(body["seconds"]) != "5" || !rawStringIn(body["resolution"], "720p") || body["aspect_ratio"] != nil || string(body["vendor_option"]) != `{"style":"ink"}` {
		t.Fatalf("default prompt-only request rejected: %v", err)
	}
	for field, raw := range map[string]json.RawMessage{"seconds": json.RawMessage(`2`), "resolution": json.RawMessage(`"480p"`),
		"aspect_ratio": json.RawMessage(`"21:9"`), "prompt": tooLongPrompt, "mode": json.RawMessage(`"text_to_video"`), "images": json.RawMessage(`[]`)} {
		rejected := rawMediaObject(t, `{"model":"Gemini Omni 1.2 Flash","prompt":"fixture"}`)
		rejected[field] = raw
		if err := validateXiaoxiaoMediaRequest(d.Capability, rejected, &spec); !errors.Is(err, ErrStoreInput) {
			t.Fatalf("accepted unsupported field %s: %v", field, err)
		}
	}
	for _, seconds := range []uint64{0, 4, 15} {
		o, err := xiaoxiaoVideoObservation(d, contract, upstreammedia.VideoStatus{TaskID: "t1", Status: "completed", DurationSeconds: seconds})
		if err != nil || o.Usage != (pricing.Usage{Requests: 1}) || o.Reference != "xiaoxiao-video:t1" || o.RequestedSeconds != 15 || o.ActualSeconds != float64(seconds) {
			t.Fatalf("fixed request usage for reported %ds: %+v %v", seconds, o, err)
		}
	}
	for _, r := range []upstreammedia.VideoStatus{{TaskID: "different", Status: "completed"}, {TaskID: "t1", Status: "failed"}} {
		if _, err := xiaoxiaoVideoObservation(d, contract, r); !errors.Is(err, ErrEvidence) {
			t.Fatalf("accepted mismatched completion: %+v %v", r, err)
		}
	}
	d.RequestParameters = json.RawMessage(`{"count":12,"resolution":"1080p"}`)
	if _, err := xiaoxiaoVideoObservation(d, contract, upstreammedia.VideoStatus{TaskID: "t1", Status: "completed"}); !errors.Is(err, ErrEvidence) {
		t.Fatal("accepted forbidden resolution / duration pair", err)
	}
}

func TestMuseStatementUsesReportedDurationDespiteGeometryDifferences(t *testing.T) {
	const model = "Muse Video 2.0"
	catalog := json.RawMessage(`{"model_name":"Muse Video 2.0","catalog_provider":"xiaoxiao","catalog_category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","description":"Muse Video 2.0 满参原生 720P 有声视频生成（POST /v1/videos · 按输出秒数 ¥0.15/秒，不加收参考视频费）。\n• 清晰度与时长：固定 720P 输出；支持 4–30 连续整数秒（默认 5 秒）；画幅支持 auto / 16:9 / 9:16 / 1:1 / 4:3 / 3:4。\n• 全模态参考：支持文生与全模态参考。\n• 提示词与保障：提示词最长 10,000 字；按输出秒数 ¥0.15/秒。"}`)
	video, ok := models.XiaoxiaoVideoExecutionContract(model, catalog)
	if !ok || video.BillingUnit != pricing.Second {
		t.Fatalf("bad test catalog: %+v", video)
	}
	d := dispatchRecord{Model: model, Scope: models.XiaoxiaoCatalogScope, BillingMode: models.BillingXiaoxiaoStatement,
		Capability: "video_generation", TaskID: "muse-task", Catalog: catalog, XiaoxiaoTerms: &xiaoxiaoStatementTerms{QuotaPerCNY: 500000, Markup: "10"},
		RequestParameters: json.RawMessage(`{"count":10,"resolution":"720p","aspect_ratio":"9:16"}`)}
	d.Constraints, _ = json.Marshal(dispatchContract{XiaoxiaoVideo: &video})
	contract, _, err := readContract(d)
	if err != nil || contract.ResponseUnit != pricing.Second {
		t.Fatalf("bad second-based dispatch: %+v %v", contract, err)
	}
	for _, c := range []struct {
		seconds       uint64
		width, height int
		valid         bool
	}{{6, 720, 1280, true}, {0, 720, 1280, true}, {11, 720, 1280, true}, {6, 1280, 720, true}, {6, 480, 854, true}} {
		o, err := xiaoxiaoVideoObservation(d, contract, upstreammedia.VideoStatus{TaskID: d.TaskID, Status: "completed", DurationSeconds: c.seconds, Width: c.width, Height: c.height})
		if (err == nil) != c.valid {
			t.Fatalf("geometry/duration %+v: %v", c, err)
		}
		if c.valid && c.seconds > 0 {
			amount, ok := xiaoxiaoProvisionalCost(d, pricing.Rule{Unit: pricing.Second, PerSecond: "0.165"}, o, models.PriceSource{})
			expected, _ := pricing.Calculate(pricing.Rule{Unit: pricing.Second, PerSecond: "0.165"}, pricing.Usage{Seconds: c.seconds})
			if !ok || amount.String() != expected.String() || o.Usage != (pricing.Usage{Seconds: c.seconds}) {
				t.Fatalf("wrong actual-duration provisional estimate: %+v %v", o, amount)
			}
		}
		if c.seconds == 0 && !o.UsageUnavailable {
			t.Fatal("missing duration must defer to the actual statement")
		}
	}
}

func TestVideoResultResolutionUsesProviderEvidence(t *testing.T) {
	for _, tc := range []struct {
		video upstreammedia.VideoStatus
		want  string
	}{
		{upstreammedia.VideoStatus{Resolution: "1080P", Width: 1280, Height: 720}, "1080p"},
		{upstreammedia.VideoStatus{Width: 720, Height: 1280}, "720p"},
		{upstreammedia.VideoStatus{Resolution: "unknown"}, ""},
	} {
		if got := videoResultResolution(tc.video); got != tc.want {
			t.Errorf("resolution %+v: got %q, want %q", tc.video, got, tc.want)
		}
	}
}

func TestXiaoxiaoBoundVideoDiagnosticRecoveryKeepsExactTask(t *testing.T) {
	var paths []string
	client, err := xiaoxiao.NewClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
		return xiaoxiaoProbeTransport(func(req *http.Request) (*http.Response, error) {
			paths = append(paths, req.Method+" "+req.URL.Path)
			body := `{"id":"original-task","status":"failed"}`
			if req.Method == http.MethodPost {
				var fields map[string]json.RawMessage
				if json.NewDecoder(req.Body).Decode(&fields) != nil || !rawStringIn(fields["model"], "Gemini Omni 1.2 Flash") ||
					!rawStringIn(fields["resolution"], "1080p") || string(fields["seconds"]) != "11" || fields["aspect_ratio"] != nil {
					t.Fatalf("unexpected upstream payload: %v", fields)
				}
				body = `{"id":"original-task","status":"queued"}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Exits: map[string]UpstreamClients{models.XiaoxiaoCatalogScope: {Media: client}}}
	form := configuredProbePreset("video_generation")
	form.Inputs, form.Rules = nil, nil
	form.Parameters = []modeltemplate.Field{{Name: "prompt", Type: "text", Label: "提示词"}, {Name: "duration_seconds", Type: "integer", Label: "时长"}, {Name: "resolution", Type: "enum", Label: "分辨率", Options: []string{"1080p"}}}
	tmpl := configuredProbeTemplate("mdl-operator-alias", form)
	target := dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Model: "Gemini Omni 1.2 Flash", Catalog: omniVideoCatalog()}
	if _, err := s.planDraftProbe(t.Context(), tmpl, form.ID, target, ConfiguredProbeInput{Parameters: rawMediaObject(t, `{"prompt":"fixture","duration_seconds":12,"resolution":"1080p"}`)}); !errors.Is(err, modeltemplate.ErrInvalid) || len(paths) != 0 {
		t.Fatalf("unsupported bound combination passed planning: %v", err)
	}
	plan, err := s.planDraftProbe(t.Context(), tmpl, form.ID, target, ConfiguredProbeInput{Parameters: rawMediaObject(t, `{"prompt":"fixture","duration_seconds":11,"resolution":"1080p"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var last OperatorProbeUpdate
	s.runOperatorProbeWithObservation(t.Context(), plan, time.Second, time.Second, time.Second, time.Millisecond, func(u OperatorProbeUpdate) { last = u })
	if obs := plan.Observation(); obs == nil || obs.XiaoxiaoVideo == nil || obs.RequestedVideoSeconds != 11 || obs.RequestedVideoResolution != "1080p" || last.Stage != "failed" {
		t.Fatalf("bad bound diagnostic journal: %+v %s", obs, last.Stage)
	}
	s.ResumeOperatorProbe(t.Context(), *plan.Observation(), OperatorProbeUpdate{UpstreamTaskID: "original-task"}, func(u OperatorProbeUpdate) { last = u })
	if !slices.Equal(paths, []string{"POST /v1/videos", "GET /v1/videos/original-task", "GET /v1/videos/original-task"}) || last.Stage != "failed" || last.BillingStatus != "unavailable" {
		t.Fatalf("diagnostic replayed or lost original task: %v %+v", paths, last)
	}
}
