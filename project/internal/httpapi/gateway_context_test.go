package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/generation"
)

func TestCreativeContextChatIsolationAndLegacySkill(t *testing.T) {
	calls := 0
	router := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		calls++
		if req.CreativeContext == nil || req.CreativeContext.Version != 1 || req.CreativeContext.Stage != "script" {
			t.Fatalf("missing context: %+v", req.CreativeContext)
		}
		if strings.Contains(string(req.Body), "context_attributes") || strings.Contains(string(req.Body), `"skill"`) {
			t.Fatalf("platform fields leaked: %s", req.Body)
		}
		if calls == 1 && (req.Skill == nil || len(req.CreativeContext.SkillPaths) != 2 || string(req.CreativeContext.Custom) != `{"number":9007199254740993}`) {
			t.Fatalf("legacy skill or context lost: %+v", req)
		}
		if calls == 2 && (req.Skill != nil || req.CreativeContext.SkillPaths == nil || len(req.CreativeContext.SkillPaths) != 0) {
			t.Fatal("explicit empty list lost")
		}
		if err := emit([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"result"},"finish_reason":"stop"}]}`)); err != nil {
			t.Fatal(err)
		}
		return generation.SubmitResult{TextProtocolComplete: true}, nil
	})
	for _, body := range []string{
		`{"model":"public-model","messages":[{"role":"user","content":"story"}],"skill":{"stage":"script","option_ids":["story.wuxia"]},"context_attributes":{"version":1,"stage":"script","custom":{"number":9007199254740993},"skill_paths":["core/40_storyboard_director.md","library/story/wuxia/narrative"]}}`,
		`{"model":"public-model","messages":[{"role":"user","content":"story"}],"context_attributes":{"version":1,"stage":"script","skill_paths":[]}}`,
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", body))
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if calls != 2 {
		t.Fatalf("calls %d", calls)
	}
}

func TestCreativeContextRejectsInvalidAndOtherProtocols(t *testing.T) {
	calls := 0
	router := protocolTestRouter(t, func(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error) {
		calls++
		return generation.SubmitResult{}, nil
	})
	for _, field := range []string{
		`"context_attributes":null`, `"context_attributes":{"version":2}`,
		`"context_attributes":{"version":1,"version":1}`,
		`"context_attributes":{"version":1,"skill_paths":["../secret"]}`,
		`"context_attributes":{"version":1,"skill_paths":null}`,
		`"Context_Attributes":{"version":1}`, `"context_attributes":{"version":1,"unknown":true}`,
	} {
		body := strings.TrimSuffix(chatRequest, "}") + "," + field + "}"
		w := httptest.NewRecorder()
		router.ServeHTTP(w, protocolTestRequest("/v1/chat/completions", body))
		if w.Code != 400 {
			t.Fatalf("accepted %s: %d %s", field, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/v1/responses", "/v1/messages"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, protocolTestRequest(path, strings.TrimSuffix(chatRequest, "}")+`,"context_attributes":{"version":1}}`))
		if w.Code < 400 || w.Code >= 500 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	if calls != 0 {
		t.Fatal("invalid request submitted")
	}
}
