package models

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestPublishedTextConfigurationNarrowsDiscoveryAndFreezesLimits(t *testing.T) {
	base := []byte(`{"text_wire_protocols":["openai_chat","openai_responses"],"activation_max_output_tokens":4096,"aicost_billing":{"group":"p"}}`)
	version := []byte(`{"schema_version":1,"capabilities":[{"id":"text_responses","adapter":"openai_responses","parameters":[{"name":"max_output_tokens","type":"integer","maximum":1024}]}]}`)
	frozen, err := freezeTextConfiguration(base, 7, version)
	if err != nil {
		t.Fatal(err)
	}
	m := PublicModel{Capability: "text", API: apiCapabilities("text", frozen)}
	projectPublicCapabilities(&m, frozen, false)
	if m.MaxOutputTokens != 1024 || len(m.API) != 1 || m.API[0].Protocol != "openai_responses" {
		t.Fatalf("unexpected public projection %+v", m)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(frozen, &fields) != nil || string(fields["platform_text_config_version"]) != "7" || string(fields["aicost_billing"]) != `{"group":"p"}` {
		t.Fatalf("incorrect frozen contract %s", frozen)
	}
	if len(apiCapabilities("text", base)) < 2 {
		t.Fatal("legacy contract changed")
	}
}

func TestPublishedTextConfigurationUsesSavedNativeRoutes(t *testing.T) {
	spec := json.RawMessage(`{"schema_version":1,"capabilities":[
		{"id":"text_gemini","adapter":"gemini_text"},
		{"id":"text_responses","adapter":"openai_responses"},
		{"id":"text_claude","adapter":"claude_messages"},
		{"id":"text_chat","adapter":"openai_chat"}
	]}`)
	for _, tc := range []struct{ name, base string }{
		{"catalog only advertises Messages", `{"text_wire_protocols":["anthropic_messages"],"activation_max_output_tokens":4096}`},
		{"legacy single wire", `{"text_wire_protocol":"openai_responses","activation_max_output_tokens":4096}`},
		{"no wire hints", `{"activation_max_output_tokens":4096}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := preparedActivation{}
			p.Activation.Capability = "text"
			p.Activation.UpstreamModel = "claude-haiku-5-5"
			p.Activation.Constraints = []byte(tc.base)
			if err := (textPublicationConfig{Required: true, Version: 3, Spec: spec}).apply(&p); err != nil {
				t.Fatal(err)
			}
			frozen := p.Activation.Constraints
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(frozen, &fields); err != nil {
				t.Fatal(err)
			}
			if fields["text_wire_protocol"] != nil || string(fields["text_wire_protocols"]) != `["openai_chat","anthropic_messages","openai_responses","gemini_generate_content"]` {
				t.Fatalf("wrong frozen wire flags: %s", frozen)
			}
			if string(fields["activation_max_output_tokens"]) != "4096" || string(fields["platform_text_config_version"]) != "3" {
				t.Fatalf("wrong frozen version or limits: %s", frozen)
			}
			var routes []string
			for _, route := range apiCapabilities("text", frozen) {
				if route.Mode != "native" {
					t.Fatalf("configured route is not native: %+v", route)
				}
				routes = append(routes, route.Endpoint)
			}
			if !slices.Equal(routes, []string{"/v1/chat/completions", "/v1/messages", "/v1/responses",
				"/v1beta/models/{id}:generateContent", "/v1beta/models/{id}:streamGenerateContent?alt=sse"}) {
				t.Fatalf("wrong published routes: %v", routes)
			}
		})
	}
}

func TestPublishedTextConfigurationRequiresSafeGeminiModelPath(t *testing.T) {
	p := preparedActivation{}
	p.Activation.Capability = "text"
	p.Activation.UpstreamModel = "vendor/model"
	p.Activation.Constraints = []byte(`{"activation_max_output_tokens":4096}`)
	gemini := json.RawMessage(`{"schema_version":1,"capabilities":[{"id":"text_gemini","adapter":"gemini_text"}]}`)
	chat := json.RawMessage(`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat"}]}`)
	if err := (textPublicationConfig{Version: 1, Spec: gemini}).apply(&p); err == nil {
		t.Fatal("accepted a Gemini model ID containing a path delimiter")
	}
	if err := (textPublicationConfig{Version: 1, Spec: chat}).apply(&p); err != nil {
		t.Fatalf("the Gemini path restriction must not apply to the model ID in a Chat request body: %v", err)
	}
}

func TestPublishedTextDefaultIsIndependentOfTheLimit(t *testing.T) {
	base := []byte(`{"text_wire_protocols":["openai_chat"],"activation_max_output_tokens":4096}`)
	config := func(value string) []byte {
		return []byte(`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat","parameters":[{"name":"max_output_tokens","type":"integer","maximum":256,"default":` + value + `}]}]}`)
	}
	frozen, err := freezeTextConfiguration(base, 2, config("64"))
	if err != nil {
		t.Fatal(err)
	}
	item := PublicModel{Capability: "text", API: apiCapabilities("text", frozen)}
	projectPublicCapabilities(&item, frozen, false)
	got, _ := json.Marshal(item.Parameters["max_output_tokens"])
	if item.MaxOutputTokens != 256 || string(got) != `{"default":64,"maximum":256}` {
		t.Fatalf("published: %+v", item)
	}
	for _, invalid := range []string{"0", "257", "null", "1.5"} {
		if _, err := freezeTextConfiguration(base, 2, config(invalid)); err == nil {
			t.Fatalf("accepted invalid default %s", invalid)
		}
	}
}

func TestPublishedTextConfigurationRejectsNonExecutableChanges(t *testing.T) {
	base := []byte(`{"text_wire_protocols":["openai_chat"],"activation_max_output_tokens":4096}`)
	for _, raw := range []string{
		`{"schema_version":1,"capabilities":[]}`,
		`{"schema_version":1,"capabilities":[{"id":"text_responses","adapter":"openai_chat"}]}`,
		`{"schema_version":1,"capabilities":[{"id":"text_other","adapter":"openai_chat"}]}`,
		`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat"},{"id":"text_chat","adapter":"openai_chat"}]}`,
		`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat","parameters":[{"name":"max_output_tokens","type":"integer","maximum":8192}]}]}`,
		`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat","inputs":[{"name":"images"}]}]}`,
		`{"schema_version":1,"capabilities":[{"id":"text_gemini","adapter":"gemini_text","inputs":[{"name":"images","max_count":2,"max_bytes":4096,"mime_types":["image/png"]}]}]}`,
	} {
		if _, err := freezeTextConfiguration(base, 1, []byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestPublishedTextConfigurationProjectsTemperatureOnlyForSelectedWire(t *testing.T) {
	base := []byte(`{"activation_max_output_tokens":4096}`)
	config := []byte(`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat","parameters":[{"name":"temperature","type":"number","minimum":0.2,"maximum":0.8}]},{"id":"text_responses","adapter":"openai_responses"}]}`)
	frozen, err := freezeTextConfiguration(base, 1, config)
	var result struct {
		Rules map[string]TextTemperatureRule `json:"platform_text_temperature"`
	}
	if err != nil || json.Unmarshal(frozen, &result) != nil || len(result.Rules) != 1 || !result.Rules["openai_chat"].Accepts(.5) || result.Rules["openai_chat"].Accepts(.9) {
		t.Fatalf("configured temperature missing or invalid: %s (%v)", frozen, err)
	}
}

func TestLegacyTextImageLimitsStayPrivateToExecution(t *testing.T) {
	base := []byte(`{"text_wire_protocols":["openai_responses"],"activation_max_output_tokens":4096}`)
	config := []byte(`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat","inputs":[{"name":"images","max_count":2,"max_bytes":4096,"mime_types":["image/png"]}]},{"id":"text_responses","adapter":"openai_responses"}]}`)
	frozen, err := freezeTextConfiguration(base, 1, config)
	if err != nil {
		t.Fatal(err)
	}
	routes := apiCapabilities("text", frozen)
	if len(routes) != 2 || routes[0].Protocol != "openai_chat" || routes[1].Protocol != "openai_responses" {
		t.Fatalf("wrong public routes: %+v", routes)
	}
	public, err := json.Marshal(routes)
	if err != nil || strings.Contains(string(public), "text_image_input") || !strings.Contains(string(frozen), `"platform_text_images"`) {
		t.Fatalf("legacy configured image rules must remain private; public %s, frozen %s (%v)", public, frozen, err)
	}
}

func TestTextPublicationReadinessMatchesImmutablePriceBinding(t *testing.T) {
	base := []byte(`{"text_wire_protocols":["openai_chat"],"activation_max_output_tokens":4096}`)
	spec := json.RawMessage(`{"schema_version":1,"capabilities":[{"id":"text_chat","adapter":"openai_chat"}]}`)
	for _, tc := range []struct {
		config textPublicationConfig
		ready  bool
	}{
		{textPublicationConfig{Version: 2, Spec: spec}, true},
		{textPublicationConfig{Version: 2, Spec: spec, Existing: true, ExistingVersion: "2"}, true},
		{textPublicationConfig{Version: 2, Spec: spec, Existing: true, ExistingVersion: "1"}, false},
		{textPublicationConfig{Version: 2, Spec: spec, Existing: true, ExistingVersion: "1", Independent: true}, true},
		{textPublicationConfig{Version: 2, Spec: spec, Existing: true}, false},
		{textPublicationConfig{Existing: true}, true},
	} {
		p := preparedActivation{}
		p.Activation.Capability = "text"
		p.Activation.Constraints = base
		if err := tc.config.apply(&p); (err == nil) != tc.ready {
			t.Fatalf("version %d existing=%v/%q readiness: %v", tc.config.Version, tc.config.Existing, tc.config.ExistingVersion, err)
		}
	}
}
