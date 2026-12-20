package operatortest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/modeltemplate"
)

type stubRunner struct {
	runs atomic.Int64
	done chan struct{}
}

func (s *stubRunner) OperatorProbeModes(context.Context, string) ([]string, error) {
	return []string{"text_to_image"}, nil
}
func (s *stubRunner) PlanOperatorProbe(context.Context, string, string) (generation.OperatorProbePlan, error) {
	return generation.OperatorProbePlan{Mode: "text_to_image", Prompt: "sample"}, nil
}
func (s *stubRunner) RunOperatorProbe(_ context.Context, _ generation.OperatorProbePlan, report func(generation.OperatorProbeUpdate)) {
	s.runs.Add(1)
	report(generation.OperatorProbeUpdate{Stage: "running", UpstreamStatus: "queued"})
	report(generation.OperatorProbeUpdate{Stage: "succeeded", BillingStatus: "matched", ConsumeUSD: "0.012", RefundUSD: "0.002", NetUSD: "0.01", Media: []byte("fixture"), MIME: "image/png"})
	close(s.done)
}

func TestRestartRetainsIdempotencyAndReceipt(t *testing.T) {
	runner := &stubRunner{done: make(chan struct{})}
	dir := filepath.Join(t.TempDir(), "journal")
	s, err := New(dir, runner)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := s.Start(t.Context(), "operator-a", "key-1", "image-1", "text_to_image")
	if err != nil || receipt.Status != "submitting" {
		t.Fatalf("start: %+v %v", receipt, err)
	}
	select {
	case <-runner.done:
	case <-time.After(time.Second):
		t.Fatal("runner never finished")
	}
	s2, err := New(dir, runner)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s2.Start(t.Context(), "operator-a", "key-1", "image-1", "text_to_image")
	if err != nil || r.Billing.Net != "0.01" || !r.MediaReady || runner.runs.Load() != 1 {
		t.Fatalf("restart: %+v %v", r, err)
	}
	if _, err = s2.Start(t.Context(), "operator-a", "key-1", "different", "text_to_image"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err = s2.Status("operator-b", r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, _, err = s2.Content("operator-b", r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if b, mime, err := s2.Content("operator-a", r.ID); string(b) != "fixture" || mime != "image/png" || err != nil {
		t.Fatalf("media: %s %s %v", b, mime, err)
	}
}

type stubConnectivityRunner struct {
	stubRunner
	begin  func(string, string) error
	finish func(string, string) error
	stage  string
	task   string
}

func (s *stubConnectivityRunner) ConnectivityProbeModes(context.Context, string, string) ([]string, error) {
	return []string{generation.ProbeText}, nil
}
func (s *stubConnectivityRunner) PlanConnectivityProbe(context.Context, string, string, string) (generation.OperatorProbePlan, error) {
	return generation.OperatorProbePlan{Mode: generation.ProbeText, Prompt: "fixed"}, nil
}
func (s *stubConnectivityRunner) BeginConnectivityProbe(_ context.Context, _ generation.OperatorProbePlan, operator, id string) error {
	return s.begin(operator, id)
}
func (s *stubConnectivityRunner) FinishConnectivityProbe(_ context.Context, _ generation.OperatorProbePlan, id, status string) error {
	return s.finish(id, status)
}
func (s *stubConnectivityRunner) RunOperatorProbe(ctx context.Context, _ generation.OperatorProbePlan, report func(generation.OperatorProbeUpdate)) {
	s.runs.Add(1)
	if ctx.Err() != nil {
		return
	}
	report(generation.OperatorProbeUpdate{Stage: s.stage, Text: "sample", BillingStatus: "unavailable", UpstreamTaskID: s.task})
	close(s.done)
}

func TestSavedPriceConnectivityUsesDurableBoundReceipt(t *testing.T) {
	for _, tc := range []struct{ stage, evidence, receiptStatus string }{
		{"succeeded", "passed", "passed"}, {"failed", "failed", "failed"}, {"submit_unknown", "failed", "failed"}, {"succeeded", "passed", "unavailable"},
	} {
		t.Run(tc.stage+"/"+tc.receiptStatus, func(t *testing.T) {
			const operator, key, model, price = "operator", "key", "model", "saved-price"
			runner := &stubConnectivityRunner{stubRunner: stubRunner{done: make(chan struct{})}, stage: tc.stage}
			dir := filepath.Join(t.TempDir(), "journal")
			s, err := New(dir, runner)
			if err != nil {
				t.Fatal(err)
			}
			readFile := func(id string) (journal, error) {
				var j journal
				raw, err := os.ReadFile(s.path(operator, id))
				if err == nil {
					err = json.Unmarshal(raw, &j)
				}
				return j, err
			}
			runner.begin = func(gotOperator, id string) error {
				j, err := readFile(id)
				if err != nil || j.Status != "submitting" || j.Connectivity != "pending" || j.PriceVersionID != price || gotOperator != operator {
					t.Errorf("reservation was not durable before evidence: %+v %v", j, err)
					return ErrStorage
				}
				return nil
			}
			runner.finish = func(id, status string) error {
				j, err := readFile(id)
				if err != nil || j.Status != tc.stage || status != tc.evidence || j.Connectivity != "pending" || j.PriceVersionID != price {
					t.Errorf("terminal observation was not durable before evidence: %+v %v status %s", j, err, status)
					return ErrStorage
				}
				if tc.receiptStatus == "unavailable" {
					return ErrStorage
				}
				return nil
			}
			request, disconnect := context.WithCancel(t.Context())
			defer disconnect()
			r, err := s.StartWithPrice(request, operator, key, model, generation.ProbeText, price)
			disconnect()
			if err != nil || r.Connectivity != "pending" || r.PriceVersionID != price {
				t.Fatalf("start: %+v %v", r, err)
			}
			select {
			case <-runner.done:
			case <-time.After(3 * time.Second):
				t.Fatal("detached runner did not finish")
			}
			reopened, err := New(dir, runner)
			if err != nil {
				t.Fatal(err)
			}
			got, err := reopened.StartWithPrice(t.Context(), operator, key, model, generation.ProbeText, price)
			if err != nil || got.Status != tc.stage || got.Connectivity != tc.receiptStatus || runner.runs.Load() != 1 {
				t.Fatalf("replay: %+v %v", got, err)
			}
			for _, other := range []string{"", "another-price"} {
				if _, err := reopened.StartWithPrice(t.Context(), operator, key, model, generation.ProbeText, other); !errors.Is(err, ErrConflict) {
					t.Fatalf("different price %q did not conflict: %v", other, err)
				}
			}
		})
	}
}

func TestSavedPriceConnectivityNeverDispatchesWithoutReservation(t *testing.T) {
	runner := &stubConnectivityRunner{begin: func(string, string) error { return generation.ErrOperatorProbePrice }}
	s, err := New(filepath.Join(t.TempDir(), "journal"), runner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartWithPrice(t.Context(), "operator", "key", "model", "", "saved-price"); !errors.Is(err, generation.ErrOperatorProbePrice) {
		t.Fatal(err)
	}
	r, err := s.StartWithPrice(t.Context(), "operator", "key", "model", "", "saved-price")
	if err != nil || r.Status != "failed" || r.Connectivity != "unavailable" || runner.runs.Load() != 0 {
		t.Fatalf("failed begin must be final and dispatch nothing: %+v %v", r, err)
	}
}

func TestKnownTaskWithoutResultSurvivesReopenWithoutDispatchOrVerdict(t *testing.T) {
	for _, tc := range []struct{ stage, task, want string }{
		{generation.ProbeObservationPending, "accepted-task", generation.ProbeObservationPending},
		{"running", "accepted-task", generation.ProbeObservationPending}, // crash after accepting the task
		{"running", "", "submit_unknown"},                                // crash with no accepted task checkpoint
	} {
		t.Run(tc.stage+"/"+tc.task, func(t *testing.T) {
			const operator, key, model, mode = "operator", "key", "model", "video_generation"
			runner := &stubConfiguredRunner{
				stubConnectivityRunner: &stubConnectivityRunner{stubRunner: stubRunner{done: make(chan struct{})}, stage: tc.stage, task: tc.task,
					begin: func(string, string) error { return nil },
					finish: func(string, string) error {
						t.Error("an unobserved result must not be recorded as connectivity evidence")
						return nil
					}}, recordsConnectivity: true,
			}
			dir := filepath.Join(t.TempDir(), "journal")
			s, err := New(dir, runner)
			if err != nil {
				t.Fatal(err)
			}
			input := generation.ConfiguredProbeInput{TemplateVersion: 1, Parameters: map[string]json.RawMessage{}}
			started, err := s.StartConfigured(t.Context(), operator, key, model, mode, input)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-runner.done:
			case <-time.After(3 * time.Second):
				t.Fatal("operator probe did not finish")
			}
			reopened, err := New(dir, runner)
			if err != nil {
				t.Fatal(err)
			}
			byID, err := reopened.Status(operator, started.ID)
			if err != nil || byID.Status != tc.want || byID.Connectivity != "unavailable" || byID.MediaReady {
				t.Fatalf("unexpected persisted status: %+v %v", byID, err)
			}
			byKey, err := reopened.Lookup(operator, key)
			if err != nil || !reflect.DeepEqual(byKey, byID) {
				t.Fatalf("lookup returned a different receipt: %+v %v", byKey, err)
			}
			replay, err := reopened.StartConfigured(t.Context(), operator, key, model, mode, input)
			if err != nil || !reflect.DeepEqual(replay, byID) || runner.plans != 1 || runner.runs.Load() != 1 {
				t.Fatalf("existing attempt was not safely replayed: %+v %v", replay, err)
			}
		})
	}
}

func TestLegacyOperatorObservationTimeoutDoesNotMaskDefiniteFailure(t *testing.T) {
	const message = "未在限定时间内取得可验证的上游视频。"
	for _, tc := range []struct{ task, upstream, message, want string }{
		{"task", "processing", message, generation.ProbeObservationPending},
		{"task", "completed", message, "failed"}, // old message could also mean corrupt output
		{"task", "failed", "上游报告生成失败。", "failed"},
		{"", "", message, "failed"},
	} {
		t.Run(tc.upstream, func(t *testing.T) {
			const operator, key = "operator", "key"
			s, err := New(filepath.Join(t.TempDir(), "journal"), &stubRunner{})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(s.operatorDir(operator), 0700); err != nil {
				t.Fatal(err)
			}
			id := testID(operator, key)
			j := journal{Receipt: Receipt{ID: id, Mode: "video_generation", Status: "failed", UpstreamStatus: tc.upstream, Message: tc.message}, TaskID: tc.task}
			if err := reserveFile(s.path(operator, id), j); err != nil {
				t.Fatal(err)
			}
			got, err := s.Lookup(operator, key)
			if err != nil || got.Status != tc.want {
				t.Fatalf("status=%+v, err=%v", got, err)
			}
		})
	}
}

type stubConfiguredRunner struct {
	*stubConnectivityRunner
	plans               int
	bind                func(string, string) error
	route               *modeltemplate.Route
	recordsConnectivity bool
}

func (s *stubConfiguredRunner) ConfiguredProbeOptions(context.Context, string, string) (generation.ConfiguredProbeOptions, error) {
	return generation.ConfiguredProbeOptions{}, nil
}

func (s *stubConfiguredRunner) PlanConfiguredProbe(_ context.Context, _, price, mode string, _ generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error) {
	if price != "" {
		return generation.OperatorProbePlan{}, generation.ErrOperatorProbePrice
	}
	s.plans++
	return generation.OperatorProbePlan{Mode: mode, Prompt: "operator-private-prompt", ReferenceImage: true, Route: s.route, RecordsConnectivity: s.recordsConnectivity}, nil
}

func (s *stubConfiguredRunner) BindConfiguredProbeSource(_ generation.OperatorProbePlan, operator, id string) error {
	return s.bind(operator, id)
}

const privateEcho = "echo-of-private-stage-content"

type skillEchoRunner struct{ *stubConfiguredRunner }

func (s skillEchoRunner) RunOperatorProbe(_ context.Context, _ generation.OperatorProbePlan, report func(generation.OperatorProbeUpdate)) {
	s.runs.Add(1)
	report(generation.OperatorProbeUpdate{Stage: "running", Text: privateEcho, Message: privateEcho, UpstreamStatus: privateEcho,
		Diagnostic: &generation.OperatorProbeDiagnostic{Code: privateEcho}})
	report(generation.OperatorProbeUpdate{Stage: "succeeded", Text: privateEcho, Media: []byte(privateEcho), MIME: "image/png", BillingStatus: "unavailable"})
	close(s.done)
}

func TestOperatorSkillReceiptAndJournalNeverKeepEchoedContent(t *testing.T) {
	const operator, key, model, mode = "operator", "key", "model", "image_generation"
	runner := skillEchoRunner{&stubConfiguredRunner{
		stubConnectivityRunner: &stubConnectivityRunner{stubRunner: stubRunner{done: make(chan struct{})}},
		bind:                   func(string, string) error { return nil },
	}}
	dir := filepath.Join(t.TempDir(), "journal")
	s, err := New(dir, runner)
	if err != nil {
		t.Fatal(err)
	}
	input := generation.ConfiguredProbeInput{TemplateVersion: 3,
		Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"ordinary user text"`)},
		Skill:      &generation.OperatorProbeSkill{Stage: "asset_prompt", AssetKind: "scene", OptionIDs: []string{"art.custom-selection"}},
	}
	started, err := s.StartConfigured(t.Context(), operator, key, model, mode, input)
	if err != nil || !started.SkillApplied || started.Connectivity != "" {
		t.Fatalf("did not start a private diagnostic: %+v %v", started, err)
	}
	select {
	case <-runner.done:
	case <-time.After(time.Second):
		t.Fatal("mock did not complete")
	}
	reopened, err := New(dir, runner)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.StartConfigured(t.Context(), operator, key, model, mode, input)
	if err != nil || !got.SkillApplied || got.Status != "succeeded" || got.Text != "" || got.Message != "" || got.UpstreamStatus != "" || got.MediaReady || got.Input.Prompt != "" || got.Connectivity != "" || runner.runs.Load() != 1 {
		t.Fatalf("recovered receipt lost privacy or status: %+v %v", got, err)
	}
	if _, _, err := reopened.Content(operator, got.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("private generated content is available: %v", err)
	}
	path := s.path(operator, got.ID)
	if raw, err := os.ReadFile(path); err != nil || strings.Contains(string(raw), privateEcho) || strings.Contains(string(raw), "art.custom-selection") {
		t.Fatalf("private text or selection persisted in journal: %v", err)
	}
	if _, err := os.Stat(path + ".media"); !os.IsNotExist(err) {
		t.Fatalf("private media unexpectedly persisted: %v", err)
	}
	input.Skill.AssetKind = "character"
	if _, err := reopened.StartConfigured(t.Context(), operator, key, model, mode, input); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed selection reused an old attempt: %v", err)
	}
}

func TestConfiguredOperatorProbeDigestBindsFilesParametersAndVersion(t *testing.T) {
	const operator, key, model, mode = "operator", "key", "model", "image_edit"
	const privateFile = "private-input-contents"
	route := modeltemplate.Route{Method: http.MethodPost, Path: "/v1/images/edits"}
	runner := &stubConfiguredRunner{
		stubConnectivityRunner: &stubConnectivityRunner{stubRunner: stubRunner{done: make(chan struct{})}, stage: "succeeded"},
		route:                  &route,
		recordsConnectivity:    true,
	}
	dir := filepath.Join(t.TempDir(), "journal")
	s, err := New(dir, runner)
	if err != nil {
		t.Fatal(err)
	}
	input := func() generation.ConfiguredProbeInput {
		return generation.ConfiguredProbeInput{TemplateVersion: 3,
			Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"operator-private-prompt"`), "second": json.RawMessage(`true`)},
			Files:      map[string][][]byte{"images": {[]byte(privateFile), []byte("second-file")}},
		}
	}
	runner.begin = func(owner, id string) error {
		raw, err := os.ReadFile(s.path(owner, id))
		var j journal
		if err != nil || json.Unmarshal(raw, &j) != nil || !idPattern.MatchString(j.InputDigest) || j.Input.Prompt != "" || j.TemplateVersion != 3 ||
			j.Route == nil || *j.Route != route || j.Status != "submitting" || j.Connectivity != "pending" || j.PriceVersionID != "" ||
			strings.Contains(string(raw), privateFile) || strings.Contains(string(raw), "operator-private-prompt") {
			t.Errorf("reservation failed to keep input private: %+v %v", j, err)
			return ErrStorage
		}
		return nil
	}
	runner.finish = func(id string, status string) error {
		raw, err := os.ReadFile(s.path(operator, id))
		var j journal
		if err != nil || json.Unmarshal(raw, &j) != nil || status != "passed" || j.Status != "succeeded" || j.Connectivity != "pending" ||
			j.PriceVersionID != "" || j.Route == nil || *j.Route != route {
			t.Errorf("terminal observation was not durable before evidence: %+v %v status %s", j, err, status)
			return ErrStorage
		}
		return nil
	}
	r, err := s.StartConfigured(t.Context(), operator, key, model, mode, input())
	if err != nil || r.Input.Prompt != "" || !r.Input.Image || r.Connectivity != "pending" || r.PriceVersionID != "" || r.Route == nil || *r.Route != route {
		t.Fatalf("start: %+v %v", r, err)
	}
	select {
	case <-runner.done:
	case <-time.After(time.Second):
		t.Fatal("configured run never completed")
	}
	reopened, err := New(dir, runner)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.StartConfigured(t.Context(), operator, key, model, mode, input())
	if err != nil || got.ID != r.ID || got.Connectivity != "passed" || got.Status != "succeeded" || got.TemplateVersion != 3 || got.Route == nil || *got.Route != route {
		t.Fatalf("replay: %+v %v", got, err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*generation.ConfiguredProbeInput)
	}{
		{"version", func(in *generation.ConfiguredProbeInput) { in.TemplateVersion++ }},
		{"parameter", func(in *generation.ConfiguredProbeInput) { in.Parameters["prompt"] = json.RawMessage(`"other"`) }},
		{"file bytes", func(in *generation.ConfiguredProbeInput) { in.Files["images"][0][0] ^= 1 }},
		{"file order", func(in *generation.ConfiguredProbeInput) {
			group := in.Files["images"]
			group[0], group[1] = group[1], group[0]
		}},
		{"file field", func(in *generation.ConfiguredProbeInput) {
			in.Files["other"] = in.Files["images"]
			delete(in.Files, "images")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := input()
			tc.mutate(&changed)
			if _, err := reopened.StartConfigured(t.Context(), operator, key, model, mode, changed); !errors.Is(err, ErrConflict) {
				t.Fatalf("changed input did not conflict: %v", err)
			}
		})
	}
	for _, price := range []string{"", "saved-price"} {
		if _, err := reopened.StartWithPrice(t.Context(), operator, key, model, mode, price); !errors.Is(err, ErrConflict) {
			t.Fatalf("legacy dispatch should never replay configured attempt: %v", err)
		}
	}
	if runner.plans != 1 || runner.runs.Load() != 1 {
		t.Fatalf("replay or conflict started planner or runner: %d, %d", runner.plans, runner.runs.Load())
	}
}

