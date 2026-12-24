package generation

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"testing"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/jackc/pgx/v5"
)

func probeTestConfig(spec models.ValidationContract, upstream operatorProbeClients) operatorProbeConfig {
	config := operatorProbeConfig{target: dispatchRecord{Model: "mock-upstream"}, validation: spec, clients: upstream}
	config.contract.VideoReferenceImage = spec.VideoReferenceImage
	config.contract.Billing.QuotaPerUSD = 500000
	return config
}

func TestCatalogImageProbePlansBeforePublication(t *testing.T) {
	const id = "gpt-image-2"
	const spec = `{"model_name":"gpt-image-2","model_type":"image","supported_endpoint_types":["image-edit","image-generation"]}`
	tx := &validationTx{storeTx: &storeTx{t: t}}
	s := &Service{DB: validationDB{tx}, Media: &aicost.Client{}, CredentialScope: PrimaryCredentialScope}
	reset := func() {
		tx.rolledBack = false
		tx.storeTx = catalogProbeTestTx(t, spec, pgx.ErrNoRows)
	}
	reset()
	modes, err := s.OperatorProbeModes(t.Context(), id)
	if err != nil || !reflect.DeepEqual(modes, []string{ProbeTextToImage, ProbeImageToImage}) || !tx.rolledBack || len(tx.steps) != 0 {
		t.Fatalf("catalog test options=%v, err=%v, rolled back=%v", modes, err, tx.rolledBack)
	}
	reset()
	plan, err := s.PlanOperatorProbe(t.Context(), id, ProbeImageToImage)
	if err != nil || !plan.ReferenceImage || plan.Mode != ProbeImageToImage || plan.prepared.target.Model != id || !tx.rolledBack {
		t.Fatalf("image-edit plan: %+v %v", plan, err)
	}
	reset()
	if _, err := s.PlanOperatorProbe(t.Context(), id, ProbeImageToVideo); !errors.Is(err, ErrOperatorProbeMode) {
		t.Fatalf("wrong capability accepted: %v", err)
	}
}

func catalogProbeTestTx(t *testing.T, spec string, unavailable error) *storeTx {
	return &storeTx{t: t, steps: []storeStep{
		rowStep("SELECT clock_timestamp()", time.Now()),
		rowStep("offering_id_for_legacy_model_key", testOffering),
		rowStep("public.schema_migrations", true),
		{sql: "status='published' FOR SHARE", row: storeRow{err: unavailable}},
		rowStep("FROM latest, jsonb_array_elements", json.RawMessage(spec)),
	}}
}

func TestOperatorProbePlansFixedPayloads(t *testing.T) {
	s := &Service{}
	for _, tc := range []struct {
		capability, mode, wantMode string
		videoRef, wantReference    bool
	}{
		{capability: "text", wantMode: ProbeText},
		{capability: "image_generation", wantMode: ProbeTextToImage},
		{capability: "image_edit", wantMode: ProbeImageToImage, wantReference: true},
		{capability: "video_generation", wantMode: ProbeTextToVideo},
		{capability: "video_generation", mode: ProbeTextToVideo, wantMode: ProbeTextToVideo, videoRef: true},
		{capability: "video_generation", mode: ProbeImageToVideo, wantMode: ProbeImageToVideo, videoRef: true, wantReference: true},
	} {
		t.Run(tc.capability+"/"+tc.mode, func(t *testing.T) {
			spec := models.ValidationContract{Capability: tc.capability, VideoReferenceImage: tc.videoRef, MaxOutputTokens: 17}
			if tc.capability == "video_generation" {
				spec.Parameters = map[string]pricing.ParameterSpec{"count": {Minimum: 3, Maximum: 10}}
			}
			plan, err := newOperatorProbePlan(s, probeTestConfig(spec, operatorProbeClients{}), tc.mode)
			if err != nil || plan.Mode != tc.wantMode || plan.ReferenceImage != tc.wantReference || plan.Prompt == "" {
				t.Fatalf("mode/fixture selection mismatch: %+v, %v", plan, err)
			}
			p := plan.prepared
			if string(p.body["model"]) != `"mock-upstream"` {
				t.Fatal("required server-side model missing")
			}
			if tc.wantReference && (!bytes.Equal(p.reference, validationReference) || p.extension != "png") {
				t.Fatal("reference does not match fixed PNG fixture")
			}
			if tc.wantMode == ProbeImageToVideo {
				var uri string
				if json.Unmarshal(p.body["image"], &uri) != nil || uri != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(validationReference) {
					t.Fatal("video fixture must use a PNG data URI")
				}
			} else if p.body["image"] != nil {
				t.Fatal("unexpected image data in JSON payload")
			}
			if tc.capability == "video_generation" && (string(p.body["duration"]) != "5" || p.body["count"] != nil) {
				t.Fatal("operator video probe should use the common 5-second test duration")
			}
			if tc.wantMode == ProbeText && (string(p.body["max_tokens"]) != "17" || string(p.body["stream_options"]) != `{"include_usage":true}`) {
				t.Fatal("fixed stream should retain reviewed token bound and request usage")
			}
		})
	}
	spec := models.ValidationContract{Capability: "video_generation"}
	if _, err := newOperatorProbePlan(s, probeTestConfig(spec, operatorProbeClients{}), ProbeImageToVideo); !errors.Is(err, ErrOperatorProbeMode) {
		t.Fatalf("fabricated image-to-video support: %v", err)
	}
}

