package modeltemplate

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"ai-drama-studio-server/internal/models"
)

// CatalogSuggestion is operator-only evidence and a starting point for an
// editable draft. It is not a publication or execution contract.
type CatalogSuggestion struct {
	SnapshotID     string              `json:"snapshot_id"`
	CatalogVersion string              `json:"catalog_version"`
	ParserVersion  string              `json:"parser_version"`
	ModelType      string              `json:"model_type"`
	Capabilities   []Capability        `json:"capabilities"`
	Bindings       []SuggestionBinding `json:"bindings"`
	Issues         []string            `json:"issues"`
	Description    string              `json:"description,omitempty"`
	ParameterHints map[string][]string `json:"parameter_hints,omitempty"`
	OfficialSpecs  []OfficialSpec      `json:"official_specs,omitempty"`
	modelMissing   bool
}

type SuggestionBinding struct {
	TemplateID    string   `json:"template_id"`
	Source        string   `json:"source"`
	Status        string   `json:"status"`
	Path          string   `json:"path"`
	Required      []string `json:"required"`
	Optional      []string `json:"optional"`
	ContentTypes  []string `json:"content_types"`
	CapabilityIDs []string `json:"capability_ids"`
}

// SuggestFromCatalog accepts the raw payload of an already authorized snapshot.
// Never fall back to another snapshot or guess capabilities from a model name.
func SuggestFromCatalog(snapshotID, model string, payload []byte) (CatalogSuggestion, error) {
	if err := validateModelID(model); err != nil {
		return CatalogSuggestion{}, err
	}
	snapshot, err := models.ImportAICostSnapshot(bytes.TrimSpace(payload), models.AICostPrimaryScope, time.Now())
	if err != nil {
		return CatalogSuggestion{}, ErrStorage
	}
	return SuggestFromSnapshot(snapshotID, model, snapshot)
}

// SuggestFromSnapshot allows a catalog-wide import to parse the snapshot once.
func SuggestFromSnapshot(snapshotID, model string, snapshot models.Snapshot) (CatalogSuggestion, error) {
	if err := validateModelID(model); err != nil {
		return CatalogSuggestion{}, err
	}
	report := snapshot.RequestAssociations
	out := CatalogSuggestion{SnapshotID: snapshotID, CatalogVersion: report.CatalogVersion, ParserVersion: report.ParserVersion, ModelType: models.DraftModelType(snapshot.Models[model]),
		Capabilities: []Capability{}, Bindings: []SuggestionBinding{}, Issues: []string{}}
	for _, association := range report.Models {
		if association.ModelID == model {
			out.fill(association, report.Templates)
			out.applyOfficialBaseline(model)
			if err := Validate(Template{SchemaVersion: SchemaVersion, ModelID: model, Capabilities: out.Capabilities}); err != nil {
				return CatalogSuggestion{}, ErrStorage
			}
			return out, nil
		}
	}
	out.Issues = append(out.Issues, "catalog_model_missing")
	out.modelMissing = true
	return out, nil
}

func (s *CatalogSuggestion) fill(association models.ModelRequestAssociation, templates map[string]models.RequestTemplate) {
	s.Description, s.ParameterHints = association.Description, association.ParameterHints
	s.Issues = append(s.Issues, association.Issues...)
	if len(association.Bindings) == 0 {
		s.Issues = append(s.Issues, "no_request_binding")
	}
	seen := map[string]int{}
	for _, binding := range association.Bindings {
		wire := templates[binding.TemplateID]
		evidence := SuggestionBinding{TemplateID: binding.TemplateID, Source: binding.Source, Status: binding.Status,
			Path:     strings.ReplaceAll(wire.Path, "{model}", url.PathEscape(association.ModelID)),
			Required: append([]string{}, wire.Required...), Optional: append([]string{}, wire.Optional...),
			ContentTypes: append([]string{}, wire.ContentTypes...), CapabilityIDs: []string{}}
		if canPrefill(binding, association.Issues) {
			for _, c := range capabilitiesForBinding(binding.TemplateID, association, wire) {
				route, err := ResolveRoute(c, association.ModelID)
				if err != nil || route.Path != evidence.Path || route.Method != wire.Method || !allowsCapability(s.ModelType, association.ModelID, c.ID) {
					continue
				}
				if index, exists := seen[c.ID]; exists {
					prior := s.Capabilities[index]
					if c.ID != "image_generation" || c.Adapter != prior.Adapter || (len(c.Inputs) == 0) == (len(prior.Inputs) == 0) {
						continue
					}
					// Combine the separately declared OpenAI image routes. Keep
					// the generation parameters and make the edit input optional.
					if len(c.Inputs) != 0 {
						prior.Inputs = c.Inputs
					} else {
						prior.Parameters = c.Parameters
					}
					prior.Inputs[0].Required = false
					s.Capabilities[index] = prior
				} else {
					seen[c.ID] = len(s.Capabilities)
					s.Capabilities = append(s.Capabilities, c)
				}
				evidence.CapabilityIDs = append(evidence.CapabilityIDs, c.ID)
			}
		}
		if len(evidence.CapabilityIDs) == 0 {
			s.Issues = append(s.Issues, "binding_requires_review:"+binding.TemplateID)
		}
		s.Bindings = append(s.Bindings, evidence)
	}
}

