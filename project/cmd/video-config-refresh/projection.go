package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/videoduration"
)

type projection struct {
	Revision  int64                              `json:"revision"`
	Endpoint  string                             `json:"endpoint,omitempty"`
	Modes     []string                           `json:"modes"`
	Inputs    []string                           `json:"input_names"`
	Uploads   map[string]models.VideoUploadInput `json:"uploads,omitempty"`
	Prompt    string                             `json:"prompt,omitempty"`
	PriceRule string                             `json:"public_price_rule"`
	MaxPoints string                             `json:"max_points"`
}

type videoContract struct {
	PublicationOnly bool                               `json:"publication_only"`
	Upscale         string                             `json:"video_upscale"`
	LegacyImage     bool                               `json:"video_reference_image"`
	Sources         map[string]uint                    `json:"raw_video_sources"`
	Uploads         map[string]models.VideoUploadInput `json:"platform_video_uploads"`
	Prompt          string                             `json:"platform_video_prompt"`
	MediaRevision   int64                              `json:"platform_media_config_version"`
	Quote           struct {
		Parameters map[string]pricing.ParameterSpec `json:"parameters"`
	} `json:"quote_contract"`
}

func isImageSlot(name string) bool {
	return slices.Contains([]string{"image", "images", "reference_images", "start_frame", "end_frame"}, name)
}

func eligible(current models.CurrentConfiguration) ([]models.VideoUploadInput, error) {
	var frozen map[string]json.RawMessage
	var legacy videoContract
	if current.Revision < 1 || current.EndpointType != "video_generation" || !current.HasPublicationContract() ||
		json.Unmarshal(current.ExecutionConstraints, &frozen) != nil || json.Unmarshal(current.ExecutionConstraints, &legacy) != nil || legacy.PublicationOnly {
		return nil, errors.New("no executable current video publication contract")
	}
	if _, exists := frozen["video_upscale"]; exists {
		return nil, errors.New("video upscale is not supported")
	}
	if _, exists := frozen["platform_video_uploads"]; exists {
		return nil, errors.New("current contract already contains platform_video_uploads")
	}
	var saved struct {
		SchemaVersion int `json:"schema_version"`
		Capabilities  []struct {
			ID, Adapter string
			Inputs      []models.VideoUploadInput
		}
	}
	if json.Unmarshal(current.Specification, &saved) != nil || saved.SchemaVersion != 1 || len(saved.Capabilities) != 1 {
		return nil, errors.New("no saved ordinary video template")
	}
	capability := saved.Capabilities[0]
	if capability.Adapter != "aicost_video" || !slices.Contains([]string{"video_generation", "video_image_to_video", "video_to_video"}, capability.ID) {
		return nil, errors.New("no saved ordinary video template")
	}
	seen := make(map[string]bool)
	for _, input := range capability.Inputs {
		if !input.Valid() || seen[input.Name] {
			return nil, errors.New("invalid or duplicate saved upload slot")
		}
		seen[input.Name] = true
	}
	if !slices.ContainsFunc(capability.Inputs, func(input models.VideoUploadInput) bool { return isImageSlot(input.Name) }) {
		return nil, errors.New("no saved image upload slot")
	}
	return capability.Inputs, nil
}

func compareProjection(current, next models.CurrentConfiguration, saved []models.VideoUploadInput) change {
	before, _, old := summarize(current)
	next.Revision = current.Revision + 1
	after, contract, newFields := summarize(next)
	entry := change{Before: before, After: after, ChangedFields: make([]string, 0)}
	block := func(name string) { entry.ApplyBlockers = append(entry.ApplyBlockers, name) }
	if current.OfferingID != next.OfferingID {
		block("offering_id")
	}
	if !equalJSON(current.Specification, next.Specification) {
		block("specification")
	}
	if !equalJSON(current.UpstreamReference, next.UpstreamReference) {
		block("upstream_reference")
	}
	if !equalJSON(current.PricingRule, next.PricingRule) {
		block("pricing_rule")
	}
	if current.BillingUnit != next.BillingUnit {
		block("billing_unit")
	}
	if current.VerifiedChannelScope != next.VerifiedChannelScope {
		block("verified_channel_scope")
	}
	if current.EndpointType != next.EndpointType {
		block("endpoint_type")
	}
	if current.MaxPoints != next.MaxPoints {
		block("max_points")
	}
	if current.PublicPriceRule != next.PublicPriceRule {
		block("public_price_rule")
	}
	if after.Endpoint != "/v1/videos" || contract.MediaRevision != next.Revision || len(newFields["video_reference_image"]) != 0 ||
		len(newFields["video_image_field"]) != 0 || !reflectsSavedUploads(saved, after.Uploads) {
		block("missing or inconsistent configured video image upload route")
	}
	if !equalJSON(current.PublicParameters, next.PublicParameters) {
		entry.ChangedFields = append(entry.ChangedFields, "public_parameters")
	}
	for _, key := range changedKeys(old, newFields) {
		path := "execution_constraints." + key
		if key == "quote_contract" {
			previousQuote, prevErr := jsonObject(old[key])
			nextQuote, nextErr := jsonObject(newFields[key])
			if prevErr != nil || nextErr != nil {
				block(path)
				entry.ChangedFields = append(entry.ChangedFields, path)
				continue
			}
			for _, field := range changedKeys(previousQuote, nextQuote) {
				entry.ChangedFields = append(entry.ChangedFields, path+"."+field)
				if field != "parameters" && field != "parameter_pairs" {
					block(path + "." + field)
				}
			}
			continue
		}
		entry.ChangedFields = append(entry.ChangedFields, path)
		switch key {
		case "platform_video_uploads", "raw_video_sources", "video_reference_image", "video_image_field", "media_input_transport",
			"platform_video_prompt", "platform_video_prompt_default", "platform_media_config_version":
		default:
			block(path)
		}
	}
	return entry
}

