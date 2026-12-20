package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

const testInternalModel = "mdl-0123456789abcdef0123456789abcdef"
const testPublicModel = "vendor-public-model"

type testGatewayNames struct {
	resolved, displayed []string
	resolveErr          error
	aliases             map[string]string
}

func (n *testGatewayNames) ResolveCallName(_ context.Context, input string) (string, error) {
	n.resolved = append(n.resolved, input)
	if n.resolveErr != nil {
		return "", n.resolveErr
	}
	if id := n.aliases[input]; id != "" {
		return id, nil
	}
	return input, nil
}

func (n *testGatewayNames) PublicCallName(_ context.Context, input string) (string, error) {
	n.displayed = append(n.displayed, input)
	for alias, internal := range n.aliases {
		if internal == input {
			return alias, nil
		}
	}
	return input, nil
}

func (n *testGatewayNames) middleware(c *gin.Context) {
	c.Set(publicModelNamesContext, n)
}

func testGatewayActor(c *gin.Context) {
	c.Set(generationKeyContext, apikey.Key{ID: "owner-key", UserID: "owner-user"})
}

func TestPublicModelNamesAcrossTextProtocols(t *testing.T) {
	for _, tc := range []struct {
		path, fields string
		protocol     generation.TextProtocol
	}{
		{"/v1/chat/completions", `"messages":[{"role":"user","content":"hi"}]`, generation.TextOpenAI},
		{"/v1/responses", `"input":"hi"`, generation.TextResponses},
		{"/v1/messages", `"max_tokens":16,"messages":[{"role":"user","content":"hi"}]`, generation.TextAnthropic},
	} {
		t.Run(tc.path, func(t *testing.T) {
			names := &testGatewayNames{aliases: map[string]string{testPublicModel: testInternalModel}}
			router := gin.New()
			router.Use(names.middleware)
			calls := 0
			service := protocolSubmitFunc(func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
				calls++
				if req.ModelID != testInternalModel || req.TextProtocol != tc.protocol || req.Capability != "text" || req.IdempotencyKey != "stable" || strings.Contains(string(req.Body), `"model"`) {
					t.Fatalf("incorrect submission: %+v", req)
				}
				if err := emit([]byte(`{"model":"upstream-secret"}`)); err != nil {
					t.Fatal(err)
				}
				return generation.SubmitResult{Status: "succeeded"}, nil
			})
			RegisterTextProtocolRoutes(router, service, protocolAuthFunc(func(context.Context, string) (apikey.Key, error) {
				return apikey.Key{ID: "key", UserID: "owner"}, nil
			}))
			for _, input := range []string{testPublicModel, testInternalModel} {
				req := protocolTestRequest(tc.path, `{"model":"`+input+`",`+tc.fields+`}`)
				req.Header.Set("Idempotency-Key", "stable")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)
				if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"model":"`+testPublicModel+`"`) || strings.Contains(w.Body.String(), testInternalModel) || strings.Contains(w.Body.String(), "upstream-secret") {
					t.Fatalf("%s: %d %s", input, w.Code, w.Body)
				}
			}
			if calls != 2 || len(names.displayed) != 1 || names.displayed[0] != testInternalModel {
				t.Fatalf("calls=%d, reverse lookups=%v", calls, names.displayed)
			}
			names.resolveErr = models.ErrCatalogStorage
			w := httptest.NewRecorder()
			router.ServeHTTP(w, protocolTestRequest(tc.path, `{"model":"`+testPublicModel+`",`+tc.fields+`}`))
			if w.Code != http.StatusServiceUnavailable || calls != 2 {
				t.Fatalf("catalog failure: %d %s; dispatches=%d", w.Code, w.Body, calls)
			}
		})
	}
}

func TestPublicModelNamesForGeminiCapabilityAndDispatch(t *testing.T) {
	const imageID, imageAlias = "internal-image", "public-image"
	names := &testGatewayNames{aliases: map[string]string{testPublicModel: testInternalModel, imageAlias: imageID}}
	router := gin.New()
	media := &rawMediaRoutesFake{}
	text := geminiSubmitFunc(func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		if req.ModelID != testInternalModel || req.Capability != "text" {
			t.Fatalf("wrong model sent to text: %+v", req)
		}
		return generation.SubmitResult{Status: "succeeded"}, emit([]byte(`{"candidates":[],"modelVersion":"provider-private"}`))
	})
	registerGeminiGateway(router.Group("/v1beta", testGatewayActor, names.middleware), text, media, func(_ context.Context, user, key, model string) (models.PublicModel, error) {
		if user != "owner-user" || key != "owner-key" {
			t.Fatalf("wrong lookup actor: %s %s", user, key)
		}
		api := []models.APICapability{{Protocol: "gemini_generate_content"}}
		switch model {
		case testInternalModel:
			return models.PublicModel{Capability: "text", API: api}, nil
		case imageID:
			return models.PublicModel{Capability: "image_generation", API: api}, nil
		default:
			return models.PublicModel{}, models.ErrPublicModelNotFound
		}
	})
	for _, tc := range []struct {
		name string
		code int
	}{{testPublicModel, 200}, {imageAlias, 202}, {"unknown-model", 404}} {
		req := httptest.NewRequest("POST", "/v1beta/models/"+tc.name+":generateContent", strings.NewReader(`{"contents":[]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.code || strings.Contains(w.Body.String(), "provider-private") || strings.Contains(w.Body.String(), testInternalModel) {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
	if len(names.resolved) != 3 || len(media.submission) != 1 || media.submission[0].ModelID != imageID {
		t.Fatalf("expected one resolution per request, got %v; submitted %+v", names.resolved, media.submission)
	}
}

func TestPublicModelNamesForOpenAIImagesAndVideo(t *testing.T) {
	const upscaleID, upscaleAlias = "火山-超分-720p", "volcano-upscale-720p"
	names := &testGatewayNames{aliases: map[string]string{testPublicModel: testInternalModel, upscaleAlias: upscaleID}}
	router := gin.New()
	service := &rawMediaRoutesFake{}
	RegisterKeyRawMediaRoutes(router.Group("/v1", testGatewayActor, names.middleware), service)

	var imageForm, videoForm bytes.Buffer
	imageWriter := multipart.NewWriter(&imageForm)
	writeVideoTestField(t, imageWriter, "model", testPublicModel)
	writeVideoTestFile(t, imageWriter, "image", "picture.png", "image/png", "private image")
	closeVideoTestForm(t, imageWriter)
	videoWriter := multipart.NewWriter(&videoForm)
	writeVideoTestField(t, videoWriter, "model", upscaleAlias)
	writeVideoTestField(t, videoWriter, "fps", "24") // Valid only in the upscale branch.
	writeVideoTestFile(t, videoWriter, "videos", "clip.mp4", "video/mp4", "private video")
	closeVideoTestForm(t, videoWriter)

	for i, tc := range []struct{ path, body, contentType, model string }{
		{"/v1/images/generations", `{"model":"` + testPublicModel + `","prompt":"draw"}`, "application/json", testInternalModel},
		{"/v1/images/edits", imageForm.String(), imageWriter.FormDataContentType(), testInternalModel},
		{"/v1/videos", `{"model":"` + testPublicModel + `","prompt":"animate"}`, "application/json", testInternalModel},
		{"/v1/videos", videoForm.String(), videoWriter.FormDataContentType(), upscaleID},
	} {
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.contentType)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusAccepted || len(service.submission) != i+1 {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body)
		}
		var body struct{ Model string }
		got := service.submission[i]
		if json.Unmarshal(got.Body, &body) != nil || body.Model != tc.model || got.ModelID != "" {
			t.Fatalf("wrong parsed body: %s, separate model %s", got.Body, got.ModelID)
		}
	}
	if len(names.resolved) != 4 {
		t.Fatalf("expected one resolution per request, got %v", names.resolved)
	}
}

type testWrapperSubmitter struct {
	protocolSubmitFunc
}

func (testWrapperSubmitter) Refresh(context.Context, string, string, string) error {
	return nil
}

func (testWrapperSubmitter) Content(context.Context, string, string, string) ([]byte, string, error) {
	return nil, "", nil
}

func TestPublicModelNamesForGenerationWrapper(t *testing.T) {
	names := &testGatewayNames{aliases: map[string]string{testPublicModel: testInternalModel}}
	router := gin.New()
	RegisterGenerationRoutes(router.Group("/v1", testGatewayActor, names.middleware), testWrapperSubmitter{func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		if req.ModelID != testInternalModel || req.Capability != "image_generation" || req.QuoteID != testRawMediaJob || req.KeyID != "owner-key" || emit != nil {
			t.Fatalf("incorrect legacy generation submission: %+v", req)
		}
		return generation.SubmitResult{JobID: testRawMediaJob, Status: "running"}, nil
	}})
	req := httptest.NewRequest("POST", "/v1/generations", strings.NewReader(`{"model_id":"`+testPublicModel+`","capability":"image_generation","quote_id":"`+testRawMediaJob+`","body":{"prompt":"draw"}}`))
	req.Header.Set("Idempotency-Key", "stable")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), testInternalModel) || len(names.resolved) != 1 || len(names.displayed) != 0 {
		t.Fatalf("wrong wrapper result: %d %s; resolve=%v display=%v", w.Code, w.Body, names.resolved, names.displayed)
	}
}
