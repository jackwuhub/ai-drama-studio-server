package generation

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestMediaSkillsKeepQuoteParametersAndBindIdempotency(t *testing.T) {
	for capability, stage := range map[string]string{
		"image_generation": "asset_prompt", "image_edit": "asset_prompt", "video_generation": "video_prompt",
	} {
		req := SubmitRequest{Capability: capability, ModelID: "model", Body: json.RawMessage(`{"prompt":"reference scene","resolution":"720p"}`)}
		_, noSkill, err := prepareGeneration(req)
		if err != nil {
			t.Fatal(err)
		}
		req.Skill = &SkillContext{Stage: stage}
		body, withSkill, err := prepareGeneration(req)
		if err != nil || string(body["prompt"]) != `"reference scene"` || string(withSkill.RequestParameters) != string(noSkill.RequestParameters) || withSkill.RequestFingerprint == noSkill.RequestFingerprint {
			t.Fatalf("invalid media intent for %s: %v", capability, err)
		}
		req.Skill.Stage = "script"
		if _, _, err := prepareGeneration(req); !errors.Is(err, ErrStoreInput) {
			t.Fatalf("accepted cross-stage skill for %s: %v", capability, err)
		}
	}
}
