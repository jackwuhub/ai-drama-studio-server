package models

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// RequestAssociationVersion versions derived rules independently of upstream snapshots.
const RequestAssociationVersion = "2026-12-20.1"

//go:embed request_templates.json
var requestTemplatesJSON []byte

// RequestTemplate contains protocol candidates, not a guarantee of model support.
type RequestTemplate struct {
	Path         string            `json:"path"`
	Method       string            `json:"method"`
	Origin       string            `json:"origin"`
	Mode         string            `json:"mode"`
	Required     []string          `json:"required"`
	Optional     []string          `json:"optional"`
	ContentTypes []string          `json:"content_types"`
	Docs         string            `json:"docs"`
	Headers      map[string]string `json:"headers,omitempty"`
	Constraints  json.RawMessage   `json:"constraints,omitempty"`
	FieldScope   string            `json:"field_scope"`
}

type RequestBinding struct {
	TemplateID string `json:"template_id"`
	Method     string `json:"method"`
	URL        string `json:"url"`
	Source     string `json:"source"`
	Status     string `json:"status"`
}

type ModelRequestAssociation struct {
	ParameterHints map[string][]string `json:"parameter_hints,omitempty"` // Unverified prose, never execution limits.
	ModelID        string              `json:"model_id"`
	CatalogType    string              `json:"catalog_type"`
	Bindings       []RequestBinding    `json:"bindings"`
	Issues         []string            `json:"issues"`
	Description    string              `json:"description,omitempty"`
	VerifiedVideo  *VerifiedVideoShape `json:"verified_video,omitempty"`
	VerifiedImage  *VerifiedImageShape `json:"verified_image,omitempty"`
	// Preserve the source for audit. Prose constraints are never made executable.
	BillingMode       string          `json:"billing_mode,omitempty"`
	BillingExpression json.RawMessage `json:"billing_expr,omitempty"`
}

// Verified shapes describe previously successful requests, not complete ranges.
// They are application evidence, never populated from catalog prose or JSON hints.
type VerifiedVideoShape struct {
	Resolution      string `json:"resolution"`
	AspectRatio     string `json:"aspect_ratio"`
	DurationSeconds int    `json:"duration_seconds"`
}

type VerifiedImageShape struct {
	Size        string `json:"size"`
	AspectRatio string `json:"aspect_ratio,omitempty"`
}

type RequestAssociationSummary struct {
	Models      int `json:"models"`
	Bindings    int `json:"bindings"`
	Unresolved  int `json:"unresolved"`
	NeedsReview int `json:"needs_review"`
}

type RequestAssociationReport struct {
	ParserVersion  string                     `json:"parser_version"`
	CatalogVersion string                     `json:"catalog_version"`
	Templates      map[string]RequestTemplate `json:"templates"`
	Models         []ModelRequestAssociation  `json:"models"`
	Summary        RequestAssociationSummary  `json:"summary"`
}

type catalogEndpoint struct {
	Path   string `json:"path"`
	Method string `json:"method"`
}

