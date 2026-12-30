package xiaoxiao

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestVerifiedGenerationPrefersBase64WithSameResponseURLFallback(t *testing.T) {
	var payload bytes.Buffer
	if err := png.Encode(&payload, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	const source = "https://api.xiaoxiao.lat/result.png"
	for _, native := range []bool{false, true} {
		for _, inline := range []bool{false, true} {
			calls := 0
			c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
				calls++
				var fields map[string]json.RawMessage
				if req.Method != "POST" || req.URL.Path != imageGenerationPath || json.NewDecoder(req.Body).Decode(&fields) != nil || stringField(fields["response_format"]) != "b64_json" {
					t.Fatal("expected a single Base64 generation request")
				}
				if inline {
					return fixtureResponse(200, `{"data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(payload.Bytes())+`"}]}`), nil
				}
				return fixtureResponse(200, `{"data":[{"url":"`+source+`"}]}`), nil
			})
			body := json.RawMessage(`{"model":"gpt-image-2","prompt":"draw","n":1,"size":"1024x1024"}`)
			if native {
				got, err := c.SubmitNativeImage(t.Context(), body, nil)
				if err != nil || calls != 1 || inline && !bytes.Equal(got.ImageBytes(), payload.Bytes()) || !inline && got.ResultReference() != source {
					t.Fatalf("native=%v inline=%v calls=%d err=%v", native, inline, calls, err)
				}
			} else {
				got, err := c.CreateImage(t.Context(), body)
				if err != nil || calls != 1 || inline && !bytes.Equal(got.ImageBytes(), payload.Bytes()) || !inline && got.ResultReference() != source {
					t.Fatalf("native=%v inline=%v calls=%d err=%v", native, inline, calls, err)
				}
			}
		}
	}
}

func TestBase64PreferencePreservesExplicitFormat(t *testing.T) {
	for _, body := range []string{
		`{"model":"gpt-image-2","size":"2048x2048","n":1}`,
		`{"model":"gpt-image-2","size":"1024x1024","n":2}`,
		`{"model":"gpt-image-2.5","size":"1024x1024","n":1}`,
	} {
		fields := probeFields([]byte(body))
		if fields == nil || !preferInlineGeneration(fields) || stringField(fields["response_format"]) != "b64_json" {
			t.Fatal("missing default Base64 format")
		}
	}
	fields := probeFields([]byte(`{"model":"fixture","response_format":"url"}`))
	if preferInlineGeneration(fields) || stringField(fields["response_format"]) != "url" {
		t.Fatal("changed explicit format")
	}
}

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
				expected := tc.body
				if !tc.video {
					var fields map[string]json.RawMessage
					_ = json.Unmarshal([]byte(tc.body), &fields)
					fields["response_format"] = json.RawMessage(`"b64_json"`)
					encoded, _ := json.Marshal(fields)
					expected = string(encoded)
				}
				if err != nil || req.URL.Path != tc.path || string(body) != expected {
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
