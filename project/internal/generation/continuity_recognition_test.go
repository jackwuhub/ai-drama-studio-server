package generation

import (
	"encoding/json"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/skills"
)

func TestContinuityRecognitionScope(t *testing.T) {
	base := SubmitRequest{Capability: "text", Skill: &SkillContext{Profile: skills.WailsRemoteProfile, Stage: "storyboard", Phase: "draft"}}
	if !needsContinuityRecognition(base) {
		t.Fatal("storyboard Skill should recognize")
	}
	for _, change := range []func(*SubmitRequest){
		func(r *SubmitRequest) { r.Skill = nil },
		func(r *SubmitRequest) { r.Capability = "video_generation" },
		func(r *SubmitRequest) { r.Skill = &SkillContext{Profile: skills.WailsRemoteProfile, Stage: "script"} },
		func(r *SubmitRequest) { r.CreativeContext = &CreativeContext{Version: 1, SkillPaths: []string{}} },
	} {
		r := base
		change(&r)
		if needsContinuityRecognition(r) {
			t.Fatal("unexpected recognition")
		}
	}
}

func TestContinuityOutput(t *testing.T) {
	for _, tc := range []struct {
		raw                  string
		stream, match, valid bool
	}{
		{`{"choices":[{"message":{"content":"{\"continuity\":true}"}}]}`, false, true, true},
		{`{"choices":[{"message":{"content":"{\"continuity\":false}"}}]}`, false, false, true},
		{continuityStreamFixture(), true, true, true},
		{continuityStreamFixture(), false, true, true},
		{`{"choices":[{"message":{"content":"not json"}}]}`, false, false, false},
		{`{"choices":[{"message":{"content":"{\"continuity\":true,\"extra\":1}"}}]}`, false, false, false},
	} {
		match, valid := parseContinuityOutput([]byte(tc.raw), tc.stream)
		if match != tc.match || valid != tc.valid {
			t.Errorf("stream=%v got %v,%v for %s", tc.stream, match, valid, tc.raw)
		}
	}
}

func TestContinuityInputAndKey(t *testing.T) {
	body, _ := json.Marshal(map[string]any{"messages": []map[string]string{{"role": "system", "content": "private system"}, {"role": "user", "content": strings.Repeat("字", 13000)}}})
	input := continuityInput(SubmitRequest{Body: body, TextProtocol: TextOpenAI})
	if len([]rune(input)) != 12000 || strings.Contains(input, "private system") {
		t.Fatal("invalid bounded user input")
	}
	if continuityKey("a", "one") != continuityKey("A", "one") || continuityKey("a", "one") == continuityKey("a", "two") || continuityKey("a", "one") == continuityKey("b", "one") {
		t.Fatal("invalid request key scope")
	}
}

func continuityStreamFixture() string {
	var out strings.Builder
	for _, part := range []string{`{"continuity":`, "true}"} {
		frame, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": part}}}})
		out.WriteString("data: " + string(frame) + "\n\n")
	}
	out.WriteString("data: [DONE]\n\n")
	return out.String()
}
