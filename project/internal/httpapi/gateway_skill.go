package httpapi

import (
	"encoding/json"
	"errors"
	"strings"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/skills"
)

// Extract platform metadata before a protocol validator or upstream sees it.
func takeGatewaySkill(body map[string]json.RawMessage) (*generation.SkillContext, error) {
	invalid := errors.New("skill must contain a stage and valid phase, profile, episode, option_ids, asset_kind and source_mode fields.")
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
		case "phase":
			target = &skill.Phase
		case "profile":
			target = &skill.Profile
		case "episode":
			if json.Unmarshal(value, &skill.Episode) != nil || skill.Episode < 1 || skill.Episode > 10000 {
				return nil, invalid
			}
			continue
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
	// An unknown Skill is a no-op. The envelope and its field types are
	// still validated above, so malformed or extra parameters are rejected.
	if skill.Stage == "" {
		return nil, invalid
	}
	if _, known := map[string]bool{"outline": true, "entities": true, "derivatives": true, "script": true, "storyboard": true, "video_prompt": true, "asset_prompt": true}[skill.Stage]; !known ||
		(skill.Profile != "" && skill.Profile != skills.WailsRemoteProfile) {
		delete(body, "skill")
		return nil, nil
	}
	if skill.Profile == "" {
		skill.Profile = skills.WailsRemoteProfile
	}
	if skill.Profile != skills.WailsRemoteProfile || !skills.ValidSkillInvocation(skill.Profile, skill.Stage, skill.Phase, skill.SourceMode, skill.Episode) {
		return nil, invalid
	}
	delete(body, "skill")
	return &skill, nil
}

// legacyGenerationSkill translates the desktop's original generations envelope
// into the same validated scene contract used by Chat. The old wire format
// omitted phase for photography and video refinement. Ambiguous selections
// are rejected before admission or billing.
func legacyGenerationSkill(raw json.RawMessage) (*generation.SkillContext, error) {
	invalid := errors.New("invalid legacy skill scene")
	fields, err := protocolObject(raw)
	if err != nil {
		return nil, invalid
	}
	var stage string
	if json.Unmarshal(fields["stage"], &stage) != nil {
		return nil, invalid
	}
	if _, present := fields["phase"]; !present {
		switch stage {
		case "storyboard":
			var options []string
			if value, ok := fields["option_ids"]; ok && json.Unmarshal(value, &options) != nil {
				return nil, invalid
			}
			phase := "draft"
			if len(options) > 0 {
				for _, id := range options {
					if !strings.HasPrefix(id, "cinema.") {
						return nil, invalid
					}
				}
				phase = skills.WailsPhotographyPhase
			}
			fields["phase"], _ = json.Marshal(phase)
		case "video_prompt":
			fields["phase"], _ = json.Marshal(skills.WailsLockedVideoPhase)
		}
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return nil, invalid
	}
	return takeGatewaySkill(map[string]json.RawMessage{"skill": encoded})
}

func rejectSkillOutsideChat(body map[string]json.RawMessage) error {
	for key := range body {
		if strings.EqualFold(key, "context_attributes") {
			return errors.New("context_attributes is only supported on POST /v1/chat/completions.")
		}
		if strings.EqualFold(key, "skill") {
			return errors.New("Skill requests must use POST /v1/chat/completions; send the compiled prompt alone to media endpoints.")
		}
	}
	return nil
}
