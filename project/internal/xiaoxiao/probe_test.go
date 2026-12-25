package xiaoxiao

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
)

const probeChatInput = `{"model":"Official/Fixture","messages":[{"role":"user","content":"fixture"}],"temperature":0.7,"stream_options":{"include_usage":true}}`
const probeChatChunk = "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\r\n\r\n"
const probeChatDone = "data: [DONE]\n\n"

func TestProbeChatOfficialModesWithoutUsage(t *testing.T) {
	const jsonReply = `{"model":"upstream-alias","request_id":"json-fixture","choices":[{"message":{"content":"ok"}}]}`
	for _, stream := range []bool{false, true} {
		calls := 0
		c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
			calls++
			if stream {
				if req.Method != http.MethodPost || req.URL.String() != BaseURL+probeChatPath || req.GetBody != nil || req.Header.Get("Authorization") != "Bearer fixture-token" || req.Header.Get("Accept") != "text/event-stream" || req.Header.Get("Content-Type") != "application/json" {
					t.Fatal("unexpected SSE wire request")
				}
			} else {
				assertAPIRequest(t, req, http.MethodPost, probeChatPath, "Bearer fixture-token")
			}
			var fields map[string]json.RawMessage
			var gotStream bool
			if json.NewDecoder(req.Body).Decode(&fields) != nil || json.Unmarshal(fields["stream"], &gotStream) != nil || gotStream != stream || stringField(fields["model"]) != "Official/Fixture" || string(fields["temperature"]) != "0.7" {
				t.Fatal("diagnostic request fields were not preserved")
			}
			if (fields["stream_options"] != nil) != stream {
				t.Fatal("stream_options should only be sent with streaming enabled")
			}
			if stream {
				resp := fixtureResponse(http.StatusOK, probeChatChunk+probeChatDone+": heartbeat\r\n\r\n")
				resp.Header.Set("Content-Type", "text/event-stream; charset=utf-8")
				resp.Header.Set("X-Request-Id", "sse-fixture")
				return resp, nil
			}
			return fixtureResponse(http.StatusOK, jsonReply), nil
		})
		var emitted bytes.Buffer
		result, err := c.ProbeChat(t.Context(), json.RawMessage(probeChatInput), stream, func(frame []byte) error { _, e := emitted.Write(frame); return e })
		if err != nil || calls != 1 || !result.Complete || result.Usage != nil {
			t.Fatalf("unexpected probe result %#v: %v", result, err)
		}
		if stream && (result.Frames != 2 || result.RequestID != "sse-fixture" || emitted.String() != probeChatChunk+probeChatDone) {
			t.Fatal("SSE frames or request ID changed")
		}
		if !stream && (result.Frames != 1 || result.RequestID != "json-fixture" || emitted.String() != jsonReply) {
			t.Fatal("JSON response or request ID changed")
		}
	}
}

func TestProbeChatRejectsBadStreamsAndSanitizesStatus(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		stream     bool
		status     int
		want       error
	}{
		{"truncated", probeChatChunk, true, 200, textstream.ErrResponse},
		{"oversized", strings.Repeat("x", maxProbeSSEFrame) + "\n", true, 200, textstream.ErrResponse},
		{"after done", probeChatChunk + probeChatDone + probeChatChunk, true, 200, textstream.ErrResponse},
		{"error event", probeChatChunk + "event: error\ndata: {\"error\":\"private-body\"}\n\n", true, 200, textstream.ErrResponse},
		{"duplicate fields", `data: {"choices":[],"Choices":[]}` + "\n\n", true, 200, textstream.ErrResponse},
		{"stream status", "private-body", true, 307, textstream.ErrStatus},
		{"JSON status", "private-body", false, 429, textstream.ErrStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
				calls++
				resp := fixtureResponse(tc.status, tc.body)
				resp.Header.Set("Content-Type", "text/event-stream")
				resp.Header.Set("X-Request-Id", "response-request")
				resp.Header.Set("Location", "https://outside.fixture.com/private")
				return resp, nil
			})
			result, err := c.ProbeChat(t.Context(), json.RawMessage(probeChatInput), tc.stream, func([]byte) error { return nil })
			if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") || result.Complete || result.RequestID != "response-request" || calls != 1 || tc.status != 200 && result.HTTPStatus != tc.status {
				t.Fatalf("unexpected probe result %#v: %v, calls=%d", result, err, calls)
			}
		})
	}
}

func TestProductionChatReportsIncompleteStreamStage(t *testing.T) {
	c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
		resp := fixtureResponse(200, probeChatChunk)
		resp.Header.Set("Content-Type", "text/event-stream")
		return resp, nil
	})
	result, err := c.readChatSSE(t.Context(), []byte(probeChatInput), "", func([]byte) error { return nil })
	if !errors.Is(err, textstream.ErrResponse) || result.Diagnostic != "stream_incomplete" || result.Frames == 0 {
		t.Fatalf("missing stream diagnostics: %+v, %v", result, err)
	}
}