func testLedger() aicosttest.UsageSummary {
	return aicosttest.UsageSummary{LogCount: 2, QuotaPerUSD: big.NewInt(500000),
		ConsumeUSD: big.NewRat(1, 100), RefundUSD: big.NewRat(2, 1000), USD: big.NewRat(8, 1000)}
}

func TestOperatorProbeTextStreamsAndDoesNotReplay(t *testing.T) {
	s := &Service{}
	posts, reads := 0, 0
	upstream := operatorProbeClients{
		stream: func(_ context.Context, body []byte, emit func([]byte) error) (textstream.Result, error) {
			posts++
			if !bytes.Contains(body, []byte(`"max_tokens":32`)) {
				t.Fatal("text token limit missing")
			}
			for _, frame := range []string{
				":comment\n\n", "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"not rendered\",\"content\":\"Blue\"}}]}\r\n\r\n",
				"data: {\"choices\":[\n" + "data: {\"index\":0,\"delta\":{\"content\":\" square.\"}}]}\n\n", "data: [DONE]\n\n",
			} {
				if err := emit([]byte(frame)); err != nil {
					t.Fatal(err)
				}
			}
			return textstream.Result{Complete: true, RequestID: "mock-request"}, nil
		},
		ledger: func(_ context.Context, id, model string) (aicosttest.UsageSummary, error) {
			reads++
			if id != "mock-request" || model != "mock-upstream" || posts != 1 {
				t.Fatal("ledger lookup was not tied to this dispatch")
			}
			if reads == 1 {
				return aicosttest.UsageSummary{}, aicosttest.ErrUnreconciled
			}
			return testLedger(), nil
		},
	}
	plan, err := newOperatorProbePlan(s, probeTestConfig(models.ValidationContract{Capability: "text", MaxOutputTokens: 1024}, upstream), "")
	if err != nil {
		t.Fatal(err)
	}
	var updates []OperatorProbeUpdate
	report := func(u OperatorProbeUpdate) { updates = append(updates, u) }
	s.runOperatorProbe(context.Background(), plan, time.Second, time.Second, time.Millisecond, report)
	s.runOperatorProbe(context.Background(), plan, time.Second, time.Second, time.Millisecond, report)
	if posts != 1 || reads != 2 || len(updates) != 5 {
		t.Fatalf("unexpected dispatch/read count: %d POST, %d reads, %d updates", posts, reads, len(updates))
	}
	last := updates[4]
	if updates[1].Text != "Blue" || updates[2].Text != "Blue square." || updates[3].Stage != "reconciling" || updates[3].UpstreamRequestID != "mock-request" ||
		last.Stage != "succeeded" || last.Text != "Blue square." || last.BillingStatus != "matched" || last.ConsumeUSD != "0.01" || last.RefundUSD != "0.002" || last.NetUSD != "0.008" {
		t.Fatalf("bad streamed or billed result: %+v", updates)
	}
}

