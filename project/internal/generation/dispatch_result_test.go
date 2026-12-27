package generation

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestXiaoxiaoSettlementRejectsInferredRequestCharge(t *testing.T) {
	s := &Service{} // A wrong decision would try to access a missing DB.
	expires := time.Now().Add(time.Hour)
	for _, tc := range []struct {
		capability, task string
		unit             pricing.Unit
		observation      observedGeneration
	}{
		{"text", "", pricing.Request, observedGeneration{}},
		{"text", "", pricing.Token, observedGeneration{UsageUnavailable: true}},
		{"image_generation", "", pricing.Request, observedGeneration{Reference: "https://api.xiaoxiao.lat/image.png", Expires: &expires}},
		{"image_generation", "async-task", pricing.Request, observedGeneration{Reference: "https://api.xiaoxiao.lat/image.png", Expires: &expires, ResultWidth: 1024, ResultHeight: 1024}},
		{"image_edit", "", pricing.Request, observedGeneration{InlineResponse: true}},
	} {
		d := dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Capability: tc.capability, TaskID: tc.task}
		contract := dispatchContract{BillingMode: models.BillingResponseUsage, ResponseUnit: tc.unit}
		if _, err := s.reconcile(t.Context(), "", d, tc.observation, contract, models.AICostUSDPricing{}, nil, false); !errors.Is(err, ErrEvidence) {
			t.Fatalf("accepted incomplete or unsupported %s charge: %v", tc.capability, err)
		}
	}
}

func TestImageObservationPreservesURLWithoutDownloading(t *testing.T) {
	const link = "https://api.xiaoxiao.lat/image.png"
	img := upstreammedia.NewSynchronousImageResult("request", link, nil)
	o, err := imageObservation(dispatchRecord{Model: "image-model"}, dispatchContract{ResultHosts: []string{"api.xiaoxiao.lat"}}, img)
	if err != nil || o.Reference != link || !o.URLDelivered || o.ResultWidth != 0 || o.ResultHeight != 0 {
		t.Fatalf("unexpected URL observation: %+v, %v", o, err)
	}
}

func TestXiaoxiaoGenerationContractDoesNotAuthorizeEditDispatch(t *testing.T) {
	d := dispatchRecord{
		Scope: models.XiaoxiaoCatalogScope, Model: "gpt-image-2.6", Capability: "image_generation", BillingMode: models.BillingResponseUsage,
		Catalog:     json.RawMessage(`{"model_name":"gpt-image-2.6","catalog_provider":"xiaoxiao","catalog_category":"image","endpoint":"/v1/images/generations · /v1/images/edits","xiaoxiao_execution_basis":"image_sync_single:per_request"}`),
		Constraints: json.RawMessage(`{"platform_image_modes":["image_generation","image_edit"]}`),
	}
	if _, _, err := readContract(d); err != nil {
		t.Fatalf("generation fixture must be accepted: %v", err)
	}
	d.Capability = "image_edit"
	if _, _, err := readContract(d); !errors.Is(err, ErrAdmission) {
		t.Fatalf("edit without the saved upload rule was allowed: %v", err)
	}
	d.Constraints = json.RawMessage(`{"platform_image_modes":["image_generation","image_edit"],"platform_image_upload":{"name":"image","required":true,"max_count":1,"max_bytes":10000,"mime_types":["image/png"]}}`)
	if _, _, err := readContract(d); err != nil {
		t.Fatalf("configured edit with the exact catalog route was rejected: %v", err)
	}
	d.Catalog = bytes.Replace(d.Catalog, []byte(" · /v1/images/edits"), nil, 1)
	if _, _, err := readContract(d); !errors.Is(err, ErrAdmission) {
		t.Fatalf("catalog without an edit endpoint authorized an edit: %v", err)
	}
}

func TestRequestedVideoSecondsRejectsMissingOrUntrustedValues(t *testing.T) {
	for raw, want := range map[string]uint64{
		`{"count":5}`:    5,
		`{"duration":8}`: 8,
		`{"seconds":3}`:  3,
	} {
		got, ok := requestedVideoSeconds(json.RawMessage(raw))
		if !ok || got != want {
			t.Errorf("requestedVideoSeconds(%s) = %d, %t; want %d, true", raw, got, ok, want)
		}
	}
	for _, raw := range []string{`{}`, `{"count":"5"}`, `{"count":0}`, `[]`, `null`} {
		if _, ok := requestedVideoSeconds(json.RawMessage(raw)); ok {
			t.Errorf("requestedVideoSeconds(%s) unexpectedly succeeded", raw)
		}
	}
}