func TestProbeChatStreamingUsageAndDeliveryFailure(t *testing.T) {
	const usage = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}\n\n"
	const reordered = "data: {\"choices\":[],\"usage\":{\"total_tokens\":7,\"completion_tokens\":2,\"prompt_tokens\":5}}\n\n"
	const conflicting = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":6,\"completion_tokens\":2,\"total_tokens\":8}}\n\n"
	const cacheChanged = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7,\"prompt_tokens_details\":{\"cached_tokens\":1}}}\n\n"
	const invalid = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5}}\n\n"
	for _, tc := range []struct {
		frames     string
		wantTokens int64
	}{
		{probeChatChunk + usage + probeChatDone, 7},
		{probeChatChunk + usage + usage + probeChatDone, 7},
		{probeChatChunk + usage + reordered + probeChatDone, 7},
		{probeChatChunk + usage + conflicting + usage + probeChatDone, 0},
		{probeChatChunk + usage + cacheChanged + probeChatDone, 0},
		{probeChatChunk + invalid + usage + probeChatDone, 0},
	} {
		c := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
			resp := fixtureResponse(200, tc.frames)
			resp.Header.Set("Content-Type", "text/event-stream")
			return resp, nil
		})
		result, err := c.ProbeChat(t.Context(), json.RawMessage(probeChatInput), true, func([]byte) error { return nil })
		var tokens int64
		if result.Usage != nil {
			tokens = result.Usage.TotalTokens
		}
		if err != nil || !result.Complete || tokens != tc.wantTokens {
			t.Fatalf("unexpected usage result %#v: %v", result, err)
		}
		result, err = c.ProbeChat(t.Context(), json.RawMessage(probeChatInput), true, func([]byte) error { return errors.New("private downstream error") })
		if !errors.Is(err, textstream.ErrDelivery) || result.Complete || result.Usage != nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected delivery result %#v: %v", result, err)
		}
	}
}

func TestProbeImageUsesOfficialJSONAndOrderedMultipart(t *testing.T) {
	const raw = `{"model":"gpt-image-2","prompt":"reference edit","size":"auto","quality":"high","n":2}`
	const generationRaw = `{"model":"gpt-image-2","prompt":"reference edit","size":"auto","n":2}`
	first, _ := editFixture(t)
	var second bytes.Buffer
	if err := png.Encode(&second, image.NewRGBA(image.Rect(0, 0, 10, 10))); err != nil {
		t.Fatal(err)
	}
	const url = "https://cdn.fixture.com/out.png?private=fixture"
	calls := 0
	c := fixtureClient(t, []string{"cdn.fixture.com"}, func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			assertAPIRequest(t, req, http.MethodPost, imageGenerationPath, "Bearer fixture-token")
			if got, err := io.ReadAll(req.Body); err != nil || string(got) != generationRaw {
				t.Fatal("image JSON changed")
			}
			return fixtureResponse(200, `{"data":[{"b64_json":"`+base64.StdEncoding.EncodeToString(first)+`"},{"b64_json":"`+base64.StdEncoding.EncodeToString(second.Bytes())+`"}]}`), nil
		}
		typ, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil || req.Method != http.MethodPost || req.URL.String() != BaseURL+imageEditPath || req.GetBody != nil || req.Header.Get("Authorization") != "Bearer fixture-token" || typ != "multipart/form-data" {
			t.Fatal("unexpected image edit request")
		}
		reader := multipart.NewReader(req.Body, params["boundary"])
		for _, want := range [][]byte{first, second.Bytes()} {
			part, err := reader.NextPart()
			if err != nil || part.FormName() != "image[]" || part.FileName() != "reference.png" || part.Header.Get("Content-Type") != "image/png" {
				t.Fatal("invalid reference part", err)
			}
			got, err := io.ReadAll(part)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatal("reference data or order changed")
			}
		}
		want := map[string]string{"model": "gpt-image-2", "prompt": "reference edit", "size": "auto", "quality": "high", "n": "2"}
		for part, err := reader.NextPart(); err != io.EOF; part, err = reader.NextPart() {
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(part)
			expected, ok := want[part.FormName()]
			if !ok || err != nil || string(got) != expected {
				t.Fatal("unexpected form field")
			}
			delete(want, part.FormName())
		}
		if len(want) != 0 {
			t.Fatal("form fields omitted")
		}
		return fixtureResponse(200, `{"request_id":"image-request","data":[{"url":"`+url+`"}]}`), nil
	})
	gen, err := c.ProbeImage(t.Context(), json.RawMessage(generationRaw), nil)
	if err != nil || gen.Status != "completed" || !bytes.Equal(gen.ImageBytes(), first) {
		t.Fatal("invalid inline image result", err)
	}
	refs := []upstreammedia.ImageEditReference{{Data: first, Extension: "png"}, {Data: second.Bytes(), Extension: "png"}}
	edit, err := c.ProbeImage(t.Context(), json.RawMessage(raw), refs)
	if err != nil || calls != 2 || edit.Status != "completed" || edit.ResultReference() != url || edit.RequestID != "image-request" {
		t.Fatal("invalid edit result", err)
	}
	refs[1].Extension = "jpeg"
	if _, err := c.ProbeImage(t.Context(), json.RawMessage(raw), refs); !errors.Is(err, upstreammedia.ErrImageInput) || calls != 2 {
		t.Fatal("invalid reference reached network")
	}
}