func TestOperatorProbeProtocolConversionFailureIsActionable(t *testing.T) {
	s := &Service{}
	posts, reads := 0, 0
	clients := operatorProbeClients{
		stream: func(context.Context, []byte, func([]byte) error) (textstream.Result, error) {
			posts++
			return textstream.Result{RequestID: "original-id"}, textstream.ErrProtocolConversion
		},
		ledger: func(_ context.Context, id, _ string) (aicosttest.UsageSummary, error) {
			reads++
			if id != "original-id" {
				t.Fatal(id)
			}
			return testLedger(), nil
		},
	}
	plan, err := newOperatorProbePlan(s, probeTestConfig(models.ValidationContract{Capability: "text", MaxOutputTokens: 1024}, clients), "")
	if err != nil {
		t.Fatal(err)
	}
	var last OperatorProbeUpdate
	s.runOperatorProbe(t.Context(), plan, time.Second, time.Second, time.Millisecond, func(u OperatorProbeUpdate) { last = u })
	if posts != 1 || reads != 1 || last.Stage != "failed" || last.UpstreamStatus != "protocol_conversion_not_implemented" ||
		last.BillingStatus != "matched" || last.UpstreamRequestID != "original-id" || last.Message == "" {
		t.Fatalf("unexpected receipt: %+v (%d posts / %d ledger reads)", last, posts, reads)
	}
}

func TestOperatorProbePartialTextFailsButReconcilesOriginalRequest(t *testing.T) {
	s := &Service{}
	posts, bills := 0, 0
	clients := operatorProbeClients{
		stream: func(_ context.Context, _ []byte, emit func([]byte) error) (textstream.Result, error) {
			posts++
			if err := emit([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")); err != nil {
				t.Fatal(err)
			}
			return textstream.Result{RequestID: "mock-request"}, textstream.ErrResponse
		},
		ledger: func(_ context.Context, id, _ string) (aicosttest.UsageSummary, error) {
			bills++
			if id != "mock-request" {
				t.Fatal(id)
			}
			return testLedger(), nil
		},
	}
	plan, err := newOperatorProbePlan(s, probeTestConfig(models.ValidationContract{Capability: "text", MaxOutputTokens: 1024}, clients), "")
	if err != nil {
		t.Fatal(err)
	}
	var last OperatorProbeUpdate
	s.runOperatorProbe(t.Context(), plan, time.Second, time.Second, time.Millisecond, func(u OperatorProbeUpdate) { last = u })
	if posts != 1 || bills != 1 || last.Stage != "failed" || last.UpstreamStatus != "response_incomplete" || last.Text != "partial" || last.BillingStatus != "matched" {
		t.Fatalf("partial receipt misclassified or replayed: %+v (%d posts / %d bills)", last, posts, bills)
	}
}

type mockProbeMedia struct {
	operatorProbeMedia
	imageCreate func(context.Context, json.RawMessage) (upstreammedia.ImageResult, error)
	imageEdit   func(context.Context, map[string]json.RawMessage, []byte, string) (upstreammedia.ImageResult, error)
	imageGet    func(context.Context, string) (upstreammedia.ImageResult, error)
	videoCreate func(context.Context, json.RawMessage) (upstreammedia.VideoResult, error)
	videoGet    func(context.Context, string) (upstreammedia.VideoStatus, error)
	videoBytes  func(context.Context, string) ([]byte, error)
}

func (m mockProbeMedia) CreateImage(ctx context.Context, raw json.RawMessage) (upstreammedia.ImageResult, error) {
	return m.imageCreate(ctx, raw)
}
func (m mockProbeMedia) EditImage(ctx context.Context, raw map[string]json.RawMessage, data []byte, extension string) (upstreammedia.ImageResult, error) {
	return m.imageEdit(ctx, raw, data, extension)
}
func (m mockProbeMedia) GetImageResult(ctx context.Context, id string) (upstreammedia.ImageResult, error) {
	return m.imageGet(ctx, id)
}
func (m mockProbeMedia) CreateVideoTracked(ctx context.Context, raw json.RawMessage) (upstreammedia.VideoResult, error) {
	return m.videoCreate(ctx, raw)
}
func (m mockProbeMedia) GetVideoStatus(ctx context.Context, id string) (upstreammedia.VideoStatus, error) {
	return m.videoGet(ctx, id)
}
func (m mockProbeMedia) GetVideoContent(ctx context.Context, id string) ([]byte, error) {
	return m.videoBytes(ctx, id)
}

func testProbeMP4() []byte {
	box := func(typ string, data []byte) []byte {
		b := make([]byte, 8+len(data))
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:], typ)
		copy(b[8:], data)
		return b
	}
	return bytes.Join([][]byte{box("ftyp", []byte("isom\x00\x00\x00\x00isom")),
		box("moov", box("mvhd", []byte{0, 0, 0, 0})), box("mdat", []byte{1, 2, 3, 4})}, nil)
}

