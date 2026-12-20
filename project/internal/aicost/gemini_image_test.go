package aicost

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const geminiTestModel = "gemini-3-pro-image-preview"

func geminiImageFixture(t *testing.T, mime string) (string, []byte) {
	t.Helper()
	var imageBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var err error
	if mime == "image/jpeg" {
		err = jpeg.Encode(&imageBuf, img, nil)
	} else {
		err = png.Encode(&imageBuf, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`{"inlineData":{"mimeType":%q,"data":%q}}`, mime, base64.StdEncoding.EncodeToString(imageBuf.Bytes())), imageBuf.Bytes()
}

func geminiImageEnvelope(parts string) string {
	return `{"candidates":[{"content":{"parts":[` + parts + `]}}]}`
}

func TestCreateGeminiImageNativeRequestAndResult(t *testing.T) {
	for _, tc := range []struct{ model, mime string }{
		{geminiTestModel, "image/png"},
		{"gemini-3.1-flash-image-preview", "image/jpeg"},
	} {
		for _, mode := range []string{"generation", "edit", "reference-only"} {
			t.Run(tc.model+"/"+mode, func(t *testing.T) {
				prompt := "纸灯塔 \"warm light\"\nsecond line"
				var calls atomic.Int32
				inline, wantImage := geminiImageFixture(t, tc.mime)
				var reference []byte
				parts := []any{map[string]any{"text": prompt}}
				if mode == "reference-only" {
					prompt, parts = "", nil
				}
				if mode != "generation" {
					mime := "image/png"
					if tc.mime == mime {
						mime = "image/jpeg"
					}
					_, reference = geminiImageFixture(t, mime)
					parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": base64.StdEncoding.EncodeToString(reference)}})
				}
				body := fmt.Sprintf(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Here is the image"},%s]},"finishReason":"STOP","index":0}],"usageMetadata":{}}`, inline)
				c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1beta/models/"+tc.model+":generateContent" ||
						r.Header.Get("Authorization") != "Bearer test-secret" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" {
						t.Error("unexpected Gemini request method, path, or headers")
					}
					var got any
					want := map[string]any{
						"contents": []any{map[string]any{"role": "user", "parts": parts}},
						"generationConfig": map[string]any{
							"responseModalities": []any{"TEXT", "IMAGE"},
							"imageConfig":        map[string]any{"imageSize": "1K", "aspectRatio": "1:1"},
						},
					}
					d := json.NewDecoder(r.Body)
					if d.Decode(&got) != nil || !reflect.DeepEqual(got, want) || d.Decode(&got) != io.EOF {
						t.Error("Gemini native request payload differs from the fixed shape")
					}
					w.Header().Set("X-Oneapi-Request-Id", "req_gemini-123")
					io.WriteString(w, body)
				})
				var result ImageResult
				var err error
				if mode != "generation" {
					result, err = c.CreateGeminiImageWithReference(t.Context(), tc.model, prompt, reference)
				} else {
					result, err = c.CreateGeminiImage(t.Context(), tc.model, prompt)
				}
				if err != nil || calls.Load() != 1 || result.RequestID != "req_gemini-123" || result.TaskID != "" ||
					result.Status != "" || result.ResultReference() != "" || !bytes.Equal(result.ImageBytes(), wantImage) {
					t.Fatalf("unexpected result or call count: %v, %v, %d", result, err, calls.Load())
				}
				result.ImageBytes()[0] ^= 0xff
				if !bytes.Equal(result.ImageBytes(), wantImage) {
					t.Fatal("result did not preserve private bytes")
				}
			})
		}
	}
}

