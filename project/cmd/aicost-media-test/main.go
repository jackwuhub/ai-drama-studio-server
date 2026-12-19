// aicost-media-test is a deliberately opt-in, operator-only paid experiment.
// Check the model's current price and supported parameters before invoking it.
// Video experiments use a caller-checked 5–15 second duration; fixed model
// exceptions such as the verified 4-second 1080p contract are not accepted by
// this generic CLI and must use the operator's model-specific test path.
// Example (never run by tests):
// AICOST_PAID_TEST_RUN=1 AICOST_TEST_KIND=image AICOST_TEST_MODEL=gpt-image-2 AICOST_TOKEN=<secret> go run ./cmd/aicost-media-test
// A POST may charge even if its result is unknown: NEVER automatically retry.
// Keep local request/task IDs private for reconciliation or read-only polling.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/videoduration"
)

var errDisabled = errors.New("AICost media test disabled: explicit paid opt-in and parameters required")
var errProbe = errors.New("AICost media test failed (details redacted; do not retry an uncertain POST)")

// mediaClient is intentionally narrow: no arbitrary endpoint, HTTP request,
// transport, user-supplied prompt, or URL can enter this command.
type mediaClient interface {
	GenerateImage(context.Context, string) (aicosttest.ImageSummary, error)
	GetImage(context.Context, string) (aicosttest.ImageSummary, error)
	CreateVideo(context.Context, string, int, string, string) (aicosttest.VideoSummary, error)
	GetVideo(context.Context, string) (aicosttest.VideoSummary, error)
}

func main() {
	if err := run(context.Background(), os.Getenv, func(token string) (mediaClient, error) {
		return aicosttest.NewClient(token)
	}, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run takes a client factory solely for offline tests. The actual executable
// always uses NewClient, which pins the origin and never follows redirects.
func run(ctx context.Context, getenv func(string) string, newClient func(string) (mediaClient, error), output io.Writer) error {
	if getenv("AICOST_PAID_TEST_RUN") != "1" {
		return errDisabled
	}
	kind := getenv("AICOST_TEST_KIND")
	if kind != "image" && kind != "image-poll" && kind != "video" && kind != "video-poll" {
		return errDisabled
	}
	token := getenv("AICOST_TOKEN")
	if token == "" {
		return errDisabled
	}
	model := getenv("AICOST_TEST_MODEL")
	if kind != "video-poll" && kind != "image-poll" && model == "" {
		return errDisabled
	}
	seconds, resolution, aspect, taskID := 0, "", "", ""
	if kind == "video" {
		var err error
		seconds, err = strconv.Atoi(getenv("AICOST_TEST_SECONDS"))
		resolution, aspect = getenv("AICOST_TEST_RESOLUTION"), getenv("AICOST_TEST_ASPECT")
		if err != nil || !videoduration.Valid(seconds) ||
			(resolution != "480p" && resolution != "720p") ||
			(aspect != "16:9" && aspect != "9:16" && aspect != "1:1") {
			return errDisabled
		}
	}
	if kind == "video-poll" || kind == "image-poll" {
		taskID = getenv("AICOST_TASK_ID")
		if !safeTaskID(taskID) {
			return errDisabled
		}
	}
	client, err := newClient(token)
	if err != nil {
		return errProbe
	}
	switch kind {
	case "image":
		result, err := client.GenerateImage(ctx, model)
		// A response ID survives even an HTTP status or malformed envelope.
		// Output only the narrow validated identifier and parser-owned shape.
		if err != nil {
			if safeTaskID(result.RequestID) {
				shape := result.Shape
				if shape == "" {
					shape = aicosttest.ImageShapeDiagnostic(err)
				}
				shape = aicosttest.SafeImageShape(shape)
				if _, writeErr := fmt.Fprintf(output, "aicost-media-test kind=image request_id=%s shape=%s diagnostic=%+v result=unknown\n", result.RequestID, shape, aicosttest.SafeImageDiagnostic(result.Diagnostic)); writeErr != nil {
					return errProbe
				}
			}
			return errProbe
		}
		if !safeTaskID(result.RequestID) || !safeStatus(result.Status, true) || result.Count < 0 || result.Count > 1 || result.TaskID != "" && !safeTaskID(result.TaskID) {
			return errProbe
		}
		if _, err = fmt.Fprintf(output, "aicost-media-test kind=image request_id=%s shape=%s diagnostic=%+v status=%s count=%d task_id=%s\n", result.RequestID, aicosttest.SafeImageShape(result.Shape), aicosttest.SafeImageDiagnostic(result.Diagnostic), result.Status, result.Count, result.TaskID); err != nil {
			return errProbe
		}
	case "image-poll":
		result, err := client.GetImage(ctx, taskID)
		if err != nil || result.TaskID != taskID || !safeStatus(result.Status, false) {
			return errProbe
		}
		if _, err = fmt.Fprintf(output, "aicost-media-test kind=image-poll status=%s task_present=true\n", result.Status); err != nil {
			return errProbe
		}
	case "video":
		result, err := client.CreateVideo(ctx, model, seconds, resolution, aspect)
		if err != nil || !safeTaskID(result.TaskID) || !safeStatus(result.Status, false) {
			return errProbe
		}
		// Task IDs are not secrets, but keep this local output private: it enables
		// an operator to poll later without creating a persistent task-ID file.
		if _, err = fmt.Fprintf(output, "aicost-media-test kind=video task_created=true status=%s task_id=%s\n", result.Status, result.TaskID); err != nil {
			return errProbe
		}
	case "video-poll":
		result, err := client.GetVideo(ctx, taskID)
		if err != nil || result.TaskID != taskID || !safeStatus(result.Status, false) {
			return errProbe
		}
		if _, err = fmt.Fprintf(output, "aicost-media-test kind=video-poll status=%s task_present=true\n", result.Status); err != nil {
			return errProbe
		}
	}
	return nil
}

func safeTaskID(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if r < 'a' || r > 'z' {
			if r < 'A' || r > 'Z' {
				if r < '0' || r > '9' {
					if r != '-' && r != '_' {
						return false
					}
				}
			}
		}
	}
	return true
}

func safeStatus(s string, allowEmpty bool) bool {
	if allowEmpty && s == "" {
		return true
	}
	switch s {
	case "queued", "pending", "processing", "running", "in_progress", "completed", "succeeded", "failed", "cancelled", "canceled", "error", "rejected", "content_filter", "NOT_START", "IN_PROGRESS", "SUCCESS", "FAILURE":
		return true
	}
	return false
}
