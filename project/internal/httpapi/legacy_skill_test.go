package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/generation"
	"github.com/gin-gonic/gin"
)

func TestLegacyGenerationSkillScenes(t *testing.T) {
	for _, tc := range []struct {
		raw, stage, phase string
		valid             bool
	}{
		{`{"stage":"script","source_mode":"script"}`, "script", "", true},
		{`{"stage":"storyboard"}`, "storyboard", "draft", true},
		{`{"stage":"storyboard","option_ids":["cinema.nolan-imax"]}`, "storyboard", "photography", true},
		{`{"stage":"storyboard","phase":"direct_photography"}`, "storyboard", "direct_photography", true},
		{`{"stage":"video_prompt"}`, "video_prompt", "locked_refinement", true},
		{`{"stage":"asset_prompt","asset_kind":"scene","option_ids":["art.ink-wash"]}`, "asset_prompt", "", true},
		{`{"stage":"storyboard","option_ids":["story.wuxia"]}`, "", "", false},
		{`{"stage":"storyboard","option_ids":["cinema.nolan-imax","story.wuxia"]}`, "", "", false},
		{`{"stage":"video_prompt","phase":"draft"}`, "", "", false},
		{`{"stage":"unknown"}`, "", "", true},
		{`{"stage":"script","extra":true}`, "", "", false},
		{`{"stage":"script","stage":"outline"}`, "", "", false},
		{`null`, "", "", false},
	} {
		skill, err := legacyGenerationSkill(json.RawMessage(tc.raw))
		if (err == nil) != tc.valid {
			t.Errorf("%s: valid=%v error=%v", tc.raw, tc.valid, err)
			continue
		}
		if tc.valid && tc.stage == "" {
			if skill != nil {
				t.Errorf("%s: expected ignored Skill", tc.raw)
			}
			continue
		}
		if tc.valid && (skill == nil || skill.Stage != tc.stage || skill.Phase != tc.phase || skill.Profile != "wails-v1") {
			t.Errorf("%s: unexpected skill %+v", tc.raw, skill)
		}
	}
}

func TestLegacyGenerationSkillHTTPBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	names := &testGatewayNames{aliases: map[string]string{testPublicModel: testInternalModel}}
	router := gin.New()
	calls := 0
	RegisterGenerationRoutes(router.Group("/v1", testGatewayActor, names.middleware), testWrapperSubmitter{func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		calls++
		if req.Skill == nil || req.Skill.Stage != "video_prompt" || req.Skill.Phase != "locked_refinement" || req.KeyID != "owner-key" || emit == nil {
			t.Fatalf("unexpected submission %+v", req)
		}
		if err := emit([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n")); err != nil {
			t.Fatal(err)
		}
		return generation.SubmitResult{JobID: testRawMediaJob, Status: "completed"}, nil
	}})
	for _, tc := range []struct {
		skill         string
		status, count int
	}{
		{`{"stage":"video_prompt"}`, 200, 1},
		{`{"stage":"storyboard","option_ids":["story.wuxia"]}`, 422, 1},
		{`null`, 422, 1},
	} {
		body := `{"model_id":"` + testPublicModel + `","capability":"text","body":{"stream":true,"messages":[{"role":"user","content":"test"}]},"skill":` + tc.skill + `}`
		req := httptest.NewRequest("POST", "/v1/generations", strings.NewReader(body))
		req.Header.Set("Idempotency-Key", "stable")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.status || calls != tc.count {
			t.Errorf("%s: status=%d calls=%d body=%s", tc.skill, w.Code, calls, w.Body)
		}
		if tc.status == 200 && (!strings.Contains(w.Body.String(), "event: result") || !strings.Contains(w.Body.String(), "choices")) {
			t.Errorf("missing legacy SSE frames: %s", w.Body)
		}
	}
}
