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
	"github.com/gin-gonic/gin"
)

func TestGatewaySkillTextDoesNotReachProtocolBodyOrResponse(t *testing.T) {
	var calls int
	r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		calls++
		if req.Skill == nil || req.Skill.Stage != "script" || req.Skill.Profile != "wails-v1" || len(req.Skill.OptionIDs) != 1 || strings.Contains(string(req.Body), `"skill"`) {
			t.Fatal("platform extension was not isolated from protocol body")
		}
		if err := emit([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"result"},"finish_reason":"stop"}]}`)); err != nil {
			t.Fatal(err)
		}
		return generation.SubmitResult{TextProtocolComplete: true}, nil
	})
	const good = `{"model":"public-model","messages":[{"role":"user","content":"story"}],"skill":{"stage":"script","option_ids":["story.wuxia"]}}`
	w := httptest.NewRecorder()
	r.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", good))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"choices"`) {
		t.Fatalf("bad response: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/v1/responses", "/v1/messages"} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, protocolTestRequest(path, good))
		if w.Code < 400 || w.Code >= 500 {
			t.Fatalf("old Skill endpoint accepted request: %s %d", path, w.Code)
		}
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

func TestGatewayRejectsSkillOnMediaJSONAndMultipart(t *testing.T) {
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
		assertGatewayMediaSkillRetired(t, fake, w)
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
		assertGatewayMediaSkillRetired(t, fake, w)
	}
}

func assertGatewayMediaSkillRetired(t *testing.T, fake *rawMediaRoutesFake, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != 422 || len(fake.submission) != 0 || !strings.Contains(w.Body.String(), "/v1/chat/completions") {
		t.Fatalf("old media Skill request not rejected: %d %s", w.Code, w.Body)
	}
}
