package xiaoxiao

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"ai-drama-studio-server/internal/channelmap"
)

func TestConfiguredVideoMappingOnWire(t *testing.T) {
	mapping := channelmap.Config{Version: 1, Request: map[string]string{"model": "engine", "prompt": "input"},
		SubmitPath: "/api/create", TaskPath: "/api/tasks/{id}",
		Submit:   map[string]string{"id": "/result/id", "status": "/result/state"},
		Task:     map[string]string{"id": "/result/id", "status": "/result/state", "video_url": "/result/url"},
		Statuses: map[string]string{"waiting": "queued", "done": "succeeded"}}
	if err := mapping.Validate(); err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := fixtureClient(t, []string{"cdn.fixture.com"}, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Fatal("missing authorization")
		}
		if r.Method == http.MethodPost {
			if r.URL.Path != "/api/create" {
				t.Fatal(r.URL.Path)
			}
			body, _ := io.ReadAll(r.Body)
			var fields map[string]string
			if json.Unmarshal(body, &fields) != nil || fields["engine"] != "test" || fields["input"] != "hello" || fields["model"] != "" {
				t.Fatal("incorrect request mapping")
			}
			return fixtureResponse(202, `{"result":{"id":"task-1","state":"waiting"}}`), nil
		}
		if r.URL.Path != "/api/tasks/task-1" {
			t.Fatal(r.URL.Path)
		}
		return fixtureResponse(200, `{"result":{"id":"task-1","state":"done","url":"https://cdn.fixture.com/video.mp4"}}`), nil
	})
	ctx := channelmap.With(t.Context(), mapping)
	result, err := client.CreateConfiguredVideo(ctx, json.RawMessage(`{"model":"test","prompt":"hello"}`))
	if err != nil || result.TaskID != "task-1" || result.Status != "queued" {
		t.Fatalf("submit: %+v %v", result, err)
	}
	status, err := client.GetConfiguredVideoStatus(ctx, []string{"cdn.fixture.com"}, result.TaskID)
	if err != nil || status.Status != "succeeded" || calls != 2 {
		t.Fatalf("poll: %+v %v calls=%d", status, err, calls)
	}
}