func (s *Service) runOperatorProbe(ctx context.Context, plan OperatorProbePlan, generateFor, reconcileFor, interval time.Duration, report func(OperatorProbeUpdate)) {
	s.runOperatorProbeWithObservation(ctx, plan, generateFor, generateFor, reconcileFor, interval, report)
}

func TestOperatorProbeVideoAfterUncertainSubmission(t *testing.T) {
	for _, tc := range []struct {
		name, stage, billing string
		media                []byte
		wantLedger           bool
	}{
		{name: "verified", stage: "succeeded", billing: "matched", media: testProbeMP4(), wantLedger: true},
		{name: "malformed_media_still_checks_cost", stage: "failed", billing: "matched", media: []byte("not a video"), wantLedger: true},
		{name: "verified_without_ledger", stage: "succeeded", billing: "unavailable", media: testProbeMP4()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Service{}
			var calls []string
			var checkpoint bool
			upstream := operatorProbeClients{
				media: mockProbeMedia{
					videoCreate: func(_ context.Context, _ json.RawMessage) (upstreammedia.VideoResult, error) {
						calls = append(calls, "POST")
						return upstreammedia.VideoResult{RequestID: "mock-request", TaskID: "mock-task", Status: "queued"}, upstreammedia.ErrResponse
					},
					videoGet: func(_ context.Context, id string) (upstreammedia.VideoStatus, error) {
						if id != "mock-task" || !checkpoint {
							t.Fatal("task ID should be checkpointed before querying it")
						}
						calls = append(calls, "GET status")
						return upstreammedia.VideoStatus{TaskID: id, Status: "succeeded"}, nil
					},
					videoBytes: func(_ context.Context, id string) ([]byte, error) {
						if id != "mock-task" {
							t.Fatal("wrong task ID")
						}
						calls = append(calls, "GET content")
						return tc.media, nil
					},
				},
				ledger: func(_ context.Context, id, model string) (aicosttest.UsageSummary, error) {
					if id != "mock-request" || model != "mock-upstream" {
						t.Fatal("wrong ledger correlation")
					}
					calls = append(calls, "GET ledger")
					usage := testLedger()
					if !tc.wantLedger {
						usage.QuotaPerUSD.SetUint64(1000)
					}
					return usage, nil
				},
			}
			plan, err := newOperatorProbePlan(s, probeTestConfig(models.ValidationContract{Capability: "video_generation"}, upstream), "")
			if err != nil {
				t.Fatal(err)
			}
			var last OperatorProbeUpdate
			s.runOperatorProbe(context.Background(), plan, time.Second, 15*time.Millisecond, time.Millisecond, func(update OperatorProbeUpdate) {
				checkpoint = checkpoint || update.Stage == "running" && update.UpstreamRequestID == "mock-request" && update.UpstreamTaskID == "mock-task"
				last = update
			})
			if len(calls) < 4 || !reflect.DeepEqual(calls[:4], []string{"POST", "GET status", "GET content", "GET ledger"}) {
				t.Fatalf("expected single dispatch followed by reads: %v", calls)
			}
			for _, call := range calls[4:] {
				if call != "GET ledger" {
					t.Fatalf("unexpected call after validated result: %v", calls)
				}
			}
			if last.Stage != tc.stage || last.BillingStatus != tc.billing || (!tc.wantLedger && last.NetUSD != "") ||
				(tc.stage == "succeeded" && (last.MIME != "video/mp4" || !bytes.Equal(last.Media, tc.media))) || (tc.stage == "failed" && len(last.Media) != 0) {
				t.Fatalf("incorrect terminal stage or evidence: %+v", last)
			}
		})
	}
}

