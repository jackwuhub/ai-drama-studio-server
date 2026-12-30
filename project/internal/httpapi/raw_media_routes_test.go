package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/gin-gonic/gin"
)

const testRawMediaJob = "be3ad16c-7720-40dc-833d-11d8c1f8d934"

type rawMediaRoutesFake struct {
	submission []generation.RawMediaRequest
	queries    int
}

func (*rawMediaRoutesFake) MediaURL(_ context.Context, user, key, id string) (string, error) {
	if user != "owner-user" || key != "owner-key" || id != testRawMediaJob {
		return "", jobs.ErrNotFound
	}
	return "https://assets.example.com/result", nil
}

func (f *rawMediaRoutesFake) SubmitRawMedia(_ context.Context, r generation.RawMediaRequest) (generation.SubmitResult, error) {
	f.submission = append(f.submission, r)
	return generation.SubmitResult{JobID: testRawMediaJob, Status: "running"}, nil
}

func (f *rawMediaRoutesFake) ReadRawMedia(_ context.Context, user, key, id string, protocol generation.RawMediaProtocol) (generation.SubmitResult, error) {
	f.queries++
	if user != "owner-user" || key != "owner-key" || id != testRawMediaJob || protocol != generation.RawVideo {
		return generation.SubmitResult{}, jobs.ErrNotFound
	}
	return generation.SubmitResult{JobID: id, Status: "succeeded", Output: []byte(`{"download_available":true}`)}, nil
}

func (*rawMediaRoutesFake) RawMediaContent(_ context.Context, user, key, id string, protocol generation.RawMediaProtocol) ([]byte, string, error) {
	if user != "owner-user" || key != "owner-key" || id != testRawMediaJob || protocol != generation.RawVideo {
		return nil, "", jobs.ErrNotFound
	}
	return []byte("test video bytes"), "video/mp4", nil
}

func TestRawMediaStatusPublishesVerifiedResultBeforeSettlement(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+testRawMediaJob, nil)
	result := generation.SubmitResult{JobID: testRawMediaJob, Status: "settlement_pending", Output: []byte(`{"download_available":true}`)}
	writeRawMedia(c, &rawMediaRoutesFake{}, "owner-user", "owner-key", generation.RawVideo, result, nil, "")
	var body struct {
		Status   string `json:"status"`
		Progress int    `json:"progress"`
		URL      string `json:"result_url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK ||
		body.Status != "completed" || body.Progress != 100 || body.URL != "https://assets.example.com/result" {
		t.Fatalf("verified video blocked by billing: %d %s", w.Code, w.Body.String())
	}
}

func TestVideoDoesNotReportCompletionBeforeDelivery(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	writeRawMedia(c, &rawMediaRoutesFake{}, "owner-user", "owner-key", generation.RawVideo,
		generation.SubmitResult{JobID: testRawMediaJob, Status: "succeeded", Output: []byte(`{"download_available":false}`)}, nil, "")
	var body struct {
		Status string `json:"status"`
		URL    string `json:"result_url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Status != "in_progress" || body.URL != "" {
		t.Fatalf("premature completion: %d %s", w.Code, w.Body.String())
	}
}

func TestRawImageDefaultsToAuthenticatedContentURL(t *testing.T) {
	for _, protocol := range []generation.RawMediaProtocol{generation.RawImageGeneration, generation.RawImageEdit} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		result := generation.SubmitResult{JobID: testRawMediaJob, Status: "settlement_pending", Output: []byte(`{"download_available":true}`)}
		writeRawMedia(c, &rawMediaRoutesFake{}, "owner-user", "owner-key", protocol, result, nil, "")
		want := `"url":"https://assets.example.com/result"`
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), `"b64_json"`) {
			t.Fatalf("%s did not default to the platform result URL: %d %s", protocol, w.Code, w.Body.String())
		}
	}
}

