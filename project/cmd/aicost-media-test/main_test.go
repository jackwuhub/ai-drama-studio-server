package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/aicosttest"
)

type fakeMediaClient struct {
	images, imagePolls, videos, polls int
	image                             aicosttest.ImageSummary
	video                             aicosttest.VideoSummary
	err                               error
}

func (f *fakeMediaClient) GenerateImage(_ context.Context, _ string) (aicosttest.ImageSummary, error) {
	f.images++
	return f.image, f.err
}
func (f *fakeMediaClient) GetImage(_ context.Context, _ string) (aicosttest.ImageSummary, error) {
	f.imagePolls++
	return f.image, f.err
}
func (f *fakeMediaClient) CreateVideo(_ context.Context, _ string, _ int, _, _ string) (aicosttest.VideoSummary, error) {
	f.videos++
	return f.video, f.err
}
func (f *fakeMediaClient) GetVideo(_ context.Context, _ string) (aicosttest.VideoSummary, error) {
	f.polls++
	return f.video, f.err
}

func testRun(env map[string]string, fake *fakeMediaClient) (string, error, int) {
	var out bytes.Buffer
	created := 0
	err := run(context.Background(), func(key string) string { return env[key] }, func(token string) (mediaClient, error) {
		created++
		if token != "secret-token" {
			return nil, errors.New("secret-token https://sensitive.invalid/response")
		}
		return fake, nil
	}, &out)
	return out.String(), err, created
}

func TestDisabledByDefaultAndRequiredInputs(t *testing.T) {
	base := map[string]string{"AICOST_PAID_TEST_RUN": "1", "AICOST_TEST_KIND": "video", "AICOST_TOKEN": "secret-token", "AICOST_TEST_MODEL": "explicit-model", "AICOST_TEST_SECONDS": "5", "AICOST_TEST_RESOLUTION": "480p", "AICOST_TEST_ASPECT": "16:9"}
	for _, key := range []string{"AICOST_PAID_TEST_RUN", "AICOST_TEST_KIND", "AICOST_TOKEN", "AICOST_TEST_MODEL", "AICOST_TEST_SECONDS", "AICOST_TEST_RESOLUTION", "AICOST_TEST_ASPECT"} {
		t.Run(key, func(t *testing.T) {
			env := make(map[string]string, len(base))
			for k, v := range base {
				env[k] = v
			}
			delete(env, key)
			fake := new(fakeMediaClient)
			out, err, created := testRun(env, fake)
			if err == nil || created != 0 || out != "" || fake.videos != 0 {
				t.Fatalf("unsafe default: output=%q error=%v constructed=%d requests=%d", out, err, created, fake.videos)
			}
		})
	}
}

func TestSingleImageAndVideoPostAndRedaction(t *testing.T) {
	image := &fakeMediaClient{image: aicosttest.ImageSummary{Status: "queued", TaskID: "image_task", RequestID: "req_123", Shape: "image shape keys=status,task_id data=absent status=queued"}}
	env := map[string]string{"AICOST_PAID_TEST_RUN": "1", "AICOST_TEST_KIND": "image", "AICOST_TOKEN": "secret-token", "AICOST_TEST_MODEL": "gpt-image-2"}
	out, err, created := testRun(env, image)
	if err != nil || created != 1 || image.images != 1 || image.videos != 0 || image.polls != 0 || !strings.Contains(out, "request_id=req_123 shape=image shape keys=status,task_id data=absent status=queued diagnostic={HTTPStatus:0 ContentType: ContentLength: ReadBytes:0 Outcome:unknown} status=queued count=0 task_id=image_task") {
		t.Fatalf("image: output=%q error=%v client=%d counts=%+v", out, err, created, image)
	}
	video := &fakeMediaClient{video: aicosttest.VideoSummary{TaskID: "task_123", Status: "queued"}}
	env["AICOST_TEST_KIND"] = "video"
	env["AICOST_TEST_MODEL"] = "explicit-model"
	env["AICOST_TEST_SECONDS"] = "5"
	env["AICOST_TEST_RESOLUTION"] = "480p"
	env["AICOST_TEST_ASPECT"] = "16:9"
	out, err, created = testRun(env, video)
	if err != nil || created != 1 || video.videos != 1 || video.images != 0 || video.polls != 0 || out != "aicost-media-test kind=video task_created=true status=queued task_id=task_123\n" {
		t.Fatalf("video: output=%q error=%v client=%d counts=%+v", out, err, created, video)
	}
	for _, leaked := range []string{"secret-token", "https://"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("sensitive value leaked: %q", leaked)
		}
	}
}