func TestOperatorProbeContinuesKnownMediaAfterSubmissionDeadline(t *testing.T) {
	for _, tc := range []struct{ capability, status, want string }{
		{"video_generation", "succeeded", "succeeded"},
		{"video_generation", "processing", ProbeObservationPending},
		{"video_generation", "failed", "failed"},
		{"image_generation", "processing", ProbeObservationPending},
	} {
		t.Run(tc.capability+"/"+tc.status, func(t *testing.T) {
			const task = "original-task"
			var posted, polled int
			var checkpoint bool
			checkPoll := func(ctx context.Context, id string) {
				if id != task || !checkpoint || ctx.Err() != nil {
					t.Fatalf("expected live observation of persisted task; id=%s checkpoint=%t err=%v", id, checkpoint, ctx.Err())
				}
				polled++
			}
			upstream := operatorProbeClients{media: mockProbeMedia{
				videoCreate: func(ctx context.Context, _ json.RawMessage) (upstreammedia.VideoResult, error) {
					posted++
					<-ctx.Done() // The submit window is exhausted when the adapter returns the task ID.
					return upstreammedia.VideoResult{TaskID: task, Status: "failed"}, upstreammedia.ErrResponse
				},
				videoGet: func(ctx context.Context, id string) (upstreammedia.VideoStatus, error) {
					checkPoll(ctx, id)
					return upstreammedia.VideoStatus{TaskID: id, Status: tc.status}, nil
				},
				videoBytes: func(_ context.Context, id string) ([]byte, error) {
					if id != task {
						t.Fatal("wrong task ID")
					}
					return testProbeMP4(), nil
				},
				imageCreate: func(ctx context.Context, _ json.RawMessage) (upstreammedia.ImageResult, error) {
					posted++
					<-ctx.Done()
					return upstreammedia.ImageResult{TaskID: task}, ctx.Err()
				},
				imageGet: func(ctx context.Context, id string) (upstreammedia.ImageResult, error) {
					checkPoll(ctx, id)
					return upstreammedia.ImageResult{TaskID: id, Status: tc.status}, nil
				},
			}}
			s := &Service{}
			plan, err := newOperatorProbePlan(s, probeTestConfig(models.ValidationContract{Capability: tc.capability}, upstream), "")
			if err != nil {
				t.Fatal(err)
			}
			var last OperatorProbeUpdate
			report := func(u OperatorProbeUpdate) {
				checkpoint = checkpoint || u.Stage == "running" && u.UpstreamTaskID == task && u.UpstreamStatus == ""
				last = u
			}
			for range 2 {
				s.runOperatorProbeWithObservation(t.Context(), plan, time.Millisecond, 60*time.Millisecond, 0, time.Millisecond, report)
			}
			if posted != 1 || polled == 0 || last.Stage != tc.want || last.UpstreamStatus != tc.status || last.UpstreamTaskID != task {
				t.Fatalf("posts=%d polls=%d last=%+v", posted, polled, last)
			}
			if (tc.want == "succeeded") != plan.prepared.verified.Load() {
				t.Fatal("only validated completion can provide connectivity evidence")
			}
		})
	}
}