func TestCreateGeminiImageRejectsInputBeforeSubmitting(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	for _, model := range []string{"", "gpt-image-2", "gemini-3-pro-image-preview-2k", "/" + geminiTestModel, geminiTestModel + "?x=1", strings.ToUpper(geminiTestModel)} {
		if _, err := c.CreateGeminiImage(context.Background(), model, "prompt"); !errors.Is(err, ErrImageInput) {
			t.Fatalf("unexpected error for model %q: %v", model, err)
		}
	}
	for _, prompt := range []string{"", " \r\n\t", string([]byte{0xff}), strings.Repeat("a", maxImageRequestBytes+1), strings.Repeat("<", maxImageRequestBytes/2)} {
		if _, err := c.CreateGeminiImage(context.Background(), geminiTestModel, prompt); !errors.Is(err, ErrImageInput) {
			t.Fatalf("unexpected error for invalid prompt of %d bytes: %v", len(prompt), err)
		}
	}
	if _, err := c.CreateGeminiImage(nil, geminiTestModel, "prompt"); !errors.Is(err, ErrImageInput) || calls.Load() != 0 {
		t.Fatalf("unexpected error or outbound request: %v, %d", err, calls.Load())
	}
}

func TestCreateGeminiImageWithReferenceRejectsInvalidInputBeforeSubmitting(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	_, valid := geminiImageFixture(t, "image/png")
	for _, tc := range []struct {
		name, model, prompt string
		image               []byte
	}{
		{"missing", geminiTestModel, "edit", nil},
		{"URL", geminiTestModel, "edit", []byte("https://example.test/image.png")},
		{"truncated", geminiTestModel, "edit", valid[:len(valid)-1]},
		{"too large after base64", geminiTestModel, "edit", make([]byte, 1+base64.StdEncoding.DecodedLen(maxImageRequestBytes))},
		{"prompt and image exceed body size", geminiTestModel, strings.Repeat("a", maxImageRequestBytes-base64.StdEncoding.EncodedLen(len(valid))), valid},
		{"undocumented model", "gemini-nano-banana-2.1", "edit", valid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := c.CreateGeminiImageWithReference(t.Context(), tc.model, tc.prompt, tc.image)
			if !errors.Is(err, ErrImageInput) || result.RequestID != "" || calls.Load() != 0 {
				t.Fatalf("unexpected result or call count: %v, %v, %d", result, err, calls.Load())
			}
		})
	}
}

