package generation

import (
	"encoding/json"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/skills"
)

func TestCreativeContextPreservesMessagesAndIsolatedWire(t *testing.T) {
	req := SubmitRequest{KeyID: "key", Capability: "text", ModelID: "model", TextProtocol: TextOpenAI,
		Body:            json.RawMessage(`{"stream":false,"messages":[{"role":"system","content":"caller contract"},{"role":"user","content":"original story"}]}`),
		CreativeContext: &CreativeContext{Version: 1, Stage: "script", Custom: json.RawMessage(`{"n":9007199254740993}`)}}
	body, original, err := prepareGeneration(req)
	if err != nil {
		t.Fatal(err)
	}
	req.CreativeContext.SkillPaths = []string{}
	_, empty, err := prepareGeneration(req)
	if err != nil || original.RequestFingerprint == empty.RequestFingerprint {
		t.Fatalf("empty list must have distinct intent: %v", err)
	}
	trace := &skills.SkillTrace{}
	trace.EnableContextManifest()
	if err := applyCreativeContext(t.Context(), skills.ManualStore{}, body, req.CreativeContext, "script", trace); err != nil {
		t.Fatal(err)
	}
	body["model"] = json.RawMessage(`"upstream"`)
	_, wire, err := prepareTextProtocol(TextOpenAI, "", body)
	if err != nil {
		t.Fatal(err)
	}
	messages := string(wire["messages"])
	for _, text := range []string{"caller contract", "original story", "9007199254740993", "创作上下文"} {
		if !strings.Contains(messages, text) {
			t.Fatalf("missing %s in %s", text, messages)
		}
	}
	if wire["context_attributes"] != nil || wire["skill"] != nil || strings.Contains(messages, "skill_paths") {
		t.Fatalf("platform fields leaked: %v", wire)
	}
	req.TextProtocol = TextResponses
	if _, _, err := prepareGeneration(req); err == nil {
		t.Fatal("context accepted on Responses")
	}
}