func TestImagePollReadOnlyAndFailClosed(t *testing.T) {
	env := map[string]string{"AICOST_PAID_TEST_RUN": "1", "AICOST_TEST_KIND": "image-poll", "AICOST_TOKEN": "secret-token"}
	fake := &fakeMediaClient{image: aicosttest.ImageSummary{TaskID: "task_123", Status: "pending"}}
	if out, err, created := testRun(env, fake); err == nil || out != "" || created != 0 {
		t.Fatalf("missing task ID: %q %v %d", out, err, created)
	}
	env["AICOST_TASK_ID"] = "task_123"
	out, err, created := testRun(env, fake)
	if err != nil || created != 1 || fake.images != 0 || fake.imagePolls != 1 || out != "aicost-media-test kind=image-poll status=pending task_present=true\n" {
		t.Fatalf("poll: %q %v %+v", out, err, fake)
	}
}

func TestImageUnknownResponsePrintsOnlyValidatedRequestID(t *testing.T) {
	env := map[string]string{"AICOST_PAID_TEST_RUN": "1", "AICOST_TEST_KIND": "image", "AICOST_TOKEN": "secret-token", "AICOST_TEST_MODEL": "gpt-image-2"}
	for _, tc := range []struct{ id, want string }{
		{"req_123", "aicost-media-test kind=image request_id=req_123 shape=unavailable diagnostic={HTTPStatus:0 ContentType: ContentLength: ReadBytes:0 Outcome:unknown} result=unknown\n"},
		{"req/secret", ""}, {"", ""},
	} {
		fake := &fakeMediaClient{image: aicosttest.ImageSummary{RequestID: tc.id}, err: errors.New("https://secret.invalid/base64")}
		out, err, created := testRun(env, fake)
		if err != errProbe || out != tc.want || created != 1 || fake.images != 1 || fake.imagePolls != 0 {
			t.Fatalf("unknown POST: %q %v %+v", out, err, fake)
		}
	}
}

func TestPollIsSeparateReadOnlyOperation(t *testing.T) {
	env := map[string]string{"AICOST_PAID_TEST_RUN": "1", "AICOST_TEST_KIND": "video-poll", "AICOST_TOKEN": "secret-token"}
	fake := &fakeMediaClient{video: aicosttest.VideoSummary{TaskID: "task_123", Status: "completed"}}
	if out, err, created := testRun(env, fake); err == nil || out != "" || created != 0 {
		t.Fatalf("poll without task ID: output=%q error=%v constructed=%d", out, err, created)
	}
	env["AICOST_TASK_ID"] = "task_123"
	out, err, created := testRun(env, fake)
	if err != nil || out != "aicost-media-test kind=video-poll status=completed task_present=true\n" || created != 1 || fake.polls != 1 || fake.videos != 0 || fake.images != 0 {
		t.Fatalf("poll: output=%q error=%v constructed=%d counts=%+v", out, err, created, fake)
	}
}

func TestAmbiguousPostNeverRetriesOrEchoesError(t *testing.T) {
	env := map[string]string{"AICOST_PAID_TEST_RUN": "1", "AICOST_TEST_KIND": "video", "AICOST_TOKEN": "secret-token", "AICOST_TEST_MODEL": "explicit-model", "AICOST_TEST_SECONDS": "5", "AICOST_TEST_RESOLUTION": "480p", "AICOST_TEST_ASPECT": "16:9"}
	fake := &fakeMediaClient{err: errors.New("secret-token https://secret.invalid/base64data")}
	out, err, created := testRun(env, fake)
	if err != errProbe || out != "" || created != 1 || fake.videos != 1 || fake.polls != 0 || strings.Contains(err.Error(), "secret") {
		t.Fatalf("ambiguous POST: output=%q error=%v constructed=%d counts=%+v", out, err, created, fake)
	}
}