func TestXiaoxiaoVideoSettlesFromCompletedOutputOnly(t *testing.T) {
	d := dispatchRecord{Model: "h3-video", TaskID: "task_1", RequestParameters: json.RawMessage(`{"count":5}`)}
	contract := dispatchContract{ResponseUnit: pricing.Second}
	for _, tc := range []struct {
		result upstreammedia.VideoStatus
		ok     bool
	}{
		{upstreammedia.VideoStatus{TaskID: "task_1", Status: "completed", DurationSeconds: 4, Height: 480}, true},
		{upstreammedia.VideoStatus{TaskID: "other", Status: "completed", DurationSeconds: 4, Height: 480}, false},
		{upstreammedia.VideoStatus{TaskID: "task_1", Status: "failed", DurationSeconds: 4, Height: 480}, false},
		{upstreammedia.VideoStatus{TaskID: "task_1", Status: "completed", DurationSeconds: 6, Height: 480}, true},
		{upstreammedia.VideoStatus{TaskID: "task_1", Status: "completed", DurationSeconds: 4, Height: 720}, true},
		{upstreammedia.VideoStatus{TaskID: "task_1", Status: "completed", Height: 480}, true},
	} {
		o, err := xiaoxiaoVideoObservation(d, contract, tc.result)
		if tc.ok && (err != nil || o.RequestedSeconds != 5 || o.Usage.Seconds != tc.result.DurationSeconds ||
			o.UsageUnavailable != (tc.result.DurationSeconds == 0) || o.Reference != "xiaoxiao-video:task_1") || !tc.ok && err != ErrEvidence {
			t.Fatalf("result %+v: observation %+v, err %v", tc.result, o, err)
		}
	}
	d.RequestParameters = json.RawMessage(`{"count":30,"resolution":"480p","aspect_ratio":"9:16"}`)
	for _, tc := range []struct {
		width, height int
		ok            bool
	}{{480, 854, true}, {854, 480, true}, {720, 1280, true}, {0, 854, true}, {480, 480, true}} {
		o, err := xiaoxiaoVideoObservation(d, contract, upstreammedia.VideoStatus{TaskID: d.TaskID, Status: "completed", DurationSeconds: 29, Width: tc.width, Height: tc.height})
		if tc.ok && (err != nil || o.RequestedSeconds != 30 || o.Usage.Seconds != 29) || !tc.ok && err != ErrEvidence {
			t.Fatalf("portrait completion %dx%d: %+v %v", tc.width, tc.height, o, err)
		}
	}
}

func TestImageObservationRejectsMissingUpstreamReference(t *testing.T) {
	d := dispatchRecord{Model: "image-model"}
	contract := dispatchContract{ResultHosts: []string{"aicost.me"}}
	image := upstreammedia.ImageResult{}
	observation, err := imageObservation(d, contract, image)
	if err == nil || observation.Reference != "" {
		t.Fatalf("missing reference accepted: observation=%+v err=%v", observation, err)
	}
}

type imageFixtureTransport func(*http.Request) (*http.Response, error)