func TestRawImageReturnsUpstreamURL(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	result := generation.SubmitResult{
		JobID: testRawMediaJob, Status: "succeeded",
		Output:    []byte(`{"download_available":true}`),
		ImageURLs: []string{"https://images.example/result.png"},
	}
	writeRawMedia(c, &rawMediaRoutesFake{}, "owner-user", "owner-key", generation.RawImageGeneration, result, nil, "url")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"url":"https://images.example/result.png"`) {
		t.Fatalf("upstream image URL not returned: %d %s", w.Code, w.Body.String())
	}
}

func TestRawImageReturnsDirectURLWhenBase64Unavailable(t *testing.T) {
	for _, protocol := range []generation.RawMediaProtocol{generation.RawImageGeneration, generation.RawImageEdit} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/image", nil)
		result := generation.SubmitResult{
			JobID: testRawMediaJob, Status: "succeeded",
			Output:    []byte(`{"download_available":true}`),
			ImageURLs: []string{"https://xiaoxiao.lat/dl/image"}, DirectImageURLs: true,
		}
		writeRawMedia(c, &rawMediaRoutesFake{}, "owner-user", "owner-key", protocol, result, nil, "b64_json")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"url":"https://xiaoxiao.lat/dl/image"`) {
			t.Fatalf("%s: %d %s", protocol, w.Code, w.Body.String())
		}
	}
}

func TestRawImageInlineOnlyIsDeliveredOnPOST(t *testing.T) {
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	res := generation.SubmitResult{JobID: testRawMediaJob, Status: "running", InlineImage: pixels.Bytes()}
	for _, tc := range []struct {
		method   string
		protocol generation.RawMediaProtocol
		field    string
	}{
		{http.MethodPost, generation.RawImageGeneration, "b64_json"},
		{http.MethodPost, generation.RawImageEdit, "b64_json"},
		{http.MethodPost, generation.RawGeminiImage, "inlineData"},
		{http.MethodGet, generation.RawImageGeneration, ""},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(tc.method, "/image", nil)
		writeRawMedia(c, &rawMediaRoutesFake{}, "owner-user", "owner-key", tc.protocol, res, nil, "url")
		body := w.Body.String()
		encoded := base64.StdEncoding.EncodeToString(pixels.Bytes())
		if w.Code != http.StatusOK || strings.Contains(body, "/content") || strings.Contains(body, encoded) != (tc.field != "") {
			t.Fatalf("%s %s: %d %s", tc.method, tc.protocol, w.Code, body)
		}
		if tc.field != "" && (!strings.Contains(body, `"`+tc.field+`"`) || w.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("missing immediate image result: %s", body)
		}
	}
}

func TestRawImageParserLeavesSlotSizeToSavedConfiguration(t *testing.T) {
	router := gin.New()
	service := &rawMediaRoutesFake{}
	RegisterKeyRawMediaRoutes(router.Group("/v1", func(c *gin.Context) {
		c.Set(generationKeyContext, apikey.Key{UserID: "owner-user", ID: "owner-key"})
	}), service)
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	part, err := w.CreateFormFile("image", "test.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(bytes.Repeat([]byte("x"), 800<<10)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := readRawImageEdit(bytes.NewReader(form.Bytes()), w.Boundary()); err != nil {
		t.Fatalf("multipart parser still rejects a file above the old 764 KiB limit: %v", err)
	}
	for _, tc := range []struct {
		path, contentType, body, message string
		length                           int64
	}{
		{"/v1/images/edits", w.FormDataContentType(), form.String(), upstreammedia.ImageRequestTooLargeMessage, requestlimit.GenerationBytes + 1},
		{"/v1/images/generations", "application/json", "{}", upstreammedia.ImageRequestTooLargeMessage, requestlimit.GenerationBytes + 1},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.ContentLength = tc.length
		req.Header.Set("Content-Type", tc.contentType)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		var payload map[string]map[string]string
		if response.Code != 413 || json.Unmarshal(response.Body.Bytes(), &payload) != nil || len(payload) != 1 ||
			len(payload["error"]) != 1 || payload["error"]["message"] != tc.message || len(service.submission) != 0 {
			t.Fatalf("%s: status=%d body=%s submissions=%d", tc.path, response.Code, response.Body, len(service.submission))
		}
	}
}

func TestRawMediaPassesJSONLargerThanOneMiB(t *testing.T) {
	for _, path := range []string{"/v1/images/generations", "/v1/videos"} {
		t.Run(path, func(t *testing.T) {
			service := &rawMediaRoutesFake{}
			body := `{"model":"model","prompt":"` + strings.Repeat("x", (1<<20)+8) + `"}`
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			resp := httptest.NewRecorder()
			rawVideoTestRouter(service).ServeHTTP(resp, req)
			if len(service.submission) != 1 || len(service.submission[0].Body) != len(body) {
				t.Fatalf("large request did not reach generation: %d %s", resp.Code, resp.Body)
			}
		})
	}
}

