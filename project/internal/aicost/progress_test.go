package aicost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestTaskProgressStrictPercentages(t *testing.T) {
	for _, raw := range []string{"0", "0.5", "45", "99.25", "100", "1e2"} {
		t.Run(raw, func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"task_id":"task_1","status":"processing","progress":%s}`, raw))
			video, err := parseVideoStatus(body)
			if err != nil || video.Progress == nil {
				t.Fatalf("video progress %s: %+v, %v", raw, video, err)
			}
			image, err := parseImageResponse(body, true)
			if err != nil || image.Progress == nil || *image.Progress != *video.Progress {
				t.Fatalf("image progress %s: %v", raw, err)
			}
			if raw == "0.5" && *image.Progress != 0.5 {
				t.Fatal("fraction was incorrectly scaled to a percentage")
			}
		})
	}
	for _, raw := range []string{`"45"`, `"45%"`, `true`, `[]`, `{}`, `-0.1`, `100.1`, `1e999`} {
		t.Run("invalid_"+raw, func(t *testing.T) {
			for _, state := range []string{"processing", "completed", "failed"} {
				body := []byte(fmt.Sprintf(`{"task_id":"task_1","status":%q,"progress":%s}`, state, raw))
				video, err := parseVideoStatus(body)
				if err != nil || video.Progress != nil || video.Status != state {
					t.Fatalf("invalid optional video percentage affected status: %+v %v", video, err)
				}
				image, err := parseImageResponse(body, true)
				if err != nil || image.Progress != nil || image.Status != state {
					t.Fatalf("invalid optional image percentage affected status: %v", err)
				}
			}
		})
	}
}

func TestInvalidProgressDoesNotBypassCoreValidationOrDiscardImage(t *testing.T) {
	image, err := parseImageResponse([]byte(`{"task_id":"task_1","status":"completed","progress":"bad","url":"https://www.aicost.me/result.png"}`), true)
	if err != nil || image.Progress != nil || image.ResultReference() != "https://www.aicost.me/result.png" {
		t.Fatalf("valid completed image lost due to optional progress: %v", err)
	}
	for _, body := range []string{
		`{"task_id":"task/1","status":"completed","progress":"bad"}`,
		`{"task_id":"task_1","status":"unexpected","progress":"bad"}`,
		`{"task_id":"task_1","status":"completed","progress":NaN}`,
	} {
		if _, err := parseVideoStatus([]byte(body)); !errors.Is(err, ErrResponse) {
			t.Fatalf("invalid core video response accepted: %v", err)
		}
		if _, err := parseImageResponse([]byte(body), true); !errors.Is(err, ErrResponse) {
			t.Fatalf("invalid core image response accepted: %v", err)
		}
	}
}

func TestProgressNeverInferredFromStatusOrOtherFields(t *testing.T) {
	for _, extra := range []string{"", `,"progress":null`, `,"progress_text":"45%"`, `,"percent":45`, `,"data":{"progress":45}`} {
		video, err := parseVideoStatus([]byte(`{"task_id":"task_1","status":"succeeded"` + extra + `}`))
		if err != nil || video.Progress != nil {
			t.Fatalf("video invented progress for %s: %+v, %v", extra, video, err)
		}
	}
	for _, extra := range []string{"", `,"progress":null`, `,"progress_text":"45%"`, `,"percent":45`} {
		image, err := parseImageResponse([]byte(`{"task_id":"task_1","status":"succeeded"`+extra+`}`), true)
		if err != nil || image.Progress != nil {
			t.Fatalf("image invented progress for %s: %v", extra, err)
		}
	}
}

func TestProgressSurvivesClientPollingAndTrackedSubmission(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Oneapi-Request-Id", "req_1")
		if r.URL.Path == "/v1/images/generations/task_1" {
			fmt.Fprint(w, `{"data":{"data":{"task_id":"task_1","status":"processing","progress":23.5}}}`)
			return
		}
		fmt.Fprint(w, `{"id":"task_1","status":"IN_PROGRESS","progress":45,"progress_text":"45%"}`)
	})
	video, err := c.GetVideoStatus(context.Background(), "task_1")
	if err != nil || video.Progress == nil || *video.Progress != 45 {
		t.Fatalf("video polling progress: %+v, %v", video, err)
	}
	image, err := c.GetImageResult(context.Background(), "task_1")
	if err != nil || image.Progress == nil || *image.Progress != 23.5 {
		t.Fatalf("wrapped image polling progress: %v", err)
	}
	submission, err := c.CreateVideoTracked(context.Background(), []byte(`{"model":"video","prompt":"hello"}`))
	if err != nil || submission.Progress == nil || *submission.Progress != 45 {
		t.Fatalf("tracked submission progress: %+v, %v", submission, err)
	}
}

func TestMediaTaskFailureDisclosesOnlyRecognizedCodes(t *testing.T) {
	for _, kind := range []string{"image", "image status", "video"} {
		for _, tc := range []struct{ status, id, code, want string }{
			{"failed", "task_1", "insufficient_quota", "insufficient_quota"},
			{"failed", "task_1", "private-code", ""},
			{"completed", "task_1", "server_error", ""},
			{"failed", "different_task", "server_error", ""},
		} {
			c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"task_id":%q,"status":%q,"error":{"code":%q,"message":"private-prompt-echo"}}`, tc.id, tc.status, tc.code)
			})
			var code string
			var err error
			switch kind {
			case "image":
				var result ImageResult
				result, err = c.GetImageResult(t.Context(), "task_1")
				code = result.FailureCode
			case "image status":
				var result ImageResult
				result, err = c.GetImageStatus(t.Context(), "task_1")
				code = result.FailureCode
			default:
				var result VideoStatus
				result, err = c.GetVideoStatus(t.Context(), "task_1")
				code = result.FailureCode
			}
			if (err == nil) != (tc.status == "failed" && tc.id == "task_1") || code != tc.want {
				t.Fatalf("%s task: code=%q err=%v", kind, code, err)
			}
		}
	}
}