// ParseAICostRequestAssociations derives suggestions from a validated snapshot.
// It never publishes models, fetches URLs, or changes execution contracts.
// Unknown endpoints remain review items; paths always come from our registry.
func ParseAICostRequestAssociations(snapshot Snapshot) (RequestAssociationReport, error) {
	var templates map[string]RequestTemplate
	if err := json.Unmarshal(requestTemplatesJSON, &templates); err != nil {
		return RequestAssociationReport{}, err
	}
	var envelope struct {
		Data struct {
			Endpoints map[string]catalogEndpoint `json:"supported_endpoint"`
		} `json:"data"`
	}
	if err := json.Unmarshal(snapshot.Payload, &envelope); err != nil {
		return RequestAssociationReport{}, err
	}
	report := RequestAssociationReport{ParserVersion: RequestAssociationVersion,
		CatalogVersion: snapshot.CatalogVersion, Templates: templates,
		Models: make([]ModelRequestAssociation, 0, len(snapshot.Models))}
	ids := make([]string, 0, len(snapshot.Models))
	for id := range snapshot.Models {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		var spec struct {
			Type        string          `json:"model_type"`
			Tags        []string        `json:"supported_endpoint_types"`
			Description string          `json:"description"`
			BillingMode string          `json:"billing_mode"`
			BillingExpr json.RawMessage `json:"billing_expr"`
		}
		item := ModelRequestAssociation{ModelID: id, Bindings: []RequestBinding{}, Issues: []string{}}
		if err := json.Unmarshal(snapshot.Models[id], &spec); err != nil {
			item.Issues = append(item.Issues, "invalid_model_fields")
		} else {
			item.CatalogType, item.Description = spec.Type, spec.Description
			item.ParameterHints = descriptionParameterHints(spec.Description)
			item.BillingMode, item.BillingExpression = spec.BillingMode, spec.BillingExpr
			var wireSpec aicostModelSpec
			wireSpecOK := json.Unmarshal(snapshot.Models[id], &wireSpec) == nil
			add := func(template, source, status string) {
				for _, b := range item.Bindings {
					if b.TemplateID == template {
						return
					}
				}
				t := templates[template]
				item.Bindings = append(item.Bindings, RequestBinding{template, "POST",
					t.Origin + strings.ReplaceAll(t.Path, "{model}", url.PathEscape(id)), source, status})
			}
			switch {
			case id == "kling-4.5-1080p":
				add("video", "verified_request_failed", "candidate")
				item.Issues = append(item.Issues, "video_resolution_verification_failed")
			case wireSpecOK && wireSpec.verifiedVideoWire():
				_, resolution := verifiedVideoSpec(id)
				seconds := 5
				if id == "KL-magi-2-1080p-2" {
					seconds = 4
				}
				item.VerifiedVideo = &VerifiedVideoShape{Resolution: resolution, AspectRatio: "16:9", DurationSeconds: seconds}
				add("video", "verified_prompt_only_request", "verified")
			case wireSpecOK && wireSpec.verifiedImageWire():
				if id == "gemini-nano-banana-2.1" {
					item.VerifiedImage = &VerifiedImageShape{Size: "1K", AspectRatio: "1:1"}
					add("gemini_image", "verified_prompt_only_request", "verified")
				} else {
					item.VerifiedImage = &VerifiedImageShape{Size: verifiedOpenAIImageSize(id)}
					add("image_generate", "verified_prompt_only_request", "verified")
				}
			case strings.HasPrefix(id, "火山-超分-") && (id == "火山-超分-720p" || id == "火山-超分-1080p"):
				add("upscale", "video-upscale", "documented")
			case id == "gpt-image-mj":
				add("mj_generate", "gpt-image-mj", "documented")
				add("mj_edit", "gpt-image-mj", "documented")
			case id == "gemini-3-pro-image-preview" || id == "gemini-3.1-flash-image-preview":
				add("gemini_image", "image", "documented")
			case id == "gpt-image-2.6-sunburst":
				add("image_generate", "image:gif", "documented")
			case spec.Type == "video":
				source, status := "model_type:video", "candidate"
				for _, tag := range spec.Tags {
					if tag == "openai-video" {
						source, status = "supported_endpoint_types", "declared"
					}
				}
				if status == "candidate" {
					low := strings.ToLower(id)
					if strings.HasPrefix(low, "seedance") || strings.HasPrefix(low, "wan3.0-") || strings.HasPrefix(low, "minimax-h3") {
						source, status = "seedance:video-family", "family_documented"
					}
				}
				add("video", source, status)
				if status != "declared" {
					item.Issues = append(item.Issues, "video_endpoint_override_requires_review")
				}
			default:
				for _, tag := range spec.Tags {
					template := requestTemplateForTag(tag)
					if template == "" {
						item.Issues = append(item.Issues, "unknown_endpoint:"+tag)
						continue
					}
					status := "declared"
					mediaName := strings.HasPrefix(id, "gpt-image-") || strings.HasPrefix(id, "gemini-nano-banana") || strings.HasPrefix(id, "seedream-") || id == "KL-magi-2-1080p-2"
					if spec.Type == "language" && mediaName && (tag == "openai" || tag == "gemini") {
						status = "candidate"
						item.Issues = append(item.Issues, "media_protocol_conflict")
					}
					if spec.Type == "image" && tag != "image-edit" && tag != "image-generation" {
						status = "candidate"
						item.Issues = append(item.Issues, "image_protocol_requires_review")
					}
					add(template, "supported_endpoint_types", status)
				}
				if id == "KL-magi-2-1080p-2" {
					add("video", "model_description", "candidate")
				}
			}
			// A verified/documented generation route must not hide a separately
			// declared edit route for the same OpenAI-compatible image model.
			if (item.VerifiedImage != nil && id != "gemini-nano-banana-2.1") || id == "gpt-image-2.6-sunburst" {
				for _, tag := range spec.Tags {
					if tag == "image-edit" {
						add("image_edit", "supported_endpoint_types", "declared")
						break
					}
				}
			}
			// Check declared paths for changes, but never trust a new upstream path
			// as an executable URL. Gemini's catalog value is a sample model path.
			for _, tag := range spec.Tags {
				template := requestTemplateForTag(tag)
				endpoint, ok := envelope.Data.Endpoints[tag]
				if !ok {
					item.Issues = append(item.Issues, "missing_endpoint_mapping:"+tag)
					continue
				}
				if template == "" {
					continue
				}
				expected := templates[template].Path
				pathOK := endpoint.Path == expected
				if tag == "gemini" {
					pathOK = strings.HasPrefix(endpoint.Path, "/v1beta/models/") &&
						strings.HasSuffix(endpoint.Path, ":generateContent") &&
						!strings.ContainsAny(endpoint.Path, "?#") && !strings.Contains(endpoint.Path, "..")
				}
				if endpoint.Method != "POST" || !pathOK {
					item.Issues = append(item.Issues, "endpoint_mapping_changed:"+tag)
				}
			}
		}
		if len(item.Bindings) == 0 {
			report.Summary.Unresolved++
		}
		if len(item.Issues) > 0 {
			report.Summary.NeedsReview++
		}
		report.Summary.Bindings += len(item.Bindings)
		report.Models = append(report.Models, item)
	}
	report.Summary.Models = len(report.Models)
	return report, nil
}

