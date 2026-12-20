package generation

import (
	"encoding/json"
)

// Only fill omitted values, before the existing protocol-specific cap check.
func applyPublishedTextDefault(protocol TextProtocol, body map[string]json.RawMessage, tokens uint64) error {
	if tokens == 0 {
		return nil
	}
	value, _ := json.Marshal(tokens)
	switch protocol {
	case TextResponses:
		if body["max_output_tokens"] == nil {
			body["max_output_tokens"] = value
		}
	case TextGemini:
		config, err := geminiConfig(body)
		if err != nil {
			return err
		}
		if config["maxOutputTokens"] == nil {
			config["maxOutputTokens"] = value
			body["generationConfig"], _ = json.Marshal(config)
		}
	default:
		if body["max_tokens"] == nil && body["max_completion_tokens"] == nil {
			body["max_tokens"] = value
		}
	}
	return nil
}
