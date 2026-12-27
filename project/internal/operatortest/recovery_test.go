package operatortest

import (
	"context"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/generation"
)

type recoveryFixture struct{ calls chan string }

func (r recoveryFixture) RunOperatorProbe(context.Context, generation.OperatorProbePlan, func(generation.OperatorProbeUpdate)) {
	r.calls <- "unexpected submission"
}

func (r recoveryFixture) ResumeOperatorProbe(_ context.Context, o generation.OperatorProbeObservation, u generation.OperatorProbeUpdate, report func(generation.OperatorProbeUpdate)) {
	u.Stage, u.MIME, u.Media = "succeeded", "video/mp4", []byte("verified fixture")
	report(u)
	r.calls <- o.Scope + ":" + o.Model + ":" + u.UpstreamTaskID
}

func TestRecoverOriginalKnownTaskOnlyOnce(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	operator := "fixture"
	initial := &Service{dir: root}
	if err := os.Mkdir(initial.operatorDir(operator), 0700); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Minute)
	for _, j := range []journal{
		{Receipt: Receipt{ID: testID(operator, "known"), Mode: generation.ProbeTextToVideo, Status: generation.ProbeObservationPending}, TaskID: "original-task", ResumeUntil: &deadline,
			Observation: &generation.OperatorProbeObservation{Scope: "channel:original", Model: "original-model", Mode: generation.ProbeTextToVideo}},
		{Receipt: Receipt{ID: testID(operator, "legacy"), Mode: generation.ProbeTextToVideo, Status: "running"}, TaskID: "legacy-task"},
		{Receipt: Receipt{ID: testID(operator, "unknown"), Mode: generation.ProbeTextToVideo, Status: "running"}},
		{Receipt: Receipt{ID: testID(operator, "configured"), Mode: "video_generation", UnsavedConfiguration: true, Status: "running"}, TaskID: "configured-task", ResumeUntil: &deadline,
			Observation: &generation.OperatorProbeObservation{Scope: "channel:original", Model: "original-model", Mode: generation.ProbeImageToVideo}},
		{Receipt: Receipt{ID: testID(operator, "skill"), Mode: "video_generation", LegacyPrivateOutput: true, Status: "running"}, TaskID: "skill-task", ResumeUntil: &deadline,
			Observation: &generation.OperatorProbeObservation{Scope: "channel:original", Model: "original-model", Mode: generation.ProbeImageToVideo}},
		{Receipt: Receipt{ID: testID(operator, "wrong-media"), Mode: "image_generation", Status: "running"}, TaskID: "wrong-task", ResumeUntil: &deadline,
			Observation: &generation.OperatorProbeObservation{Scope: "channel:original", Model: "original-model", Mode: generation.ProbeTextToVideo}},
	} {
		if err := reserveFile(initial.path(operator, j.ID), j); err != nil {
			t.Fatal(err)
		}
	}
	r := recoveryFixture{calls: make(chan string, 4)}
	s, err := New(root, r)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"channel:original:original-model:original-task": true, "channel:original:original-model:configured-task": true, "channel:original:original-model:skill-task": true}
	for range 3 {
		select {
		case call := <-r.calls:
			if !want[call] {
				t.Fatal(call)
			}
			delete(want, call)
		case <-time.After(3 * time.Second):
			t.Fatalf("missing recovery: %v", want)
		}
	}
	got, err := s.Status(operator, testID(operator, "known"))
	if err != nil || got.Status != "succeeded" || !got.MediaReady {
		t.Fatalf("%+v %v", got, err)
	}
	configured, err := s.Status(operator, testID(operator, "configured"))
	if err != nil || configured.Status != "succeeded" || configured.Mode != "video_generation" || !configured.UnsavedConfiguration || configured.Connectivity != "" {
		t.Fatalf("wrong configured recovery: %+v %v", configured, err)
	}
	skill, err := s.Status(operator, testID(operator, "skill"))
	if err != nil || skill.Status != "succeeded" || !skill.LegacyPrivateOutput || skill.MediaReady || skill.Connectivity != "" {
		t.Fatalf("wrong private recovery: %+v %v", skill, err)
	}
	if _, err := New(root, r); err != nil {
		t.Fatal(err)
	}
	select {
	case call := <-r.calls:
		t.Fatalf("unexpected second call: %s", call)
	case <-time.After(30 * time.Millisecond):
	}
}
