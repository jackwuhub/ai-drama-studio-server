package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/models"
)

func TestConfiguredTemperatureDefaultUsesNativeWire(t *testing.T) {
	value := 0.7
	rules := map[string]models.TextTemperatureRule{wireGeminiText: {Default: &value, Required: true}}
	body := map[string]json.RawMessage{"generationConfig": json.RawMessage(`{"maxOutputTokens":100}`)}
	if err := validateTextTemperature(TextGemini, body, rules); err != nil {
		t.Fatal(err)
	}
	config, err := geminiConfig(body)
	if err != nil || string(config["temperature"]) != "0.7" || string(config["maxOutputTokens"]) != "100" || body["temperature"] != nil {
		t.Fatalf("incorrect native temperature: %s (%v)", body["generationConfig"], err)
	}
}

func TestConfiguredTemperatureRejectsOnlyOnConfiguredProtocol(t *testing.T) {
	lo, hi := .2, .8
	rules := map[string]models.TextTemperatureRule{wireOpenAIChat: {Minimum: &lo, Maximum: &hi, Required: true}}
	body := map[string]json.RawMessage{"temperature": json.RawMessage(`0.9`), "reasoning_effort": json.RawMessage(`"high"`)}
	if validateTextTemperature(TextOpenAI, body, rules) == nil {
		t.Fatal("out of configured range accepted")
	}
	if err := validateTextTemperature(TextResponses, body, rules); err != nil {
		t.Fatal(err)
	}
	body["temperature"] = json.RawMessage(`0.5`)
	if err := validateTextTemperature(TextOpenAI, body, rules); err != nil || string(body["reasoning_effort"]) != `"high"` {
		t.Fatalf("valid configured field or unrelated field lost: %v, %v", err, body)
	}
	delete(body, "temperature")
	if validateTextTemperature(TextOpenAI, body, rules) == nil {
		t.Fatal("missing required field accepted")
	}
}
