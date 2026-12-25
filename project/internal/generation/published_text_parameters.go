package generation

import (
	"encoding/json"

	"ai-drama-studio-server/internal/models"
)

func validateTextTemperature(protocol TextProtocol, body map[string]json.RawMessage, rules map[string]models.TextTemperatureRule) error {
	wire := map[TextProtocol]string{"": wireOpenAIChat, TextOpenAI: wireOpenAIChat, TextResponses: wireOpenAIResponses, TextAnthropic: wireAnthropic, TextGemini: wireGeminiText}[protocol]
	rule, configured := rules[wire]
	if !configured {
		return nil
	}
	fields := body
	if protocol == TextGemini {
		var err error
		fields, err = geminiConfig(body)
		if err != nil {
			return err
		}
	}
	if fields["temperature"] == nil && rule.Default != nil && rule.Accepts(*rule.Default) {
		fields["temperature"], _ = json.Marshal(*rule.Default)
		if protocol == TextGemini {
			body["generationConfig"], _ = json.Marshal(fields)
		}
	}
	for key := range fields {
		if semanticParameterName(key) == "temperature" && key != "temperature" {
			return &TextParameterError{"temperature", "Use the standard temperature field name for this model."}
		}
	}
	raw := fields["temperature"]
	if raw == nil && !rule.Required {
		return nil
	}
	var value *float64
	if json.Unmarshal(raw, &value) != nil || value == nil || !rule.Accepts(*value) {
		return &TextParameterError{"temperature", "Sampling temperature is missing or outside the configured range for this model."}
	}
	return nil
}
