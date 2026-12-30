package xiaoxiao

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"testing"

	"ai-drama-studio-server/internal/upstreammedia"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

func editFixture(t *testing.T) ([]byte, map[string]json.RawMessage) {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), map[string]json.RawMessage{"model": []byte(`"fixture-model"`), "prompt": []byte(`"edit this"`)}
}

func TestEditImagePostsOneFixedMultipartWithCheckedReference(t *testing.T) {
	data, fields := editFixture(t)
	fields["response_format"] = []byte(`"b64_json"`)
	fields["output_format"] = []byte(`"png"`)
	fields["vendor_config"] = []byte(`{"strength":0.25}`)
	const resultURL = "https://images.fixture.com/private?signature=fixture"
	calls := 0
	c := fixtureClient(t, []string{"images.fixture.com"}, func(req *http.Request) (*http.Response, error) {
		calls++
		contentType, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil || contentType != "multipart/form-data" || params["boundary"] == "" || req.Method != http.MethodPost ||
			req.URL.String() != BaseURL+"/v1/images/edits" || req.GetBody != nil || req.Header.Get("Idempotency-Key") != "" ||
			req.Header.Get("Authorization") != "Bearer fixture-token" || req.Header.Get("Accept") != "application/json" {
			t.Fatal("edit is not a fixed, non-replayable multipart request")
		}
		reader := multipart.NewReader(req.Body, params["boundary"])
		want := map[string]string{"image": string(data), "model": "fixture-model", "prompt": "edit this", "n": "1", "size": xiao.DefaultImageSize, "response_format": "b64_json", "output_format": "png", "vendor_config": `{"strength":0.25}`}
		for {
			part, err := reader.NextRawPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(part)
			name := part.FormName()
			if expected, ok := want[name]; err != nil || !ok || string(got) != expected {
				t.Fatalf("invalid part %q", name)
			}
			if name == "image" && (part.FileName() != "reference.png" || part.Header.Get("Content-Type") != "image/png") {
				t.Fatal("missing safe source filename or MIME")
			}
			delete(want, name)
		}
		if len(want) != 0 {
			t.Fatal("multipart missing fields")
		}
		return fixtureResponse(200, `{"status":"completed","model":"fixture-model","request_id":"edit-request","data":[{"url":"`+resultURL+`"}]}`), nil
	})
	got, err := c.EditImage(t.Context(), fields, data, "png")
	if err != nil || calls != 1 || got.ResultReference() != resultURL || got.RequestID != "edit-request" || string(fields["response_format"]) != `"b64_json"` {
		t.Fatalf("unexpected edit result: %v, %v, %d calls", got, err, calls)
	}
}

func TestEditImageRejectsInvalidInputWithoutSending(t *testing.T) {
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		t.Fatal("malformed edit reached network")
		return nil, nil
	})
	for _, tc := range []struct{ name, field, raw, ext string }{
		{"multi-output", "n", "2", "png"}, {"URL input", "image", `"https://example.com/image.png"`, "png"},
		{"wrong MIME", "", "", "jpeg"}, {"header injection", "", "", "png\r\nContent-Type: text/html"},
		{"quality unsupported", "quality", `"high"`, "png"}, {"null size", "size", "null", "png"},
		{"reserved alias", "FileId", `"upstream-file"`, "png"}, {"encoded nested material", "vendor_config", `"{\"source\":\"fixture\"}"`, "png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, fields := editFixture(t)
			if tc.field != "" {
				fields[tc.field] = []byte(tc.raw)
			}
			if _, err := c.EditImage(t.Context(), fields, data, tc.ext); !errors.Is(err, upstreammedia.ErrImageInput) {
				t.Fatalf("malformed edit returned %v", err)
			}
		})
	}
	_, fields := editFixture(t)
	if _, err := c.EditImage(t.Context(), fields, make([]byte, xiao.MaxImageEditBytes+1), "png"); !errors.Is(err, upstreammedia.ErrImageRequestTooLarge) {
		t.Fatalf("large edit returned %v", err)
	}
}

func TestEditImageAcceptsNewResultHostAndDoesNotFallback(t *testing.T) {
	data, fields := editFixture(t)
	for _, tc := range []struct {
		body string
		code int
		want error
	}{
		{`{"data":[{"url":"https://untrusted.example.com/out.png"}]}`, 200, nil},
		{`{"data":[{"url":"https://api.xiaoxiao.lat/out.png"},{"url":"https://api.xiaoxiao.lat/out2.png"}]}`, 200, ErrResponse},
		{`{"task_id":"queued","data":[{"url":"https://api.xiaoxiao.lat/out.png"}]}`, 200, ErrResponse},
		{`{"data":[{"url":"https://api.xiaoxiao.lat/out.png"}]}`, 307, ErrStatus},
		{`{"error":"private"}`, 415, ErrStatus},
	} {
		calls := 0
		c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Path != "/v1/images/edits" {
				t.Fatal("edit rerouted")
			}
			resp := fixtureResponse(tc.code, tc.body)
			resp.Header.Set("X-Request-Id", "edit-request")
			resp.Header.Set("Location", "/v1/images/generations")
			return resp, nil
		})
		got, err := c.EditImage(t.Context(), fields, data, "png")
		if !errors.Is(err, tc.want) || calls != 1 || (tc.want != nil && got.ResultReference() != "") || (tc.want == nil && got.ResultReference() != "https://untrusted.example.com/out.png") || got.RequestID != "edit-request" {
			t.Fatalf("unsafe edit outcome: %v %v (%d calls)", got, err, calls)
		}
	}
}