func TestOperatorProbeReportsMediaProgressWithoutAStateChange(t *testing.T) {
	for _, capability := range []string{"image_generation", "video_generation"} {
		t.Run(capability, func(t *testing.T) {
			const task = "original-task"
			zero, partial := 0.0, 29.5
			polls, posts := 0, 0
			next := func(id string) (string, *float64, string) {
				if id != task {
					t.Fatalf("unexpected task %q", id)
				}
				polls++
				if polls == 1 {
					return "processing", &partial, ""
				}
				return "failed", nil, "insufficient_quota"
			}
			upstream := operatorProbeClients{media: mockProbeMedia{
				imageCreate: func(context.Context, json.RawMessage) (upstreammedia.ImageResult, error) {
					posts++
					return upstreammedia.ImageResult{TaskID: task, Status: "processing", Progress: &zero}, nil
				},
				imageGet: func(_ context.Context, id string) (upstreammedia.ImageResult, error) {
					state, percent, code := next(id)
					return upstreammedia.ImageResult{TaskID: id, Status: state, Progress: percent, FailureCode: code}, nil
				},
				videoCreate: func(context.Context, json.RawMessage) (upstreammedia.VideoResult, error) {
					posts++
					return upstreammedia.VideoResult{TaskID: task, Status: "processing", Progress: &zero}, nil
				},
				videoGet: func(_ context.Context, id string) (upstreammedia.VideoStatus, error) {
					state, percent, code := next(id)
					return upstreammedia.VideoStatus{TaskID: id, Status: state, Progress: percent, FailureCode: code}, nil
				},
			}}
			s := &Service{}
			plan, err := newOperatorProbePlan(s, probeTestConfig(models.ValidationContract{Capability: capability}, upstream), "")
			if err != nil {
				t.Fatal(err)
			}
			var last OperatorProbeUpdate
			var seen []float64
			s.runOperatorProbe(t.Context(), plan, time.Second, time.Second, time.Millisecond, func(u OperatorProbeUpdate) {
				if u.Stage == "running" && u.MediaStage == "generating" && u.ProgressPercent != nil {
					seen = append(seen, *u.ProgressPercent)
				}
				last = u
			})
			if posts != 1 || polls != 2 || !reflect.DeepEqual(seen, []float64{0, 29.5}) || last.Stage != "failed" ||
				last.Diagnostic == nil || last.Diagnostic.UpstreamCode != "insufficient_quota" || last.ProgressPercent != nil {
				t.Fatalf("posts=%d polls=%d progress=%v terminal=%+v", posts, polls, seen, last)
			}
		})
	}
}

type recoveryReadOnlyMedia struct {
	MediaUpstream // Unimplemented methods panic, including every POST.
	content       func(string) []byte
}

func (r recoveryReadOnlyMedia) GetVideoContent(_ context.Context, id string) ([]byte, error) {
	return r.content(id), nil
}

func TestRecoveredProbeReadsOnlyOriginalScopeAndTask(t *testing.T) {
	const scope, task = "channel:original", "task-original"
	reads := 0
	s := Service{Exits: map[string]UpstreamClients{scope: {Media: recoveryReadOnlyMedia{content: func(id string) []byte {
		if id != task {
			t.Fatalf("wrong task %q", id)
		}
		reads++
		return testProbeMP4()
	}}}}}
	var last OperatorProbeUpdate
	s.ResumeOperatorProbe(t.Context(), OperatorProbeObservation{Scope: scope, Mode: ProbeTextToVideo, Model: "original-model"},
		OperatorProbeUpdate{UpstreamTaskID: task, UpstreamStatus: "completed"}, func(u OperatorProbeUpdate) { last = u })
	if reads != 1 || last.Stage != "succeeded" || len(last.Media) == 0 {
		t.Fatalf("reads=%d stage=%s", reads, last.Stage)
	}
	s.ResumeOperatorProbe(t.Context(), OperatorProbeObservation{Scope: "removed", Mode: ProbeTextToVideo, Model: "original-model"},
		OperatorProbeUpdate{UpstreamTaskID: task, UpstreamStatus: "completed"}, func(u OperatorProbeUpdate) { last = u })
	if reads != 1 || last.Stage != ProbeObservationPending {
		t.Fatalf("missing scope fell back: %s", last.Stage)
	}
}