func TestConfiguredDiagnosticBindsSourceAfterReservationAndFailsClosed(t *testing.T) {
	const operator, key = "operator", "key"
	runner := &stubConfiguredRunner{stubConnectivityRunner: &stubConnectivityRunner{}}
	s, err := New(filepath.Join(t.TempDir(), "journal"), runner)
	if err != nil {
		t.Fatal(err)
	}
	runner.bind = func(owner, id string) error {
		raw, err := os.ReadFile(s.path(owner, id))
		var j journal
		if owner != operator || err != nil || json.Unmarshal(raw, &j) != nil || j.ID != id || j.Status != "submitting" {
			t.Fatalf("source bound before reserve: %+v %v", j, err)
		}
		return generation.ErrOperatorProbeSource
	}
	input := generation.ConfiguredProbeInput{TemplateVersion: 1, Parameters: map[string]json.RawMessage{}}
	if _, err := s.StartConfigured(t.Context(), operator, key, "model", "image_edit", input); !errors.Is(err, generation.ErrOperatorProbeSource) {
		t.Fatalf("got %v", err)
	}
	receipt, err := s.StartConfigured(t.Context(), operator, key, "model", "image_edit", input)
	if err != nil || receipt.Status != "failed" || receipt.Billing.Status != "unavailable" || runner.runs.Load() != 0 {
		t.Fatalf("unexpected replay: %+v %v", receipt, err)
	}
}

