package xiaoxiao

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestNativeMediaForwardsUncataloguedOptions(t *testing.T) {
	for _, tc := range []struct {
		path, body, response string
		video                bool
	}{
		{"/v1/videos", `{"model":"happywan-seconds","prompt":"move","seconds":4,"aspect_ratio":"17:9","vendor":{"x":1}}`, `{"id":"fixture-task","status":"queued"}`, true},
		{"/v1/images/generations", `{"model":"fixture-model","prompt":"draw","size":"future","quality":"custom","n":2}`, `{"data":[{"url":"https://api.xiaoxiao.lat/result.png"}]}`, false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			calls := 0
			client := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
				calls++
				body, err := io.ReadAll(req.Body)
				if err != nil || req.URL.Path != tc.path || string(body) != tc.body {
					t.Fatalf("unexpected request path=%s body=%s err=%v", req.URL.Path, body, err)
				}
				return fixtureResponse(200, tc.response), nil
			})
			var err error
			if tc.video {
				_, err = client.SubmitNativeVideo(t.Context(), []byte(tc.body))
			} else {
				_, err = client.SubmitNativeImage(t.Context(), []byte(tc.body), nil)
			}
			if err != nil || calls != 1 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestNativeChatMultipleChoices(t *testing.T) {
	output := `{"object":"chat.completion","model":"fixture-model","choices":[{"index":0,"message":{"role":"assistant","content":"a"},"finish_reason":"stop"},{"index":1,"message":{"role":"assistant","content":"b"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`
	client := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		return fixtureResponse(200, output), nil
	})
	input := `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"stream":false,"n":2}`
	var received string
	result, err := client.Native(t.Context(), []byte(input), false, false, func(b []byte) error { received = string(b); return nil })
	if err != nil || !result.Complete || !strings.Contains(received, `"content":"b"`) {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestNativeChatMultipleStreamingChoices(t *testing.T) {
	const chunk = "data: {\"object\":\"chat.completion.chunk\",\"model\":\"fixture-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"a\"},\"finish_reason\":\"stop\"},{\"index\":1,\"delta\":{\"content\":\"b\"},\"finish_reason\":\"stop\"}]}\n\n"
	client := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		r := fixtureResponse(200, chunk+probeChatDone)
		r.Header.Set("Content-Type", "text/event-stream")
		return r, nil
	})
	input := `{"model":"fixture-model","messages":[{"role":"user","content":"hi"}],"stream":true,"n":2}`
	var received strings.Builder
	result, err := client.Native(t.Context(), []byte(input), false, true, func(b []byte) error { received.Write(b); return nil })
	if err != nil || !result.Complete || !strings.Contains(received.String(), `"content":"b"`) {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}