func TestOperatorProbeUncertainImageDoesNotResubmitOrInventCost(t *testing.T) {
	s := &Service{}
	posts := 0
	upstream := operatorProbeClients{
		media: mockProbeMedia{imageEdit: func(_ context.Context, body map[string]json.RawMessage, reference []byte, extension string) (upstreammedia.ImageResult, error) {
			posts++
			if body["image"] != nil || !bytes.Equal(reference, validationReference) || extension != "png" {
				t.Fatal("incorrect multipart fixture")
			}
			return upstreammedia.ImageResult{}, upstreammedia.ErrTransport
		}},
		ledger: func(context.Context, string, string) (aicosttest.UsageSummary, error) {
			t.Fatal("must not query an uncorrelated ledger")
			return aicosttest.UsageSummary{}, nil
		},
	}
	plan, err := newOperatorProbePlan(s, probeTestConfig(models.ValidationContract{Capability: "image_edit"}, upstream), "")
	if err != nil {
		t.Fatal(err)
	}
	var last OperatorProbeUpdate
	report := func(update OperatorProbeUpdate) { last = update }
	s.runOperatorProbe(context.Background(), plan, time.Second, time.Second, time.Millisecond, report)
	s.runOperatorProbe(context.Background(), plan, time.Second, time.Second, time.Millisecond, report)
	if posts != 1 || last.Stage != "submit_unknown" || last.BillingStatus != "unavailable" || last.ConsumeUSD != "" || last.Media != nil {
		t.Fatalf("unexpected submission outcome after %d dispatches: %+v", posts, last)
	}
}

func TestOperatorGeminiEditSelectsNativeReferenceWithoutPrice(t *testing.T) {
	s := &Service{}
	posts := 0
	config := probeTestConfig(models.ValidationContract{Capability: "image_edit"}, operatorProbeClients{
		geminiReference: func(_ context.Context, model, prompt string, ref []byte) (upstreammedia.ImageResult, error) {
			posts++
			if model != "mock-upstream" || prompt == "" || !bytes.Equal(ref, validationReference) {
				t.Fatal("Gemini did not receive the shared reference fixture")
			}
			return upstreammedia.ImageResult{RequestID: "mock-request"}, upstreammedia.ErrStatus
		},
		ledger: func(context.Context, string, string) (aicosttest.UsageSummary, error) {
			t.Fatal("catalog connectivity plan must not wait for a price or ledger")
			return aicosttest.UsageSummary{}, nil
		},
	})
	config.contract.ImageWireProtocol = "gemini_generate_content"
	config.contract.Billing.QuotaPerUSD = 0
	plan, err := newOperatorProbePlan(s, config, ProbeImageToImage)
	if err != nil {
		t.Fatal(err)
	}
	var last OperatorProbeUpdate
	for range 2 {
		s.runOperatorProbe(context.Background(), plan, time.Second, time.Second, time.Millisecond, func(update OperatorProbeUpdate) { last = update })
	}
	if posts != 1 || last.Stage != "submit_unknown" || last.UpstreamRequestID != "mock-request" {
		t.Fatalf("unexpected probe: %d posts, %+v", posts, last)
	}
}

func TestOperatorProbeAcceptsOnlyValidatedImageBytes(t *testing.T) {
	ctx := context.Background()
	got, mime, err := probeImageContent(ctx, "mock", nil, validationReference, "", nil)
	if err != nil || mime != "image/png" || !bytes.Equal(got, validationReference) {
		t.Fatalf("valid PNG rejected: %v", err)
	}
	for _, invalid := range [][]byte{[]byte("<html>not an image</html>"), validationReference[:48], testProbeMP4()} {
		got, mime, err := probeImageContent(ctx, "mock", nil, invalid, "", nil)
		if err == nil || mime != "" || got != nil {
			t.Fatal("invalid or non-image media returned")
		}
	}
}
