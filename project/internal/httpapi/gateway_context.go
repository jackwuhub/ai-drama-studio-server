package httpapi

import (
	"encoding/json"
	"errors"
	"strings"

	"ai-drama-studio-server/internal/generation"
)

func takeCreativeContext(body map[string]json.RawMessage) (*generation.CreativeContext, error) {
	invalid := errors.New("context_attributes must be a valid version 1 object.")
	for key := range body {
		if key != "context_attributes" && strings.EqualFold(key, "context_attributes") {
			return nil, invalid
		}
	}
	raw, ok := body["context_attributes"]
	if !ok {
		return nil, nil
	}
	fields, err := protocolObject(raw)
	if err != nil {
		return nil, invalid
	}
	allowed := map[string]bool{"version": true, "operation": true, "stage": true, "phase": true, "episode": true, "selections": true, "user_inputs": true, "signals": true, "custom": true, "skill_paths": true}
	for key, value := range fields {
		if !allowed[key] {
			return nil, invalid
		}
		if (key == "version" || key == "operation" || key == "stage" || key == "phase" || key == "episode" || key == "skill_paths") && string(value) == "null" {
			return nil, invalid
		}
	}
	var result generation.CreativeContext
	if json.Unmarshal(raw, &result) != nil || !result.Valid() {
		return nil, invalid
	}
	delete(body, "context_attributes")
	return &result, nil
}