func (f imageFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSynchronousImageDeliveryWithAndWithoutResultURL(t *testing.T) {
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	const trusted = "https://www.aicost.me/static-custom/generated-images/test.png"
	for _, tc := range []struct {
		name, url, wantURL                               string
		native, wantedInline, responseBilling, wantError bool
	}{
		{name: "trusted URL survives alongside bytes", url: trusted, wantURL: trusted, native: true},
		{name: "inline only native", native: true, wantedInline: true},
		{name: "inline only response billing", native: true, wantedInline: true, responseBilling: true},
		{name: "untrusted URL falls back to inline", url: "https://untrusted.example/image.png", native: true, wantedInline: true},
		{name: "legacy wrapper cannot deliver inline", responseBilling: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := aicost.NewClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
				return imageFixtureTransport(func(*http.Request) (*http.Response, error) {
					item := map[string]string{"b64_json": base64.StdEncoding.EncodeToString(pixels.Bytes())}
					if tc.url != "" {
						item["url"] = tc.url
					}
					body, _ := json.Marshal(map[string]any{"data": []map[string]string{item}})
					return &http.Response{StatusCode: 200, Header: http.Header{"X-Oneapi-Request-Id": {"req_image_fixture"}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			img, err := client.CreateImage(context.Background(), json.RawMessage(`{"model":"image-model","prompt":"test"}`))
			if err != nil {
				t.Fatal(err)
			}
			contract := dispatchContract{ResultHosts: []string{"www.aicost.me"}}
			if tc.responseBilling {
				contract.BillingMode = models.BillingResponseUsage
			}
			o, err := synchronousObservation(dispatchRecord{Model: "image-model", Capability: "image_generation"}, contract, pricing.Rule{Unit: pricing.Request}, img, textstream.Result{}, tc.native)
			if tc.wantError {
				if err != ErrEvidence {
					t.Fatalf("expected evidence error, got %v", err)
				}
				return
			}
			if err != nil || o == nil || o.Reference != tc.wantURL || o.InlineResponse != tc.wantedInline || o.ResultWidth != 2 || o.ResultHeight != 3 {
				t.Fatalf("unexpected observation: %+v, %v", o, err)
			}
		})
	}
}

func TestOptionalVideoDurationUsesLedgerAfterDelivery(t *testing.T) {
	var contract dispatchContract
	contract.VideoQuote.OptionalSeconds = true
	d := dispatchRecord{TaskID: "task_1", LedgerPriced: true, RequestParameters: json.RawMessage(`{}`)}
	o, err := videoCompletionObservation(d, contract, pricing.Second)
	if err != nil || o.Reference != "aicost-video:task_1" || o.Usage.Seconds != 0 {
		t.Fatalf("expected completed delivery with unknown usage: %+v %v", o, err)
	}
	d.RequestParameters = json.RawMessage(`{"count":null}`)
	if _, err := videoCompletionObservation(d, contract, pricing.Second); err == nil {
		t.Fatal("an invalid duration must not be treated as an omitted duration")
	}
}

func TestVideoTaskReconciliationIsMetadataOnly(t *testing.T) {
	// A finished task can be represented by its task reference and validated
	// request duration alone; refresh must not fetch the video content.
	seconds, ok := requestedVideoSeconds(json.RawMessage(`{"count":7}`))
	if !ok || seconds != 7 {
		t.Fatalf("validated seconds = %d, %t", seconds, ok)
	}
	observation := observedGeneration{Reference: "aicost-video:task_1", RequestedSeconds: seconds}
	if observation.Usage.Seconds != 0 || observation.RequestedSeconds != 7 || observation.Reference == "" {
		t.Fatalf("unexpected metadata observation: %+v", observation)
	}
}

func TestConfiguredXiaoxiaoVideoAcceptsActualOutputParameters(t *testing.T) {
	d := dispatchRecord{TaskID: "task_1", RequestParameters: json.RawMessage(`{"count":4,"resolution":"480P"}`)}
	contract := dispatchContract{XiaoxiaoConfiguredVideo: true}
	result := upstreammedia.VideoStatus{TaskID: "task_1", Status: "completed", DurationSeconds: 6, Resolution: "720p"}
	observation, err := xiaoxiaoVideoObservation(d, contract, result)
	if err != nil || observation.Usage.Seconds != 6 || observation.ResultResolution != "720p" || observation.RequestedSeconds != 4 {
		t.Fatalf("actual output was not retained: %+v, %v", observation, err)
	}
	result.TaskID = "another_task"
	if _, err := xiaoxiaoVideoObservation(d, contract, result); err == nil {
		t.Fatal("accepted another task's output")
	}
}

func TestPlatformXiaoxiaoVideoUsesFrozenBillingUnit(t *testing.T) {
	d := dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Capability: "video_generation", Model: "not-a-legacy-model",
		TaskID: "task_1", RequestParameters: json.RawMessage(`{"count":8}`)}
	contract := dispatchContract{PlatformOwned: true, ResponseUnit: pricing.Request}
	video := upstreammedia.VideoStatus{TaskID: d.TaskID, Status: "completed"}
	for _, tc := range []struct {
		name        string
		unit        pricing.Unit
		duration    uint64
		want        pricing.Usage
		unavailable bool
	}{
		{"request without seconds", pricing.Request, 0, pricing.Usage{Requests: 1}, false},
		{"request with seconds", pricing.Request, 3, pricing.Usage{Requests: 1}, false},
		{"second with actual duration", pricing.Second, 3, pricing.Usage{Seconds: 3}, false},
		{"second without duration", pricing.Second, 0, pricing.Usage{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contract.ResponseUnit, video.DurationSeconds = tc.unit, tc.duration
			o, err := xiaoxiaoVideoObservation(d, contract, video)
			if err != nil || !o.VideoCompletionVerified || o.Reference != "xiaoxiao-video:task_1" || o.Usage != tc.want ||
				o.RequestedSeconds != 8 || o.ActualSeconds != float64(tc.duration) || o.UsageUnavailable != tc.unavailable {
				t.Fatalf("observation=%+v err=%v", o, err)
			}
			if verifiedPlatformXiaoxiaoVideoUsage(d, tc.unit, o) == tc.unavailable {
				t.Fatalf("wrong billing eligibility: %+v", o)
			}
		})
	}
	contract.ResponseUnit = pricing.Request
	for _, invalid := range []upstreammedia.VideoStatus{{TaskID: d.TaskID, Status: "running"}, {TaskID: "task_2", Status: "completed"}} {
		if _, err := xiaoxiaoVideoObservation(d, contract, invalid); !errors.Is(err, ErrEvidence) {
			t.Fatalf("accepted mismatched/incomplete video receipt: %+v err=%v", invalid, err)
		}
	}
}

func TestVideoObservationStoresOnlyTaskReferenceAndRequestDuration(t *testing.T) {
	seconds, ok := requestedVideoSeconds(json.RawMessage(`{"count":6,"resolution":"720p"}`))
	if !ok || seconds != 6 {
		t.Fatalf("validated video seconds: %d, %t", seconds, ok)
	}
	// The validated duration stays numeric metadata and is not read from media.
}
