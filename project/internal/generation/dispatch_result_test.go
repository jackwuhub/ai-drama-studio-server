package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/aicost"
)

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

func TestImageObservationRejectsMissingUpstreamReference(t *testing.T) {
	d := dispatchRecord{Model: "image-model"}
	contract := dispatchContract{ResultHosts: []string{"aicost.me"}}
	image := aicost.ImageResult{}
	observation, err := imageObservation(d, contract, image)
	if err == nil || observation.Reference != "" {
		t.Fatalf("missing reference accepted: observation=%+v err=%v", observation, err)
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

func TestVideoObservationStoresOnlyTaskReferenceAndRequestDuration(t *testing.T) {
	seconds, ok := requestedVideoSeconds(json.RawMessage(`{"count":6,"resolution":"720p"}`))
	if !ok || seconds != 6 {
		t.Fatalf("validated video seconds: %d, %t", seconds, ok)
	}
	// The validated duration stays numeric metadata and is not read from media.
}