func TestConfiguredEvidenceDoesNotDispatchIfBeginRejectsStaleTemplate(t *testing.T) {
	runner := &stubConfiguredRunner{
		stubConnectivityRunner: &stubConnectivityRunner{begin: func(_, _ string) error { return generation.ErrOperatorProbeTemplate }},
		recordsConnectivity:    true,
	}
	s, err := New(filepath.Join(t.TempDir(), "journal"), runner)
	if err != nil {
		t.Fatal(err)
	}
	input := generation.ConfiguredProbeInput{TemplateVersion: 1, Parameters: map[string]json.RawMessage{}}
	if _, err := s.StartConfigured(t.Context(), "operator", "key", "model", "text_chat", input); !errors.Is(err, generation.ErrOperatorProbeTemplate) {
		t.Fatalf("got %v", err)
	}
	got, err := s.Lookup("operator", "key")
	if err != nil || got.Status != "failed" || got.Connectivity != "unavailable" || runner.runs.Load() != 0 {
		t.Fatalf("failed reserve dispatched or left misleading evidence: %+v %v", got, err)
	}
}

func TestConfiguredReceiptsReadLegacyAndRejectCrossContractReplay(t *testing.T) {
	const operator, model, mode = "operator", "model", "text_chat"
	for _, tc := range []struct{ key, price, connectivity, viewStatus string }{
		{"legacy-diagnostic", "", "", ""},
		{"legacy-price", "saved-price", "passed", "passed"},
		{"configured-interrupted", "", "pending", "unavailable"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			runner := &stubConfiguredRunner{stubConnectivityRunner: &stubConnectivityRunner{}}
			s, err := New(filepath.Join(t.TempDir(), "journal"), runner)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(s.operatorDir(operator), 0700); err != nil {
				t.Fatal(err)
			}
			input := generation.ConfiguredProbeInput{TemplateVersion: 2, Parameters: map[string]json.RawMessage{}}
			id := testID(operator, tc.key)
			j := journal{Receipt: Receipt{ID: id, ModelID: model, Mode: mode, Status: "succeeded", TemplateVersion: 2,
				PriceVersionID: tc.price, Connectivity: tc.connectivity}, RequestedMode: mode}
			if tc.connectivity == "pending" {
				j.InputDigest, err = configuredInputDigest(input)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				digest := sha256.Sum256([]byte(`{"Version":2,"Parameters":{},"Files":{}}`))
				j.InputDigest = hex.EncodeToString(digest[:])
			}
			if err := reserveFile(s.path(operator, id), j); err != nil {
				t.Fatal(err)
			}
			got, err := s.Lookup(operator, tc.key)
			if err != nil || got.PriceVersionID != tc.price || got.Connectivity != tc.viewStatus || got.Route != nil {
				t.Fatalf("receipt: %+v %v", got, err)
			}
			if tc.connectivity != "pending" {
				if _, err := s.StartConfigured(t.Context(), operator, tc.key, model, mode, input); !errors.Is(err, ErrConflict) {
					t.Fatalf("legacy receipt replayed on submission: %v", err)
				}
			}
			if runner.plans != 0 || runner.runs.Load() != 0 {
				t.Fatal("receipt read or replay conflict initiated new test")
			}
		})
	}
}