func TestRawMediaRoutesActorWireIdempotencyAndFixedPaths(t *testing.T) {
	router := gin.New()
	service := &rawMediaRoutesFake{}
	keyMiddleware := func(c *gin.Context) {
		if key := c.GetHeader("X-Test-Key"); key != "" {
			c.Set(generationKeyContext, apikey.Key{UserID: "owner-user", ID: key})
		}
	}
	RegisterKeyRawMediaRoutes(router.Group("/v1", keyMiddleware), service)
	RegisterKeyRawGeminiImageRoute(router.Group("/v1beta", keyMiddleware), service)

	call := func(method, path, key, contentType, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Test-Key", key)
		req.Header.Set("Prefer", "respond-async")
		req.Header.Set("Content-Type", contentType)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	const video = `{"model":"model","prompt":"motion","seconds":5,"images":["https://example.com/signed.png?q=secret"]}`
	if w := call("POST", "/v1/videos", "", "application/json", video, nil); w.Code != 401 || len(service.submission) != 0 {
		t.Fatalf("anonymous submission: %d %s", w.Code, w.Body)
	}
	if w := call("POST", "/v1/videos", "owner-key", "application/json", video, nil); w.Code != 202 || !strings.HasPrefix(w.Header().Get("Idempotency-Key"), "media_") || !strings.Contains(w.Body.String(), testRawMediaJob) || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("video response: %d %s", w.Code, w.Body)
	}
	if len(service.submission) != 1 || service.submission[0].KeyID != "owner-key" || string(service.submission[0].Body) != video {
		t.Fatalf("video staged wrong input: %#v", service.submission)
	}
	if w := call("POST", "/v1/videos", "owner-key", "multipart/form-data; boundary=test", "", nil); w.Code != 422 || len(service.submission) != 1 {
		t.Fatalf("empty multipart body: %d %s", w.Code, w.Body)
	}
	if w := call("POST", "/v1/images/generations", "owner-key", "multipart/form-data; boundary=test", "", nil); w.Code != 415 || len(service.submission) != 1 || !strings.Contains(w.Body.String(), "/v1/images/edits") {
		t.Fatalf("unexpected multipart protocol support: %d %s", w.Code, w.Body)
	}
	if w := call("POST", "/v1beta/models/model:streamGenerateContent", "owner-key", "application/json", `{}`, nil); w.Code != 404 {
		t.Fatalf("unverified Gemini method: %d %s", w.Code, w.Body)
	}
	if w := call("POST", "/v1beta/models/model:generateContent", "owner-key", "application/json", `{}`, map[string]string{"Idempotency-Key": "same"}); w.Code != 202 || w.Header().Get("Idempotency-Key") != "same" || service.submission[1].ModelID != "model" {
		t.Fatalf("native Gemini routing: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/v1/videos/" + testRawMediaJob, "/v1/images/generations/" + testRawMediaJob, "/v1/media/" + testRawMediaJob + "/url", "/v1/videos/" + testRawMediaJob + "/content"} {
		if w := call("GET", path, "owner-key", "", "", nil); w.Code != 404 {
			t.Fatalf("removed route %s: %d %s", path, w.Code, w.Body)
		}
	}
	if service.queries != 0 {
		t.Fatalf("removed routes reached service: %d", service.queries)
	}
}

func TestRawMediaMultipartUsesOneFileNoSilentLoss(t *testing.T) {
	for _, dup := range []bool{false, true} {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		part, err := w.CreateFormFile("image[]", "client-filename.png")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte("PNG data"))
		_ = w.WriteField("model", "model")
		_ = w.WriteField("n", "1")
		if dup {
			part, _ = w.CreateFormFile("image", "second.png")
			_, _ = part.Write([]byte("PNG data"))
		}
		_ = w.Close()
		raw, err := readRawImageEdit(&body, w.Boundary())
		if dup && err == nil || !dup && (err != nil || string(raw) != `{"image":"UE5HIGRhdGE=","model":"model","n":1}`) {
			t.Fatalf("dup=%v result %q, %v", dup, raw, err)
		}
	}
}

