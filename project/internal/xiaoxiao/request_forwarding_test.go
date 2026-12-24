package xiaoxiao

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
)

func nativeChatImageURI(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestNativeChatForwardsInlineImageAndToolControls(t *testing.T) {
	uri := nativeChatImageURI(t)
	input := `{"model":"gpt-6.2-sol","messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"` + uri + `","detail":"low"}}]}],"stream":false,"store":false,"reasoning_effort":"high","tools":[{"type":"function","function":{"name":"fixture","parameters":{"type":"object"}}}]}`
	calls := 0
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		assertAPIRequest(t, req, http.MethodPost, "/v1/chat/completions", "Bearer fixture-token")
		var body map[string]json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || string(body["store"]) != "false" || string(body["reasoning_effort"]) != `"high"` || !bytes.Contains(body["messages"], []byte(uri)) || !bytes.Contains(body["tools"], []byte(`"fixture"`)) {
			t.Fatalf("native image request changed: %v", err)
		}
		return fixtureResponse(200, `{"object":"chat.completion","model":"gpt-6.2-sol","choices":[{"index":0,"message":{"role":"assistant","content":"red"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":1,"total_tokens":9}}`), nil
	})
	var output []byte
	result, err := c.Native(t.Context(), []byte(input), false, false, func(frame []byte) error { output = bytes.Clone(frame); return nil })
	if err != nil || calls != 1 || !result.Complete || !bytes.Contains(output, []byte(`"red"`)) {
		t.Fatalf("valid image request failed: result=%+v calls=%d err=%v", result, calls, err)
	}
	for _, replace := range []string{
		strings.Replace(input, uri, "https://example.invalid/image.png", 1),
		strings.Replace(input, uri, "data:image/jpeg;base64,"+strings.TrimPrefix(uri, "data:image/png;base64,"), 1),
		strings.Replace(input, uri, "data:image/png;base64,"+base64.StdEncoding.EncodeToString([]byte{137, 80, 78, 71, 13, 10, 26, 10}), 1),
		strings.Replace(input, `"detail":"low"`, `"detail":{"url":"https://example.invalid"}`, 1),
	} {
		if _, err := c.Native(t.Context(), []byte(replace), false, false, func([]byte) error { return nil }); !errors.Is(err, textstream.ErrRequest) || calls != 1 {
			t.Fatalf("unsafe image reached upstream: calls=%d err=%v", calls, err)
		}
	}
}

func TestChatOptionalControlsAndRestrictedFields(t *testing.T) {
	const minimal = `{"model":"glm-5.3-flash","messages":[{"role":"user","content":"fixture"}],"stream":false`
	var want string
	calls := 0
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		assertAPIRequest(t, req, http.MethodPost, "/v1/chat/completions", "Bearer fixture-token")
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != want {
			t.Fatalf("approved controls did not reach the wire: %s (%v)", body, err)
		}
		return fixtureResponse(200, chatOutput), nil
	})
	emit := func([]byte) error { return nil }
	accepted := []string{"", `,"temperature":1.25,"n":1,"max_completion_tokens":128`, `,"temperature":0,"max_tokens":4096`,
		`,"top_p":0.9,"reasoning_effort":"high","tools":[],"store":false,"future_option":{"example":true}`}
	for _, fields := range accepted {
		want = minimal + fields + "}"
		if _, err := c.Native(t.Context(), []byte(want), false, false, emit); err != nil {
			t.Fatalf("accepted request %s: %v", fields, err)
		}
	}
	for _, fields := range []string{
		`,"temperature":2.1`, `,"temperature":null`, `,"store":true`,
		`,"max_tokens":4097`, `,"max_tokens":128,"max_completion_tokens":128`, `,"n":2`, `,"api_key":"caller"`,
		`,"base_url":"https://outside.example.com"`, `,"service_tier":"priority"`,
	} {
		if _, err := c.Native(t.Context(), []byte(minimal+fields+"}"), false, false, emit); !errors.Is(err, textstream.ErrRequest) || calls != len(accepted) {
			t.Fatalf("unsupported controls %s: calls=%d err=%v", fields, calls, err)
		}
	}
}

func TestVideoForwardsOrdinaryExtensionsButRejectsAmbiguity(t *testing.T) {
	const base = `{"model":"h3-video","prompt":"fixture","seconds":8`
	calls := 0
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		assertAPIRequest(t, req, http.MethodPost, "/v1/videos", "Bearer fixture-token")
		var fields map[string]json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&fields); err != nil || len(fields) != 7 || string(fields["aspect_ratio"]) != `"9:16"` || string(fields["resolution"]) != `"480p"` || string(fields["seconds"]) != "8" ||
			string(fields["seed"]) != "123" || string(fields["vendor_config"]) != `{"styles":["ink",null],"strength":0.5}` {
			t.Fatalf("approved controls did not reach the wire: %q (%v)", fields, err)
		}
		return fixtureResponse(202, `{"id":"video_fixture","status":"queued"}`), nil
	})
	if _, err := c.CreateVideoTracked(t.Context(), json.RawMessage(base+`,"aspect_ratio":"9:16","seed":123,"vendor_config":{"styles":["ink",null],"strength":0.5}}`)); err != nil || calls != 1 {
		t.Fatalf("expected approved portrait video to dispatch: calls=%d err=%v", calls, err)
	}
	for _, fields := range []string{
		`,"audio":false`, `,"quality":"high"`, `,"count":1`, `,"n":2`,
		`,"duration":8`, `,"seconds":9`, `,"resolution":"480p","RESOLUTION":"480p"`,
		`,"size":"720p"`, `,"reference_images":["https://outside.example.com/sample.jpg"]`,
		`,"webhook_url":"https://outside.example.com"`, `,"api_key":"caller"`, `,"model":"other"`,
		`,"vendor_config":{"fileId":"other"}`, `,"vendor_config":{"BatchSize":8}`, `,"vendor_config":{"hint":"https://outside.example.com"}`,
	} {
		if _, err := c.CreateVideoTracked(t.Context(), json.RawMessage(base+fields+"}")); !errors.Is(err, upstreammedia.ErrVideoInput) || calls != 1 {
			t.Fatalf("unsupported controls %s: calls=%d err=%v", fields, calls, err)
		}
	}
}
