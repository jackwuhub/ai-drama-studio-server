package generation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/skills"
)

type gatewayStageAssembler func(skills.StageRequest) (string, error)

func (f gatewayStageAssembler) AssembleTextSystem(_ context.Context, req skills.StageRequest) (string, error) {
	return f(req)
}

func TestGatewaySkillTextWiresAndFingerprint(t *testing.T) {
	const prompt = "private stage instructions"
	for _, tc := range []struct {
		protocol TextProtocol
		body     string
		field    string
		wire     string
	}{
		{TextOpenAI, `{"stream":false,"messages":[{"role":"user","content":"user story"}]}`, "messages", ""},
		{TextAnthropic, `{"stream":false,"max_tokens":32,"system":[{"type":"text","text":"caller system"}],"messages":[{"role":"user","content":"user story"}]}`, "system", "anthropic_messages"},
		{TextResponses, `{"stream":false,"input":"user story","instructions":"caller system"}`, "instructions", wireOpenAIResponses},
		{TextGemini, `{"stream":true,"contents":[{"parts":[{"text":"user story"}]}],"systemInstruction":{"parts":[{"text":"caller system"}]}}`, "systemInstruction", wireGeminiText},
	} {
		t.Run(string(tc.protocol), func(t *testing.T) {
			req := SubmitRequest{KeyID: "test-key", Capability: "text", ModelID: "model", TextProtocol: tc.protocol, Body: json.RawMessage(tc.body)}
			_, noSkill, err := prepareGeneration(req)
			if err != nil {
				t.Fatal(err)
			}
			req.Skill = &SkillContext{Stage: "script", OptionIDs: []string{"story.wuxia"}}
			body, withSkill, err := prepareGeneration(req)
			if err != nil || withSkill.RequestFingerprint == noSkill.RequestFingerprint || string(withSkill.RequestParameters) != string(noSkill.RequestParameters) {
				t.Fatalf("skill intent not isolated: %v", err)
			}
			trace := &skills.SkillTrace{}
			assembler := gatewayStageAssembler(func(got skills.StageRequest) (string, error) {
				if got.Stage != "script" || len(got.OptionIDs) != 1 || got.OptionIDs[0] != "story.wuxia" || strings.TrimSpace(got.StoryText) != "user story" || got.Trace != trace {
					t.Fatalf("bad assembly input: %+v", got)
				}
				return prompt, nil
			})
			if err := applyGenerationSkill(t.Context(), assembler, body, req, trace); err != nil {
				t.Fatal(err)
			}
			body["model"] = json.RawMessage(`"upstream"`)
			_, wire, err := prepareTextProtocol(tc.protocol, tc.wire, body)
			if err != nil || !strings.Contains(string(wire[tc.field]), prompt) || wire["skill"] != nil || tc.protocol != TextOpenAI && !strings.Contains(string(wire[tc.field]), "caller system") {
				t.Fatalf("bad protocol projection: %s (%v)", wire[tc.field], err)
			}
			if tc.protocol == TextAnthropic {
				_, bridged, err := prepareTextProtocol(tc.protocol, "", body)
				if err != nil || !strings.Contains(string(bridged["messages"]), prompt) {
					t.Fatalf("Messages to Chat lost skill: %v", err)
				}
			}
		})
	}
}

func TestGatewaySkillDoesNotFallbackOnUnavailableSelection(t *testing.T) {
	body := map[string]json.RawMessage{"prompt": json.RawMessage(`"original"`)}
	req := SubmitRequest{Capability: "video_generation", Skill: &SkillContext{Stage: "video_prompt"}}
	assembler := gatewayStageAssembler(func(skills.StageRequest) (string, error) { return "", skills.ErrWailsOptionUnavailable })
	if err := applyGenerationSkill(t.Context(), assembler, body, req, nil); !errors.Is(err, skills.ErrWailsOptionUnavailable) || string(body["prompt"]) != `"original"` {
		t.Fatalf("wrong error or payload: %v", err)
	}
	assembler = gatewayStageAssembler(func(got skills.StageRequest) (string, error) {
		if !strings.Contains(got.HardRules, "original") {
			t.Fatal("original media prompt was discarded")
		}
		return "assembled media prompt", nil
	})
	if err := applyGenerationSkill(t.Context(), assembler, body, req, nil); err != nil || string(body["prompt"]) != `"assembled media prompt"` {
		t.Fatalf("media prompt not assembled: %v", err)
	}
}