func TestRawImageMultipartPreservesAllReferencesInOrder(t *testing.T) {
	for _, count := range []int{2, requestlimit.ImageEditReferences + 1} {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		writeVideoTestField(t, w, "model", "image-model")
		writeVideoTestField(t, w, "n", "1")
		writeVideoTestField(t, w, "output_format", "jpeg")
		var expected []string
		for i := 0; i < count; i++ {
			data := strings.Repeat("image fixture", i+1)
			writeVideoTestFile(t, w, "image[]", "fixture.png", "image/png", data)
			expected = append(expected, base64.StdEncoding.EncodeToString([]byte(data)))
		}
		closeVideoTestForm(t, w)
		raw, err := readRawImageEdit(&body, w.Boundary())
		if count > requestlimit.ImageEditReferences {
			if err == nil {
				t.Fatal("oversized image count accepted")
			}
			continue
		}
		var fields struct {
			Images []string `json:"images"`
			N      int      `json:"n"`
			Format string   `json:"output_format"`
		}
		if err != nil || json.Unmarshal(raw, &fields) != nil || len(fields.Images) != count || fields.N != 1 || fields.Format != "jpeg" {
			t.Fatalf("missing or mistyped image fields: %s (%v)", raw, err)
		}
		for i, image := range fields.Images {
			if image != expected[i] {
				t.Fatalf("fixture %d out of order", i)
			}
		}
	}
}

func TestRawVideoMultipartCarriesCanonicalFieldsAndPrivateFiles(t *testing.T) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	writeVideoTestField(t, w, "model", "model")
	writeVideoTestField(t, w, "prompt", "make this move")
	writeVideoTestField(t, w, "duration", "8")
	writeVideoTestField(t, w, "aspect_ratio", "16:9")
	writeVideoTestField(t, w, "motion_strength", "0.8")
	writeVideoTestField(t, w, "negative_prompt", "cuts")
	writeVideoTestField(t, w, "reference_images[]", "https://cdn.example/a.png?token=private")
	writeVideoTestField(t, w, "reference_images", "https://cdn.example/b.png")
	writeVideoTestFile(t, w, "audio_reference[]", "one.wav", "audio/wav", "private upload one")
	writeVideoTestFile(t, w, "audio_reference", "two.wav", "audio/wav", "private upload two")
	closeVideoTestForm(t, w)

	service := &rawMediaRoutesFake{}
	router := rawVideoTestRouter(service)
	req := httptest.NewRequest(http.MethodPost, "/v1/videos", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != 202 || len(service.submission) != 1 || strings.Contains(rr.Body.String(), "private") || strings.Contains(rr.Body.String(), "one.wav") {
		t.Fatalf("submission: %d %s", rr.Code, rr.Body)
	}
	got := service.submission[0]
	wantBody := `{"aspect_ratio":"16:9","duration":8,"model":"model","motion_strength":"0.8","negative_prompt":"cuts","prompt":"make this move","reference_images":["https://cdn.example/a.png?token=private","https://cdn.example/b.png"]}`
	if got.Protocol != generation.RawVideo || !got.VideoMultipart || string(got.Body) != wantBody || len(got.VideoFiles) != 2 {
		t.Fatalf("canonical request: protocol=%q fields=%s files=%d", got.Protocol, got.Body, len(got.VideoFiles))
	}
	for i, want := range [][2]string{{"one.wav", "private upload one"}, {"two.wav", "private upload two"}} {
		file := got.VideoFiles[i]
		if file.Field != "audio_reference" || file.Filename != want[0] || file.ContentType != "audio/wav" || string(file.Data) != want[1] {
			t.Fatalf("wrong file at position %d", i)
		}
	}
}

func TestRawVideoMultipartKeepsTypedAudioSeparateFromAudioSource(t *testing.T) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	writeVideoTestField(t, w, "model", "video-model")
	writeVideoTestField(t, w, "audio", "false")
	writeVideoTestField(t, w, "quality", "provider-tier")
	writeVideoTestField(t, w, "reference_mode", "element")
	writeVideoTestFile(t, w, "audio_url", "fixture.wav", "audio/wav", "fixture bytes")
	closeVideoTestForm(t, w)
	payload, files, err := readRawVideoMultipart(&body, w.Boundary(), func(name string) (string, error) { return name, nil })
	if err != nil || string(payload) != `{"audio":false,"model":"video-model","quality":"provider-tier","reference_mode":"element"}` || len(files) != 1 || files[0].Field != "audio_url" {
		t.Fatalf("mistyped settings or file routing: %s files=%d (%v)", payload, len(files), err)
	}
}