func TestProbeVideoUsesExactModelOriginalIDAndProtectedContent(t *testing.T) {
	const raw = `{ "model":"sora-variant-exact", "prompt":"fixture", "seconds":"8", "size":"1280x720" }`
	const id = "video_fixture-original"
	const url = "https://cdn.fixture.com/out.mp4?signature=private"
	const complete = `{"id":"` + id + `","status":"completed","seconds":"8","video_url":"` + url + `"}`
	poll := complete
	posts, polls, downloads := 0, 0, 0
	c := fixtureClient(t, []string{"cdn.fixture.com"}, func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			posts++
			assertAPIRequest(t, req, http.MethodPost, probeVideoPath, "Bearer fixture-token")
			if got, err := io.ReadAll(req.Body); err != nil || string(got) != raw {
				t.Fatal("video model JSON changed")
			}
			return fixtureResponse(202, `{"id":"`+id+`","status":"queued","request_id":"video-submit"}`), nil
		}
		polls++
		assertAPIRequest(t, req, http.MethodGet, probeVideoPath+"/"+id, "Bearer fixture-token")
		return fixtureResponse(200, poll), nil
	})
	box := func(name string, data []byte) []byte {
		b := make([]byte, 8+len(data))
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:8], name)
		copy(b[8:], data)
		return b
	}
	mp4 := bytes.Join([][]byte{
		box("ftyp", []byte("isom\x00\x00\x00\x00isom")),
		box("moov", box("mvhd", []byte{0, 0, 0, 0})),
		box("mdat", []byte{1, 2, 3, 4}),
	}, nil)
	c.fetchMedia = func(_ context.Context, _ string, endpoint media.Endpoint, given string, hosts []string) ([]byte, string, error) {
		downloads++
		if endpoint != media.VideoGeneration || given != url {
			t.Fatal("unsafe separate download handoff")
		}
		return mp4, "video/mp4", nil
	}
	result, err := c.ProbeVideo(t.Context(), json.RawMessage(raw))
	if err != nil || result.Status != "queued" || result.TaskID != id || result.RequestID != "video-submit" || posts != 1 {
		t.Fatalf("invalid submission: %+v %v", result, err)
	}
	status, err := c.ProbeVideoStatus(t.Context(), result.TaskID)
	if err != nil || status.TaskID != id || status.Status != "succeeded" || status.DurationSeconds != 8 || status.Width != 0 || downloads != 0 {
		t.Fatalf("invalid status: %+v %v", status, err)
	}
	poll = strings.Replace(complete, "completed", "succeeded", 1)
	content, err := c.ProbeVideoContent(t.Context(), result.TaskID)
	if err != nil || !bytes.Equal(content, mp4) || posts != 1 || polls != 2 || downloads != 1 {
		t.Fatal("invalid video download", err)
	}
	for _, invalid := range []string{strings.Replace(complete, id, "wrong", 1)} {
		poll = invalid
		if _, err := c.ProbeVideoContent(t.Context(), result.TaskID); !errors.Is(err, ErrResponse) || downloads != 1 {
			t.Fatal("invalid video receipt led to download")
		}
	}
	previous := polls
	if _, err := c.ProbeVideoStatus(t.Context(), id+"/content"); !errors.Is(err, upstreammedia.ErrVideoInput) || polls != previous {
		t.Fatal("unsafe video ID reached network")
	}
}

func TestProbeMediaStatusDoesNotExposeBodyOrRetry(t *testing.T) {
	data, _ := editFixture(t)
	calls := 0
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.GetBody != nil || req.Header.Get("Idempotency-Key") != "" {
			t.Fatal("paid request was replayable")
		}
		resp := fixtureResponse(307, `{"error":"private-body"}`)
		resp.Header.Set("X-Request-Id", "media-request")
		resp.Header.Set("Location", "https://outside.fixture.com/private")
		return resp, nil
	})
	imageResult, imageErr := c.ProbeImage(t.Context(), json.RawMessage(`{"model":"image-variant","prompt":"fixture"}`), []upstreammedia.ImageEditReference{{Data: data, Extension: "png"}})
	videoResult, videoErr := c.ProbeVideo(t.Context(), json.RawMessage(`{"model":"video-variant","prompt":"fixture","seconds":4}`))
	if imageResult.RequestID != "media-request" || videoResult.RequestID != "media-request" || calls != 2 {
		t.Fatalf("lost receipt or retried paid request: calls=%d", calls)
	}
	for _, err := range []error{imageErr, videoErr} {
		var status upstreammedia.HTTPStatusError
		if !errors.As(err, &status) || status != 307 || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected media status: %v", err)
		}
	}
}