func requestTemplateForTag(tag string) string {
	return map[string]string{"openai": "chat", "anthropic": "claude", "gemini": "gemini",
		"openai-response": "responses", "image-generation": "image_generate",
		"image-edit": "image_edit", "openai-video": "video"}[tag]
}

// Patterns extract evidence text only. Negations and cross-field conditions stay
// in Description; no hint is promoted into an allowed value or a hard limit.
var associationHintPatterns = map[string]*regexp.Regexp{
	"duration":         regexp.MustCompile(`[0-9]+\s*[-~–至]\s*[0-9]+\s*(秒|s)`),
	"resolution":       regexp.MustCompile(`(?i)(480|720|768|1080|1440|2160)\s*p|[1248]\s*k`),
	"aspect_ratio":     regexp.MustCompile(`[0-9]{1,2}:[0-9]{1,2}`),
	"reference_images": regexp.MustCompile(`[0-9]+\s*(张|个)?\s*(参考)?(图片|图)`),
	"reference_audios": regexp.MustCompile(`[0-9]+\s*(段|个)?\s*(参考)?(音频|音)`),
	"reference_videos": regexp.MustCompile(`[0-9]+\s*(段|个)?\s*(参考)?(视频|视)`),
}

func descriptionParameterHints(description string) map[string][]string {
	out := map[string][]string{}
	for field, pattern := range associationHintPatterns {
		for _, match := range pattern.FindAllString(description, -1) {
			duplicate := false
			for _, existing := range out[field] {
				if match == existing {
					duplicate = true
					break
				}
			}
			if !duplicate {
				out[field] = append(out[field], match)
			}
		}
	}
	return out
}