func TestRawVideoMultipartPreservesSecondsAndCustomOptions(t *testing.T) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	writeVideoTestField(t, w, "resolution", "720P")
	writeVideoTestField(t, w, "model", "happywan-seconds")
	writeVideoTestField(t, w, "prompt", "scene")
	writeVideoTestField(t, w, "seconds", "4")
	writeVideoTestField(t, w, "aspect_ratio", "16:9")
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="custom_options"`)
	h.Set("Content-Type", "application/json")
	p, err := w.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(p, `{"motion_strength":0.7,"camera":"fixed"}`); err != nil {
		t.Fatal(err)
	}
	writeVideoTestFile(t, w, "reference_images", "reference.png", "image/png", "image bytes")
	closeVideoTestForm(t, w)
	encoded := bytes.Clone(body.Bytes())
	payload, files, err := readRawVideoMultipart(&body, w.Boundary(), func(model string) (string, error) { return model, nil })
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["seconds"]) != "4" || string(fields["custom_options"]) != `{"motion_strength":0.7,"camera":"fixed"}` ||
		len(files) != 1 || files[0].Field != "reference_images" {
		t.Fatalf("unexpected multipart projection: %s, files=%d", payload, len(files))
	}
	service := &rawMediaRoutesFake{}
	req := httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(encoded))
	req.Header.Set("Content-Type", w.FormDataContentType())
	response := httptest.NewRecorder()
	rawVideoTestRouter(service).ServeHTTP(response, req)
	if response.Code != http.StatusAccepted || len(service.submission) != 1 ||
		!bytes.Contains(service.submission[0].Body, []byte(`"seconds":4`)) {
		t.Fatalf("video request rejected before submission: %d %s", response.Code, response.Body)
	}
}

func TestRawImageEditMultipartPreservesCustomOptions(t *testing.T) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	writeVideoTestField(t, w, "model", "image-model")
	writeVideoTestField(t, w, "prompt", "edit")
	writeVideoTestField(t, w, "n", "2")
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="custom_options"`)
	h.Set("Content-Type", "application/json")
	p, err := w.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(p, `{"strength":0.6}`); err != nil {
		t.Fatal(err)
	}
	writeVideoTestFile(t, w, "image", "reference.png", "image/png", "image bytes")
	closeVideoTestForm(t, w)
	payload, err := readRawImageEdit(&body, w.Boundary())
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil || string(fields["n"]) != "2" ||
		string(fields["custom_options"]) != `{"strength":0.6}` || fields["image"] == nil {
		t.Fatalf("unexpected image form projection: %s", payload)
	}
}

func TestRawVideoMultipartAcceptsConfiguredNinetyFiles(t *testing.T) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	writeVideoTestField(t, w, "model", "example-video")
	for range 90 {
		writeVideoTestFile(t, w, "images[]", "reference.png", "image/png", "test")
	}
	closeVideoTestForm(t, w)
	_, files, err := readRawVideoMultipart(&body, w.Boundary(), func(model string) (string, error) { return model, nil })
	if err != nil || len(files) != 90 || files[89].Field != "images" {
		t.Fatalf("parser silently capped configured uploads: %d, %v", len(files), err)
	}
}

