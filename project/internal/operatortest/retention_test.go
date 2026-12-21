package operatortest

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/generation"
)

func TestExpiredReceiptCompactsAndNeverRedispatches(t *testing.T) {
	const owner, key, model, mode = "operator", "original-key", "sample-model", "text_chat"
	runner := &stubConfiguredRunner{stubDiagnosticRunner: &stubDiagnosticRunner{}}
	dir := filepath.Join(t.TempDir(), "journal")
	s, err := New(dir, runner)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.operatorDir(owner), 0700); err != nil {
		t.Fatal(err)
	}
	stream := false
	input := generation.ConfiguredProbeInput{TemplateVersion: 7, Stream: &stream, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"secret prompt"`)}}
	digest, err := configuredInputDigest(input)
	if err != nil {
		t.Fatal(err)
	}
	id := testID(owner, key)
	path := s.path(owner, id)
	old := journal{Receipt: Receipt{ID: id, ModelID: model, Mode: mode, Status: "succeeded", TemplateVersion: 7, Stream: &stream,
		Text: "private-output", Message: "private-result", MediaReady: true, Billing: Billing{Status: "matched", Net: "1.25"}},
		RequestedMode: mode, InputDigest: digest, RequestID: "upstream-request", TaskID: "upstream-task"}
	if err := reserveFile(path, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".media", []byte("expired-media"), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-receiptLifetime - time.Minute)
	for _, name := range []string{path, path + ".media"} {
		if err := os.Chtimes(name, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	s.active[id] = owner
	s.cleanupReceipts(time.Now())
	if active, err := s.Status(owner, id); err != nil || active.Text != "private-output" {
		t.Fatalf("active receipt was compacted: %+v, %v", active, err)
	}
	delete(s.active, id)
	// Startup compacts old receipts even if their operator never returns.
	reopened, err := New(dir, runner)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	for _, secret := range []string{"private-output", "private-result", "1.25", "upstream-request", "upstream-task"} {
		if err != nil || strings.Contains(string(raw), secret) {
			t.Fatalf("expired detail still stored: %q, %v", secret, err)
		}
	}
	if _, err := os.Stat(path + ".media"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired result file was not removed: %v", err)
	}
	got, err := reopened.StartConfigured(t.Context(), owner, key, model, mode, input)
	if err != nil || got.ID != id || got.Status != "succeeded" || got.Billing.Status != "unavailable" || got.Stream == nil || *got.Stream || got.Text != "" || got.MediaReady {
		t.Fatalf("invalid compacted replay: %+v, %v", got, err)
	}
	input.Parameters["prompt"] = json.RawMessage(`"changed"`)
	if _, err := reopened.StartConfigured(t.Context(), owner, key, model, mode, input); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed input reused expired key: %v", err)
	}
	if runner.plans != 0 || runner.runs.Load() != 0 {
		t.Fatal("expired request was replanned or dispatched")
	}
}

func TestReceiptCleanupPreservesRecoveryWindowAndUncertainStatus(t *testing.T) {
	const owner, key = "operator", "accepted-without-result"
	s, err := New(filepath.Join(t.TempDir(), "journal"), &stubRunner{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.operatorDir(owner), 0700); err != nil {
		t.Fatal(err)
	}
	id := testID(owner, key)
	path := s.path(owner, id)
	now := time.Now()
	until := now.Add(time.Minute)
	j := journal{Receipt: Receipt{ID: id, ModelID: "sample", Mode: "video_generation", Status: "running"},
		TaskID: "known-provider-task", ResumeUntil: &until}
	if err := reserveFile(path, j); err != nil {
		t.Fatal(err)
	}
	stamp := now.Add(-receiptLifetime)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	s.cleanupReceipts(now.Add(time.Second))
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "known-provider-task") {
		t.Fatalf("recovery context expired early: %v", err)
	}
	s.cleanupReceipts(until)
	got, err := s.Lookup(owner, key)
	if err != nil || got.Status != generation.ProbeObservationPending || got.Billing.Status != "unavailable" {
		t.Fatalf("compaction lost uncertainty: %+v, %v", got, err)
	}
	raw, err = os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "known-provider-task") {
		t.Fatalf("expired upstream task ID still stored: %v", err)
	}
}
