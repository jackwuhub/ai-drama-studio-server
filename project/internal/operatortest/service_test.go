package operatortest

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"ai-drama-studio-server/internal/generation"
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