func TestRawVideoMultipartRejectsMalformedAndOverLimitForms(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		form   func(*testing.T, *multipart.Writer)
	}{
		{"reserved endpoint", 422, func(t *testing.T, w *multipart.Writer) {
			writeVideoTestField(t, w, "endpoint", "https://other.example/")
		}},
		{"unsafe nested URL in extension", 422, func(t *testing.T, w *multipart.Writer) {
			writeVideoTestField(t, w, "options", `{"value":"https://example.test/file"}`)
		}},
		{"unknown file field", 422, func(t *testing.T, w *multipart.Writer) {
			writeVideoTestFile(t, w, "extra", "input.mp4", "video/mp4", "test")
		}},
		{"non-integer duration", 422, func(t *testing.T, w *multipart.Writer) { writeVideoTestField(t, w, "duration", "5.0") }},
		{"file in scalar setting", 422, func(t *testing.T, w *multipart.Writer) {
			writeVideoTestFile(t, w, "model", "input.mp4", "video/mp4", "test")
		}},
		{"empty filename", 422, func(t *testing.T, w *multipart.Writer) { writeVideoTestFile(t, w, "image", "", "image/png", "test") }},
		{"non-HTTPS reference", 422, func(t *testing.T, w *multipart.Writer) {
			writeVideoTestField(t, w, "image", "http://example.com/a.png")
		}},
		{"duplicate text setting", 422, func(t *testing.T, w *multipart.Writer) { writeVideoTestField(t, w, "model", "duplicate") }},
		{"duplicate single reference", 422, func(t *testing.T, w *multipart.Writer) {
			writeVideoTestFile(t, w, "start_frame", "one.png", "image/png", "test")
			writeVideoTestFile(t, w, "start_frame", "two.png", "image/png", "test")
		}},
		{"mixed reference list", 422, func(t *testing.T, w *multipart.Writer) {
			writeVideoTestField(t, w, "videos", "https://example.com/one.mp4")
			writeVideoTestFile(t, w, "videos[]", "two.mp4", "video/mp4", "test")
		}},
		{"too many parts", 422, func(t *testing.T, w *multipart.Writer) {
			for range rawVideoMultipartParts {
				writeVideoTestField(t, w, "images", "https://example.com/a.png")
			}
		}},
		{"oversized text part", 413, func(t *testing.T, w *multipart.Writer) {
			writeVideoTestField(t, w, "prompt", strings.Repeat("a", rawVideoTextPartMax+1))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			w := multipart.NewWriter(&body)
			writeVideoTestField(t, w, "model", "model")
			tc.form(t, w)
			closeVideoTestForm(t, w)
			assertRawVideoRejected(t, &body, w.FormDataContentType(), tc.status)
		})
	}
}

func TestRawVideoLimitsMultipartFilesAndWireBody(t *testing.T) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	writeVideoTestField(t, w, "model", "model")
	writeVideoTestFile(t, w, "videos", "one.mp4", "video/mp4", strings.Repeat("a", rawVideoTotalFileMax/2))
	writeVideoTestFile(t, w, "videos", "two.mp4", "video/mp4", strings.Repeat("b", rawVideoTotalFileMax/2+1))
	closeVideoTestForm(t, w)
	wire := body.Bytes()
	assertRawVideoRejected(t, bytes.NewReader(wire), w.FormDataContentType(), 413)                 // known Content-Length
	assertRawVideoRejected(t, io.MultiReader(bytes.NewReader(wire)), w.FormDataContentType(), 413) // streaming inside a part

	var closedForm bytes.Buffer
	epilogueForm := multipart.NewWriter(&closedForm)
	writeVideoTestField(t, epilogueForm, "model", "model")
	closeVideoTestForm(t, epilogueForm)
	assertRawVideoRejected(t, io.MultiReader(&closedForm, io.LimitReader(zeroGenerationReader{}, requestlimit.GenerationBytes)), epilogueForm.FormDataContentType(), 413)
}

