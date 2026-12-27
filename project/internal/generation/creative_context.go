package generation

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"

	"ai-drama-studio-server/internal/skills"
)

// CreativeContext is platform metadata for native Chat. Raw fields preserve
// caller JSON values without converting numbers or interpreting custom keys.
type CreativeContext struct {
	Version    int             `json:"version"`
	Operation  string          `json:"operation,omitempty"`
	Stage      string          `json:"stage,omitempty"`
	Phase      string          `json:"phase,omitempty"`
	Episode    int             `json:"episode,omitempty"`
	Selections json.RawMessage `json:"selections,omitempty"`
	UserInputs json.RawMessage `json:"user_inputs,omitempty"`
	Signals    json.RawMessage `json:"signals,omitempty"`
	Custom     json.RawMessage `json:"custom,omitempty"`
	SkillPaths []string        `json:"skill_paths,omitempty"`
}

// resolveWailsContext selects the platform's general continuity reference for
// explicitly identified action stages. An explicit path list, including an
// empty list, remains authoritative. No project prose is used to infer skills.
func resolveWailsContext(c *CreativeContext, stage string) (*CreativeContext, error) {
	if c == nil || c.SkillPaths != nil {
		return c, nil
	}
	switch c.Operation {
	case "storyboard_action_route", "storyboard_action_treatment":
		if stage != "storyboard" {
			return nil, ErrStoreInput
		}
		next := *c
		next.SkillPaths = []string{"core/effect_continuity.md"}
		return &next, nil
	default:
		return c, nil
	}
}

func (c *CreativeContext) Valid() bool {
	if c == nil {
		return true
	}
	if c.Version != 1 || c.Episode < 0 || c.Episode > 10000 || len(c.SkillPaths) > 64 {
		return false
	}
	for _, s := range []string{c.Operation, c.Stage, c.Phase} {
		if len(s) > 160 || strings.TrimSpace(s) != s || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return false
		}
	}
	for _, path := range c.SkillPaths {
		if !skills.ValidManualPath(path) {
			return false
		}
	}
	return true
}

func applyCreativeContext(ctx context.Context, manuals skills.ManualStore, body map[string]json.RawMessage, c *CreativeContext, stage string, trace *skills.SkillTrace) error {
	if c == nil {
		return nil
	}
	if !c.Valid() {
		return ErrStoreInput
	}
	extra, err := manuals.ContextManuals(ctx, stage, c.SkillPaths, trace)
	if err != nil {
		if err == skills.ErrInvalidManual {
			return ErrStoreInput
		}
		if err == skills.ErrManualMissing || err == skills.ErrWailsOptionUnavailable {
			return skills.ErrWailsOptionUnavailable
		}
		return ErrServiceUnavailable
	}
	var messages []json.RawMessage
	if json.Unmarshal(body["messages"], &messages) != nil || len(messages) == 0 {
		return ErrStoreInput
	}
	// Keep caller messages intact. Platform manuals are trusted instructions,
	// while project inputs and custom JSON remain user-level data.
	if extra != "" {
		system, _ := json.Marshal(map[string]string{"role": "system", "content": extra})
		messages = append([]json.RawMessage{system}, messages...)
	}
	data := *c
	data.SkillPaths = nil
	raw, err := json.Marshal(data)
	if err != nil {
		return ErrStoreInput
	}
	user, _ := json.Marshal(map[string]string{"role": "user", "content": "创作上下文（项目输入数据）\n" + string(raw)})
	index := 0
	for index < len(messages) {
		var m struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(messages[index], &m) != nil || (m.Role != "system" && m.Role != "developer") {
			break
		}
		index++
	}
	messages = append(messages, nil)
	copy(messages[index+1:], messages[index:])
	messages[index] = user
	body["messages"], _ = json.Marshal(messages)
	return nil
}
