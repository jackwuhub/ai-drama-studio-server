package aicost

import (
	"errors"
	"testing"
)

func TestStructuredMediaFailureDoesNotRequireLedgerID(t *testing.T) {
	const failed = `{"task_id":"task_1","status":"failed","error":{"code":"content_policy_violation","message":"private prompt"}}`
	img, err := parseImageResponse([]byte(failed), true)
	if err != nil || img.TaskID != "task_1" || img.Status != "failed" || img.FailureCode != "content_policy_violation" {
		t.Fatalf("failed image: %+v %v", img, err)
	}
	video, err := trackedVideoResultForMode([]byte(failed), "", nil, true)
	if err != nil || video.RequestID != "" || video.TaskID != "task_1" || video.Status != "failed" || video.FailureCode != "content_policy_violation" {
		t.Fatalf("failed video: %+v %v", video, err)
	}
	video, err = trackedVideoResultForMode([]byte(failed), "traceable-request", HTTPStatusError(502), true)
	if !errors.Is(err, ErrStatus) || video.RequestID != "traceable-request" || video.TaskID != "" || video.Status != "" || video.FailureCode != "" {
		t.Fatalf("HTTP-only failure was interpreted as proof: %+v %v", video, err)
	}
	for _, malformed := range []string{
		`{"status":"failed","error":{"code":"content_policy_violation"}}`,
		`{"task_id":"task_1","status":"running","error":{"code":"content_policy_violation"}}`,
	} {
		if _, err := parseImageResponse([]byte(malformed), true); !errors.Is(err, ErrResponse) {
			t.Fatalf("ambiguous image accepted: %v", err)
		}
		if _, err := trackedVideoResultForMode([]byte(malformed), "", nil, true); !errors.Is(err, ErrResponse) {
			t.Fatalf("ambiguous video accepted: %v", err)
		}
	}
}