func TestCreateGeminiImageRejectsUnverifiedResultsWithLedgerID(t *testing.T) {
	inline, img := geminiImageFixture(t, "image/png")
	otherImage, _ := geminiImageFixture(t, "image/jpeg")
	validBody := geminiImageEnvelope(inline)
	for _, tc := range []struct{ name, body string }{
		{"text URL", geminiImageEnvelope(`{"text":"https://www.aicost.me/private-value"}`)},
		{"file URI", geminiImageEnvelope(`{"fileData":{"fileUri":"https://www.aicost.me/private-value"}}`)},
		{"ambiguous part", geminiImageEnvelope(strings.Replace(inline, "{", `{"text":"private-value",`, 1))},
		{"multiple distinct inline images", geminiImageEnvelope(inline + "," + otherImage)},
		{"multiple candidates", `{"candidates":[{},{}]}`},
		{"null part", geminiImageEnvelope("null," + inline)},
		{"duplicate member", geminiImageEnvelope(strings.Replace(inline, `"mimeType":`, `"mimeType":"image/png","mimeType":`, 1))},
		{"invalid base64", geminiImageEnvelope(`{"inlineData":{"mimeType":"image/png","data":"private-value"}}`)},
		{"base64 line break", geminiImageEnvelope(strings.Replace(inline, `"data":"`, `"data":"\n`, 1))},
		{"mime mismatch", geminiImageEnvelope(strings.Replace(inline, "image/png", "image/jpeg", 1))},
		{"unsupported MIME", geminiImageEnvelope(strings.Replace(inline, "image/png", "image/webp", 1))},
		{"truncated image", geminiImageEnvelope(fmt.Sprintf(`{"inlineData":{"mimeType":"image/png","data":%q}}`, base64.StdEncoding.EncodeToString(img[:len(img)-1])))},
		{"blocked candidate", strings.Replace(validBody, `"content":`, `"finishReason":"SAFETY","content":`, 1)},
		{"blocked prompt", strings.Replace(validBody, `"candidates":`, `"promptFeedback":{"blockReason":"SAFETY"},"candidates":`, 1)},
		{"image thought", geminiImageEnvelope(strings.Replace(inline, "{", `{"thought":true,`, 1))},
		{"unexpected top-level error", strings.Replace(validBody, `"candidates":`, `"error":{"message":"private-value"},"candidates":`, 1)},
		{"GPT envelope", `{"data":[{"url":"https://www.aicost.me/private-value"}]}`},
		{"async task", `{"task_id":"task_123","status":"processing"}`},
		{"malformed", `{"private-value":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("X-Oneapi-Request-Id", "req_123")
				io.WriteString(w, tc.body)
			})
			result, err := c.CreateGeminiImageWithReference(t.Context(), geminiTestModel, "prompt", img)
			if !errors.Is(err, ErrResponse) || strings.Contains(fmt.Sprint(err), "private-value") || result.RequestID != "req_123" ||
				len(result.ImageBytes()) != 0 || result.ResultReference() != "" || result.TaskID != "" || calls.Load() != 1 {
				t.Fatalf("unexpected result or call count: %v, %v, %d", result, err, calls.Load())
			}
		})
	}
}

func TestGeminiAcceptsExactInlineDuplicatesWithDifferentSignatures(t *testing.T) {
	inline, image := geminiImageFixture(t, "image/jpeg")
	first := strings.Replace(inline, "{", `{"thoughtSignature":"one",`, 1)
	second := strings.Replace(inline, "{", `{"thoughtSignature":"two",`, 1)
	got, err := parseGeminiImage([]byte(geminiImageEnvelope(first + "," + second)))
	if err != nil || !bytes.Equal(got, image) {
		t.Fatalf("exact duplicated inline image rejected: %v", err)
	}
}

func TestCreateGeminiImageBoundsStatusAndRequestID(t *testing.T) {
	inline, _ := geminiImageFixture(t, "image/png")
	validBody := geminiImageEnvelope(inline)
	for _, tc := range []struct {
		name, location, length, body, wantID string
		ids                                  []string
		status                               int
		want                                 error
	}{
		{name: "missing ledger", body: validBody, want: ErrResponse},
		{name: "duplicate ledger", ids: []string{"req_123", "req_123"}, body: validBody, want: ErrResponse},
		{name: "invalid ledger", ids: []string{"private/value"}, body: validBody, want: ErrResponse},
		{name: "declared oversize", ids: []string{"req_123"}, length: fmt.Sprint(maxImageResponseBytes + 1), wantID: "req_123", want: ErrResponse},
		{name: "streamed oversize", ids: []string{"req_123"}, body: strings.Repeat("x", maxImageResponseBytes+1), wantID: "req_123", want: ErrResponse},
		{name: "truncated body", ids: []string{"req_123"}, length: fmt.Sprint(len(validBody) + 1), body: validBody, wantID: "req_123", want: ErrResponse},
		{name: "async accepted", ids: []string{"req_123"}, status: http.StatusAccepted, body: validBody, wantID: "req_123", want: ErrStatus},
		{name: "upstream failure", ids: []string{"req_123"}, status: http.StatusBadGateway, body: "private-value", wantID: "req_123", want: ErrStatus},
		{name: "redirect not followed", ids: []string{"req_123"}, status: http.StatusFound, location: "/unexpected", wantID: "req_123", want: ErrStatus},
		{name: "invalid redirect retains ledger", ids: []string{"req_123"}, status: http.StatusFound, location: "http://%", wantID: "req_123", want: ErrStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				for _, id := range tc.ids {
					w.Header().Add("X-Oneapi-Request-Id", id)
				}
				if tc.length != "" {
					w.Header().Set("Content-Length", tc.length)
				}
				if tc.location != "" {
					w.Header().Set("Location", tc.location)
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				io.WriteString(w, tc.body)
			})
			result, err := c.CreateGeminiImage(context.Background(), geminiTestModel, "prompt")
			if !errors.Is(err, tc.want) || strings.Contains(fmt.Sprint(err), "private-value") || result.RequestID != tc.wantID ||
				len(result.ImageBytes()) != 0 || result.ResultReference() != "" || result.TaskID != "" || calls.Load() != 1 {
				t.Fatalf("unexpected ID, error or call count: %q, %v, %d", result.RequestID, err, calls.Load())
			}
		})
	}
}