func canPrefill(b models.RequestBinding, issues []string) bool {
	switch b.Status {
	case "verified", "documented", "family_documented":
		// These overrides do not depend on the directory's mislabeled endpoints.
		return true
	case "declared":
		tag := map[string]string{"chat": "openai", "responses": "openai-response", "claude": "anthropic", "gemini": "gemini", "image_generate": "image-generation", "image_edit": "image-edit", "video": "openai-video"}[b.TemplateID]
		if tag == "" {
			return false
		}
		for _, issue := range issues {
			if issue == "missing_endpoint_mapping:"+tag || issue == "endpoint_mapping_changed:"+tag {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func capabilitiesForBinding(templateID string, association models.ModelRequestAssociation, wire models.RequestTemplate) []Capability {
	model := association.ModelID
	preset := make(map[string]Capability)
	for _, c := range Presets() {
		preset[c.ID] = c
	}
	base := func(id string) Capability {
		c := preset[id]
		// Manual presets have sample choices. Only copy necessary protocol
		// fields; optional wire fields and prose/negations stay in evidence.
		c.Parameters = []Field{{Name: "prompt", Label: "提示词", Type: "text"}}
		return c
	}
	verifiedChoice := func(name, label, value string) Field {
		valueJSON, _ := json.Marshal(value)
		return Field{Name: name, Label: label, Type: "enum", Options: []string{value}, Default: valueJSON}
	}
	switch templateID {
	case "chat", "responses", "gemini":
		return []Capability{base("text_" + templateID)}
	case "claude":
		c := base("text_claude")
		// Claude Messages requires max_tokens, but the per-model ceiling is unknown.
		c.Parameters = append(c.Parameters, Field{Name: "max_output_tokens", Label: "最大输出 Token 数", Type: "integer"})
		return []Capability{c}
	case "image_generate":
		c := base("image_generation")
		if shape := association.VerifiedImage; shape != nil {
			c.Parameters = append(c.Parameters, verifiedChoice("size", "尺寸", shape.Size))
		}
		return []Capability{c}
	case "image_edit":
		c := base("image_generation")
		c.Inputs = []MediaInput{starterImageInput(true)}
		return []Capability{c}
	case "gemini_image":
		generate := base("image_generation")
		generate.Adapter = "gemini_image"
		if shape := association.VerifiedImage; shape != nil {
			generate.Parameters = append(generate.Parameters, verifiedChoice("size", "尺寸", shape.Size), verifiedChoice("aspect_ratio", "比例", shape.AspectRatio))
			return []Capability{generate} // A successful prompt-only request does not verify edit.
		}
		generate.Inputs = []MediaInput{starterImageInput(false)}
		return []Capability{generate}
	case "video":
		c := base("video_generation")
		if shape := association.VerifiedVideo; shape != nil {
			duration, _ := json.Marshal(shape.DurationSeconds)
			c.Parameters = append(c.Parameters,
				// The successful duration is a starting value, not a guessed min/max.
				Field{Name: "duration_seconds", Label: "时长（秒）", Type: "integer", Default: duration},
				verifiedChoice("resolution", "分辨率", shape.Resolution),
				verifiedChoice("aspect_ratio", "比例", shape.AspectRatio))
			return []Capability{c}
		}
		// A prose hint can suggest a form field, never an allowed value, bound,
		// default, or required input. The original text stays visible for review.
		for _, candidate := range []struct {
			hint  string
			field Field
		}{
			{"duration", Field{Name: "duration_seconds", Label: "时长（秒）", Type: "integer"}},
			{"resolution", Field{Name: "resolution", Label: "分辨率", Type: "text"}},
			{"aspect_ratio", Field{Name: "aspect_ratio", Label: "比例", Type: "text"}},
		} {
			if len(association.ParameterHints[candidate.hint]) > 0 {
				c.Parameters = append(c.Parameters, candidate.field)
			}
		}
		return []Capability{c}
	case "upscale":
		c := preset["video_upscale"]
		var documented struct {
			FPS struct {
				Enum    []float64       `json:"enum"`
				Default json.RawMessage `json:"default"`
			} `json:"fps"`
		}
		if !strings.HasPrefix(model, "火山-超分-") || len(c.Parameters) != 2 || json.Unmarshal(wire.Constraints, &documented) != nil || len(documented.FPS.Enum) == 0 {
			return nil
		}
		// The resolver binds only the two exact documented models to upscale.
		c.Parameters[0].Options = []string{strings.TrimPrefix(model, "火山-超分-")}
		c.Parameters[1].AllowedValues = documented.FPS.Enum
		c.Parameters[1].Default = documented.FPS.Default
		c.Inputs[0].MaxBytes = 80_000_000 // 80 MB in the two exact model descriptions.
		return []Capability{c}
	default:
		// MJ interaction/operation options have no corresponding draft adapter.
		return nil
	}
}