func sameConfigContents(a, b models.CurrentConfiguration) bool {
	return a.OfferingID == b.OfferingID && a.BillingUnit == b.BillingUnit && a.VerifiedChannelScope == b.VerifiedChannelScope &&
		a.EndpointType == b.EndpointType && a.PublicPriceRule == b.PublicPriceRule && a.MaxPoints == b.MaxPoints &&
		equalJSON(a.Specification, b.Specification) && equalJSON(a.UpstreamReference, b.UpstreamReference) && equalJSON(a.PricingRule, b.PricingRule) &&
		equalJSON(a.ExecutionConstraints, b.ExecutionConstraints) && equalJSON(a.PublicParameters, b.PublicParameters)
}

func reflectsSavedUploads(saved []models.VideoUploadInput, uploads map[string]models.VideoUploadInput) bool {
	if len(saved) == 0 || len(saved) != len(uploads) {
		return false
	}
	// The configured projector may spell the generic images slot with the
	// supplier's reference_images field. No other rename is permitted.
	seen := make(map[string]bool)
	for _, slot := range saved {
		if _, found := uploads[slot.Name]; !found && slot.Name == "images" {
			slot.Name = "reference_images"
		}
		if seen[slot.Name] || !reflect.DeepEqual(uploads[slot.Name], slot) {
			return false
		}
		seen[slot.Name] = true
	}
	return true
}

// Mirror ordinary video public route/mode derivation using the frozen JSON;
// the models package does not export its in-memory public projector.
func summarize(cfg models.CurrentConfiguration) (projection, videoContract, map[string]json.RawMessage) {
	p := projection{Revision: cfg.Revision, Modes: []string{}, Inputs: []string{}, PriceRule: cfg.PublicPriceRule, MaxPoints: cfg.MaxPoints}
	var c videoContract
	fields, err := jsonObject(cfg.ExecutionConstraints)
	if err != nil || json.Unmarshal(cfg.ExecutionConstraints, &c) != nil || cfg.EndpointType != "video_generation" || c.PublicationOnly || c.Upscale != "" {
		return p, c, fields
	}
	inputs := make(map[string]uint)
	if c.LegacyImage {
		inputs["image"], inputs["images"] = 1, 1
	}
	maximum := map[string]uint{"image": 1, "images": 30, "videos": 10, "audios": 10, "reference_images": 30, "start_frame": 1, "end_frame": 1, "audio_reference": 3}
	for name, count := range c.Sources {
		limit := maximum[name]
		if c.Uploads != nil {
			limit = uint(models.ConfiguredVideoSlotCount(name))
		}
		if count == 0 || count > limit {
			return p, c, fields
		}
		inputs[name] = count
	}
	if c.Uploads == nil && inputs["reference_images"] == 0 {
		delete(inputs, "audio_reference")
	}
	if c.Uploads != nil {
		if len(c.Uploads) != len(inputs) {
			return p, c, fields
		}
		for name, slot := range c.Uploads {
			if !slot.ValidConfiguredVideo() || slot.Name != name || uint(slot.MaxCount) != inputs[name] {
				return p, c, fields
			}
		}
	}
	if count, ok := c.Quote.Parameters["count"]; c.Prompt == "" && ok && len(count.Values) == 0 &&
		(count.Maximum < videoduration.MinimumSeconds || count.Minimum > videoduration.MaximumSeconds) {
		return p, c, fields
	}
	p.Endpoint, p.Uploads, p.Prompt = "/v1/videos", c.Uploads, c.Prompt
	p.Inputs = append(p.Inputs, slices.Sorted(maps.Keys(inputs))...)
	p.Modes = models.PublicModes("video_generation", slices.ContainsFunc(p.Inputs, isImageSlot))
	if c.Prompt == "disabled" {
		p.Modes = slices.DeleteFunc(p.Modes, func(mode string) bool { return mode == "text_to_video" })
	}
	if inputs["videos"] > 0 {
		p.Modes = append(p.Modes, "video_to_video")
	}
	if inputs["audios"] > 0 || inputs["audio_reference"] > 0 {
		p.Modes = append(p.Modes, "reference_to_video")
	}
	for name, slot := range c.Uploads {
		if slot.Required {
			p.Modes = slices.DeleteFunc(p.Modes, func(mode string) bool {
				return mode == "text_to_video" || mode == "image_to_video" && (name == "videos" || name == "audios" || name == "audio_reference") ||
					(mode == "video_to_video" || mode == "reference_to_video") && (name == "start_frame" || name == "end_frame")
			})
		}
	}
	return p, c, fields
}

func jsonObject(raw []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, errors.New("expected a JSON object")
	}
	return fields, nil
}

func changedKeys(a, b map[string]json.RawMessage) []string {
	var changed []string
	for key, old := range a {
		if !equalJSON(old, b[key]) {
			changed = append(changed, key)
		}
	}
	for key := range b {
		if _, exists := a[key]; !exists {
			changed = append(changed, key)
		}
	}
	slices.Sort(changed)
	return changed
}

func equalJSON(a, b []byte) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	left, right := json.NewDecoder(bytes.NewReader(a)), json.NewDecoder(bytes.NewReader(b))
	left.UseNumber()
	right.UseNumber()
	return json.Valid(a) && json.Valid(b) && left.Decode(&x) == nil && right.Decode(&y) == nil && reflect.DeepEqual(x, y)
}
