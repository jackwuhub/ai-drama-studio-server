package generation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"ai-drama-studio-server/internal/skills"
)

func readValidationSkill(ctx context.Context, tx skills.SnapshotTx, id, offeringID, capability string) (string, error) {
	prompt, err := skills.ValidationPromptTx(ctx, tx, id, offeringID, capability)
	if errors.Is(err, skills.ErrMissing) || errors.Is(err, skills.ErrInvalid) {
		return "", ErrValidationSkill
	}
	if err != nil {
		return "", ErrServiceUnavailable
	}
	return prompt, nil
}

func applyGenerationSkill(ctx context.Context, manuals stageAssembler, body map[string]json.RawMessage, req SubmitRequest, trace *skills.SkillTrace) error {
	skill := *req.Skill
	if req.Capability != "text" {
		return applyMediaSkill(ctx, manuals, body, skill, trace)
	}
	if req.TextProtocol == "" {
		return applySkill(ctx, manuals, body, skill, trace)
	}
	prompt, err := assembleTextSkill(ctx, manuals, skill, gatewaySkillStory(body, req.TextProtocol), trace)
	if err != nil {
		return err
	}
	return prependSkillInstruction(body, req.TextProtocol, prompt)
}

func prependSkillInstruction(body map[string]json.RawMessage, protocol TextProtocol, prompt string) error {
	if prompt == "" {
		return nil
	}
	switch protocol {
	case "": // Platform generation uses the same message envelope as Chat.
		fallthrough
	case TextOpenAI:
		var messages []json.RawMessage
		if json.Unmarshal(body["messages"], &messages) != nil || len(messages) == 0 {
			return ErrStoreInput
		}
		instruction, _ := json.Marshal(map[string]string{"role": "system", "content": prompt})
		body["messages"], _ = json.Marshal(append([]json.RawMessage{instruction}, messages...))
	case TextAnthropic:
		if raw := body["system"]; raw != nil {
			var existing *string
			if json.Unmarshal(raw, &existing) == nil && existing != nil {
				prompt += "\n\n" + *existing
			} else {
				var blocks []json.RawMessage
				if json.Unmarshal(raw, &blocks) != nil || blocks == nil {
					return ErrStoreInput
				}
				instruction, _ := json.Marshal(map[string]string{"type": "text", "text": prompt})
				body["system"], _ = json.Marshal(append([]json.RawMessage{instruction}, blocks...))
				return nil
			}
		}
		body["system"], _ = json.Marshal(prompt)
	case TextResponses:
		if raw := body["instructions"]; raw != nil {
			var existing *string
			if json.Unmarshal(raw, &existing) != nil {
				return ErrStoreInput
			}
			if existing != nil {
				prompt += "\n\n" + *existing
			}
		}
		body["instructions"], _ = json.Marshal(prompt)
	case TextGemini:
		instruction := make(map[string]json.RawMessage)
		var parts []json.RawMessage
		if raw := body["systemInstruction"]; raw != nil {
			if json.Unmarshal(raw, &instruction) != nil || instruction == nil || json.Unmarshal(instruction["parts"], &parts) != nil || len(parts) == 0 {
				return ErrStoreInput
			}
		}
		part, _ := json.Marshal(map[string]string{"text": prompt})
		instruction["parts"], _ = json.Marshal(append([]json.RawMessage{part}, parts...))
		body["systemInstruction"], _ = json.Marshal(instruction)
	default:
		return ErrStoreInput
	}
	return nil
}

// Only user text influences stage matching; attachments and system turns are
// preserved on the wire, but are not interpreted as story text.
func gatewaySkillStory(body map[string]json.RawMessage, protocol TextProtocol) string {
	field := "messages"
	switch protocol {
	case TextResponses:
		field = "input"
		var text string
		if json.Unmarshal(body[field], &text) == nil {
			return text
		}
	case TextGemini:
		field = "contents"
	}
	var messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
		Parts   json.RawMessage `json:"parts"`
	}
	if json.Unmarshal(body[field], &messages) != nil {
		return ""
	}
	var story strings.Builder
	appendText := func(text string) {
		if text != "" {
			story.WriteString(text)
			story.WriteByte('\n')
		}
	}
	for _, msg := range messages {
		if msg.Role != "user" && !(protocol == TextGemini && msg.Role == "") {
			continue
		}
		raw := msg.Content
		if protocol == TextGemini {
			raw = msg.Parts
		} else {
			var text string
			if json.Unmarshal(raw, &text) == nil {
				appendText(text)
				continue
			}
		}
		var parts []struct{ Type, Text string }
		if json.Unmarshal(raw, &parts) == nil {
			for _, part := range parts {
				if part.Type == "text" || part.Type == "input_text" || protocol == TextGemini && part.Type == "" {
					appendText(part.Text)
				}
			}
		}
	}
	return story.String()
}
