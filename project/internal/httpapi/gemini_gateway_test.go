package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

type geminiSubmitFunc func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error)

func (s geminiSubmitFunc) Submit(ctx context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
	return s(ctx, req, emit)
}

func TestGeminiGatewayKeepsKeyAndProviderWiresSeparate(t *testing.T) {
	router := gin.New()
	group := router.Group("/v1beta", func(c *gin.Context) {
		if c.GetHeader("X-Test-Key") == "allowed" {
			c.Set(generationKeyContext, apikey.Key{ID: "owner-key", UserID: "owner-user"})
		}
	})
	var calls int
	media := &rawMediaRoutesFake{}
	submit := geminiSubmitFunc(func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		calls++
		if req.TextProtocol != generation.TextGemini || req.KeyID != "owner-key" || req.ModelID != "actual-model" || req.Capability != "text" || req.UserID != "owner-user" {
			t.Fatalf("incorrect admission: %+v", req)
		}
		var body struct{ Stream bool }
		if json.Unmarshal(req.Body, &body) != nil || body.Stream != (calls == 1) {
			t.Fatal("Gemini stream control did not follow route")
		}
		req.TextProtocolJob(testRawMediaJob)
		output := `{"candidates":[{"index":0,"finishReason":"STOP"}],"modelVersion":"upstream-secret"}`
		if body.Stream {
			output = "data: {\n" + "data: " + output[1:] + "\n\n"
		}
		if err := emit([]byte(output)); err != nil {
			t.Fatal(err)
		}
		return generation.SubmitResult{JobID: testRawMediaJob, TextProtocolComplete: true, Status: "running"}, generation.ErrReconciliation
	})
	registerGeminiGateway(group, submit, media, func(_ context.Context, _, _, id string) (models.PublicModel, error) {
		switch id {
		case "actual-model":
			return models.PublicModel{Capability: "text", API: []models.APICapability{{Protocol: "gemini_generate_content"}, {Protocol: "gemini_generate_content", Streaming: true}}}, nil
		case "sample-image":
			return models.PublicModel{Capability: "image_generation", API: []models.APICapability{{Protocol: "gemini_generate_content"}}}, nil
		default:
			return models.PublicModel{}, models.ErrPublicModelNotFound
		}
	})
	call := func(path, key string, code int, markers ...string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1beta/models/"+path, strings.NewReader(`{"contents":[{"parts":[{"text":"hi"}]}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Key", key)
		req.Header.Set("Prefer", "respond-async")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		response := w.Body.String()
		if w.Code != code || strings.Contains(response, "upstream-secret") {
			t.Fatalf("%s: %d %s", path, w.Code, response)
		}
		if code == 200 && w.Header().Get("X-Generation-Job-Id") != testRawMediaJob {
			t.Fatalf("missing job ID on %s", path)
		}
		for _, marker := range markers {
			if !strings.Contains(response, marker) {
				t.Errorf("%s missing %s: %s", path, marker, response)
			}
		}
	}
	call("actual-model:generateContent", "", 401, "UNAUTHENTICATED")
	call("actual-model:streamGenerateContent?alt=json", "allowed", 400, "INVALID_ARGUMENT")
	call("actual-model:streamGenerateContent?alt=sse", "allowed", 200, "data:", "STOP")
	call("actual-model:generateContent", "allowed", 200, "STOP")
	call("actual-model-gemini:generateContent", "allowed", 404, "NOT_FOUND")
	call("sample-image:generateContent", "allowed", 202)
	call("sample-image:streamGenerateContent?alt=sse", "allowed", 404, "NOT_FOUND")
	if calls != 2 || len(media.submission) != 1 || media.submission[0].Protocol != generation.RawGeminiImage {
		t.Fatalf("unexpected text/media sends: %d %+v", calls, media.submission)
	}
}
