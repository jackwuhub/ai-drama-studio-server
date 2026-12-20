package httpapi

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

func TestGatewaySkillTextDoesNotReachProtocolBodyOrResponse(t *testing.T) {
	var calls int
	r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		calls++
		if req.Skill == nil || req.Skill.Stage != "script" || len(req.Skill.OptionIDs) != 1 || strings.Contains(string(req.Body), `"skill"`) {
			t.Fatal("platform extension was not isolated from protocol body")
		}
		if err := emit([]byte(`{"instructions":"PRIVATE_STAGE_TEXT","system":"PRIVATE_STAGE_TEXT","output":[]}`)); err != nil {
			t.Fatal(err)
		}
		return generation.SubmitResult{TextProtocolComplete: true}, nil
	})
	const good = `{"model":"public-model","input":"story","skill":{"stage":"script","option_ids":["story.wuxia"]}}`
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest("/v1/responses", good))
	if w.Code != 200 || strings.Contains(w.Body.String(), "PRIVATE_STAGE_TEXT") || !strings.Contains(w.Body.String(), `"output"`) {
		t.Fatalf("bad response: %d %s", w.Code, w.Body)
	}
	for _, skill := range []string{`"skill":null`, `"Skill":{"stage":"script"}`, `"skill":{"stage":"script","stage":"outline"}`, `"skill":{"stage":"script","option_ids":[null]}`, `"skill":{"stage":"script","manual":"private"}`} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", strings.TrimSuffix(chatRequest, "}")+","+skill+"}"))
		if w.Code != 400 {
			t.Fatalf("invalid skill accepted: %d %s", w.Code, w.Body)
		}
	}
	if calls != 1 {
		t.Fatal("invalid skill was submitted")
	}
}

func TestGatewaySkillOnMediaJSONAndMultipart(t *testing.T) {
	r := gin.New()
	fake := &rawMediaRoutesFake{}
	actor := func(c *gin.Context) { c.Set(generationKeyContext, apikey.Key{UserID: "owner-user", ID: "owner-key"}) }
	RegisterKeyRawMediaRoutes(r.Group("/v1", actor), fake)
	RegisterKeyRawGeminiImageRoute(r.Group("/v1beta", actor), fake)
	for _, tc := range []struct{ path, body, stage string }{
		{"/v1/images/generations", `{"model":"image","prompt":"draw","skill":{"stage":"asset_prompt","asset_kind":"scene"}}`, "asset_prompt"},
		{"/v1beta/models/gemini:generateContent", `{"contents":[],"skill":{"stage":"asset_prompt","asset_kind":"scene"}}`, "asset_prompt"},
		{"/v1/videos", `{"model":"video","prompt":"move","skill":{"stage":"video_prompt"}}`, "video_prompt"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		assertGatewayMediaSkill(t, fake, w, tc.stage)
	}
	for _, tc := range []struct{ path, model, stage string }{
		{"/v1/images/edits", "image", "asset_prompt"}, {"/v1/videos", "video", "video_prompt"},
	} {
		var wire bytes.Buffer
		m := multipart.NewWriter(&wire)
		_ = m.WriteField("model", tc.model)
		_ = m.WriteField("prompt", "scene")
		_ = m.WriteField("skill", `{"stage":"`+tc.stage+`"}`)
		if tc.model == "image" {
			file, err := m.CreateFormFile("image", "test.png")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = file.Write([]byte("fixture"))
		}
		_ = m.Close()
		req := httptest.NewRequest("POST", tc.path, &wire)
		req.Header.Set("Content-Type", m.FormDataContentType())
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assertGatewayMediaSkill(t, fake, w, tc.stage)
	}
}

func TestGatewaySkillOnGeminiText(t *testing.T) {
	r := gin.New()
	actor := func(c *gin.Context) { c.Set(generationKeyContext, apikey.Key{UserID: "owner-user", ID: "owner-key"}) }
	var calls int
	submit := geminiSubmitFunc(func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		calls++
		if req.Skill == nil || req.Skill.Stage != "outline" || strings.Contains(string(req.Body), `"skill"`) {
			t.Fatal("Gemini skill not isolated")
		}
		if err := emit([]byte(`{"systemInstruction":{"parts":[{"text":"PRIVATE_STAGE_TEXT"}]},"candidates":[{"finishReason":"STOP"}]}`)); err != nil {
			return generation.SubmitResult{}, err
		}
		return generation.SubmitResult{TextProtocolComplete: true}, nil
	})
	registerGeminiGateway(r.Group("/v1beta", actor), submit, nil, func(_ context.Context, _, _, _ string) (models.PublicModel, error) {
		return models.PublicModel{Capability: "text", API: []models.APICapability{{Protocol: "gemini_generate_content"}}}, nil
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1beta/models/model:generateContent", strings.NewReader(`{"contents":[{"parts":[{"text":"hi"}]}],"skill":{"stage":"outline"}}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if calls != 1 || w.Code != 200 || strings.Contains(w.Body.String(), "PRIVATE_STAGE_TEXT") || !strings.Contains(w.Body.String(), `"candidates"`) {
		t.Fatalf("bad response: %d %s", w.Code, w.Body)
	}
}

func assertGatewayMediaSkill(t *testing.T, fake *rawMediaRoutesFake, w *httptest.ResponseRecorder, stage string) {
	t.Helper()
	if w.Code != 202 || len(fake.submission) == 0 {
		t.Fatalf("media request not accepted: %d %s", w.Code, w.Body)
	}
	got := fake.submission[len(fake.submission)-1]
	if got.Skill == nil || got.Skill.Stage != stage || strings.Contains(string(got.Body), `"skill"`) {
		t.Fatalf("skill not separated: %s", got.Body)
	}
}
