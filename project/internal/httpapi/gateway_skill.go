package httpapi

import (
	"encoding/json"
	"errors"
	"strings"

	"ai-drama-studio-server/internal/generation"
)

// Extract platform metadata before a protocol validator or upstream sees it.
func takeGatewaySkill(body map[string]json.RawMessage) (*generation.SkillContext, error) {
	invalid := errors.New("skill must be an object with a stage and valid optional option_ids, asset_kind and source_mode fields.")
	for key := range body {
		if key != "skill" && strings.EqualFold(key, "skill") {
			return nil, invalid
		}
	}
	raw, present := body["skill"]
	if !present {
		return nil, nil
	}
	fields, err := protocolObject(raw)
	if err != nil {
		return nil, invalid
	}
	var skill generation.SkillContext
	for key, value := range fields {
		var target *string
		switch key {
		case "stage":
			target = &skill.Stage
		case "asset_kind":
			target = &skill.AssetKind
		case "source_mode":
			target = &skill.SourceMode
		case "option_ids":
			if json.Unmarshal(value, &skill.OptionIDs) != nil || skill.OptionIDs == nil || len(skill.OptionIDs) > 4 {
				return nil, invalid
			}
			for _, id := range skill.OptionIDs {
				if id == "" || len(id) > 160 || strings.TrimSpace(id) != id {
					return nil, invalid
				}
			}
			continue
		default:
			return nil, invalid
		}
		var text *string
		if json.Unmarshal(value, &text) != nil || text == nil || *text == "" || len(*text) > 64 || strings.TrimSpace(*text) != *text {
			return nil, invalid
		}
		*target = *text
	}
	if skill.Stage == "" || skill.SourceMode != "" && (skill.Stage != "script" || skill.SourceMode != "script") {
		return nil, invalid
	}
	delete(body, "skill")
	return &skill, nil
}