func TestRawVideoUpscaleMultipartUsesExactModelAndOneLocalFile(t *testing.T) {
	const model = "火山-超分-1080p"
	for _, tc := range []struct {
		name  string
		model string
		file  string
		fps   string
		extra func(*testing.T, *multipart.Writer)
		want  int
	}{
		{"valid", model, "videos[]", "120", nil, 202},
		{"URL rejected", model, "", "30", func(t *testing.T, w *multipart.Writer) {
			writeVideoTestField(t, w, "videos", "https://example.com/source.mp4")
		}, 422},
		{"missing source", model, "", "30", nil, 422},
		{"non-integer FPS", model, "videos", "60.0", nil, 422},
		{"upscale still rejects extension", model, "videos", "30", func(t *testing.T, w *multipart.Writer) {
			writeVideoTestField(t, w, "motion_strength", "0.8")
		}, 422},
		{"wrong file field", model, "images", "30", nil, 422},
		{"two files", model, "videos", "30", func(t *testing.T, w *multipart.Writer) {
			writeVideoTestFile(t, w, "videos", "another.mp4", "video/mp4", "data")
		}, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			w := multipart.NewWriter(&body)
			writeVideoTestField(t, w, "fps", tc.fps)
			writeVideoTestField(t, w, "model", tc.model)
			if tc.file != "" {
				writeVideoTestFile(t, w, tc.file, "source.mov", "video/quicktime", "data")
			}
			if tc.extra != nil {
				tc.extra(t, w)
			}
			closeVideoTestForm(t, w)
			if tc.want != 202 {
				assertRawVideoRejected(t, &body, w.FormDataContentType(), tc.want)
				return
			}
			service := &rawMediaRoutesFake{}
			req := httptest.NewRequest(http.MethodPost, "/v1/videos", &body)
			req.Header.Set("Content-Type", w.FormDataContentType())
			rr := httptest.NewRecorder()
			rawVideoTestRouter(service).ServeHTTP(rr, req)
			if rr.Code != tc.want || len(service.submission) != 1 {
				t.Fatalf("status %d %s", rr.Code, rr.Body)
			}
			got := service.submission[0]
			if string(got.Body) != `{"fps":120,"model":"火山-超分-1080p"}` || len(got.VideoFiles) != 1 || got.VideoFiles[0].Field != "videos" {
				t.Fatalf("upscale input not normalized: fields=%s files=%d", got.Body, len(got.VideoFiles))
			}
		})
	}
}

func TestRawVideoUpscaleMultipartRaisesLegacyUploadCapOnlyAfterModel(t *testing.T) {
	// The ordinary per-file policy still applies unless the exact upscale model came first.
	source := strings.Repeat("x", rawVideoTotalFileMax+1)
	for _, tc := range []struct {
		model      string
		modelFirst bool
		want       int
	}{
		{"火山-超分-720p", true, 202},
		{"火山-超分-720p", false, 413},
		{"火山-超分-720p-extra", true, 413},
	} {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		if tc.modelFirst {
			writeVideoTestField(t, w, "model", tc.model)
		}
		writeVideoTestFile(t, w, "videos", "source.mp4", "video/mp4", source)
		if !tc.modelFirst {
			writeVideoTestField(t, w, "model", tc.model)
		}
		closeVideoTestForm(t, w)
		if tc.want != 202 {
			assertRawVideoRejected(t, &body, w.FormDataContentType(), tc.want)
			continue
		}
		service := &rawMediaRoutesFake{}
		req := httptest.NewRequest(http.MethodPost, "/v1/videos", io.MultiReader(&body))
		req.Header.Set("Content-Type", w.FormDataContentType())
		rr := httptest.NewRecorder()
		rawVideoTestRouter(service).ServeHTTP(rr, req)
		if rr.Code != tc.want || len(service.submission) != 1 || len(service.submission[0].VideoFiles) != 1 || len(service.submission[0].VideoFiles[0].Data) != len(source) {
			t.Fatalf("large streaming source not passed to validation: %d %s", rr.Code, rr.Body)
		}
	}
}

func rawVideoTestRouter(service *rawMediaRoutesFake) *gin.Engine {
	router := gin.New()
	RegisterKeyRawMediaRoutes(router.Group("/v1", func(c *gin.Context) {
		c.Set(generationKeyContext, apikey.Key{UserID: "owner-user", ID: "owner-key"})
	}), service)
	return router
}

func assertRawVideoRejected(t *testing.T, body io.Reader, contentType string, status int) {
	t.Helper()
	service := &rawMediaRoutesFake{}
	req := httptest.NewRequest(http.MethodPost, "/v1/videos", body)
	req.Header.Set("Content-Type", contentType)
	rr := httptest.NewRecorder()
	rawVideoTestRouter(service).ServeHTTP(rr, req)
	if rr.Code != status || len(service.submission) != 0 {
		t.Fatalf("want status %d, got %d %s (submissions=%d)", status, rr.Code, rr.Body, len(service.submission))
	}
}

func writeVideoTestField(t *testing.T, w *multipart.Writer, field, value string) {
	t.Helper()
	if err := w.WriteField(field, value); err != nil {
		t.Fatal(err)
	}
}

func writeVideoTestFile(t *testing.T, w *multipart.Writer, field, filename, contentType, data string) {
	t.Helper()
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="`+field+`"; filename="`+filename+`"`)
	h.Set("Content-Type", contentType)
	p, err := w.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(p, data); err != nil {
		t.Fatal(err)
	}
}

func closeVideoTestForm(t *testing.T, w *multipart.Writer) {
	t.Helper()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRawMediaForwardsUpstreamError(t *testing.T) {
	for _, status := range []int{422, 429, 500} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		result := generation.SubmitResult{JobID: testRawMediaJob, Status: "failed", UpstreamHTTPStatus: status, UpstreamErrorBody: []byte(`{"error":{"code":"invalid_parameter","message":"Invalid resolution","param":"resolution"}}`)}
		writeRawMedia(c, &rawMediaRoutesFake{}, "owner-user", "owner-key", generation.RawVideo, result, generation.ErrReconciliation, "")
		if w.Code != status || !strings.Contains(w.Body.String(), "Invalid resolution") || !strings.Contains(w.Body.String(), "resolution") || c.Writer.Header().Get("X-Generation-Job-Id") != testRawMediaJob {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	}
}

type imageWaitFixture struct {
	rawMediaRoutesFake
	inline []byte
	images [][]byte
	reads  int
}

func (f *imageWaitFixture) SubmitRawMedia(_ context.Context, r generation.RawMediaRequest) (generation.SubmitResult, error) {
	f.submission = append(f.submission, r)
	return generation.SubmitResult{JobID: testRawMediaJob, Status: "running", InlineImage: f.inline}, nil
}
func (f *imageWaitFixture) ReadRawMedia(_ context.Context, user, key, id string, protocol generation.RawMediaProtocol) (generation.SubmitResult, error) {
	f.reads++
	if user != "owner-user" || key != "owner-key" || id != testRawMediaJob {
		return generation.SubmitResult{}, jobs.ErrNotFound
	}
	return generation.SubmitResult{JobID: id, Status: "succeeded", Output: []byte(`{"download_available":true}`)}, nil
}
func (f *imageWaitFixture) RawMediaImages(_ context.Context, user, key, id string, protocol generation.RawMediaProtocol) ([][]byte, error) {
	if user != "owner-user" || key != "owner-key" || id != testRawMediaJob {
		return nil, jobs.ErrNotFound
	}
	return f.images, nil
}

func TestImageAsyncPreferenceAndWaitPreserveOriginalOutputs(t *testing.T) {
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name              string
		inline, async     bool
		wantStatus, reads int
	}{
		{"async receipt", false, true, 202, 0},
		{"inline remains available", true, true, 200, 0},
		{"wait for original images", false, false, 200, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &imageWaitFixture{images: [][]byte{pixels.Bytes(), pixels.Bytes()}}
			if tc.inline {
				f.inline = pixels.Bytes()
			}
			router := gin.New()
			RegisterKeyRawMediaRoutes(router.Group("/v1", func(c *gin.Context) { c.Set(generationKeyContext, apikey.Key{UserID: "owner-user", ID: "owner-key"}) }), f)
			req := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"model","prompt":"test","response_format":"b64_json"}`))
			req.Header.Set("Content-Type", "application/json")
			if tc.async {
				req.Header.Set("Prefer", "respond-async")
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tc.wantStatus || f.reads != tc.reads || len(f.submission) != 1 || w.Header().Get("X-Generation-Job-Id") != testRawMediaJob {
				t.Fatalf("status=%d reads=%d submissions=%d body=%s", w.Code, f.reads, len(f.submission), w.Body)
			}
			var body struct {
				ID   string `json:"id"`
				Data []struct {
					B64 string `json:"b64_json"`
				} `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tc.wantStatus == 202 && body.ID != testRawMediaJob {
				t.Fatalf("receipt: %s", w.Body)
			}
			if tc.wantStatus == 200 {
				want := 2
				if tc.inline {
					want = 1
				}
				if len(body.Data) != want {
					t.Fatalf("outputs: %s", w.Body)
				}
				for _, image := range body.Data {
					if image.B64 != base64.StdEncoding.EncodeToString(pixels.Bytes()) {
						t.Fatal("incorrect image")
					}
				}
			}
		})
	}
}
