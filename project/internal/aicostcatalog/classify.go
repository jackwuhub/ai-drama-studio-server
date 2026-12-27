package aicostcatalog

import (
	"regexp"
	"strings"
)

type Kind string

const (
	KindUnknown Kind = "unknown"
	KindText    Kind = "text"
	KindImage   Kind = "image"
	KindVideo   Kind = "video"
)

// Evidence and Reason are closed codes, never copied from upstream prose.
type Evidence string
type Reason string

const (
	EvidenceVisible           Evidence = "token_visibility"
	EvidenceDistributor       Evidence = "distributor_row"
	EvidenceDeclaredType      Evidence = "declared_type"
	EvidenceImageGeneration   Evidence = "image_generation_endpoint"
	EvidenceImageEdit         Evidence = "image_edit_endpoint"
	EvidenceVideoEndpoint     Evidence = "video_endpoint"
	EvidenceVideoUnit         Evidence = "video_unit"
	EvidenceDocumentedExact   Evidence = "documented_exact_media_model"
	EvidenceDocumentedFamily  Evidence = "documented_media_family"
	EvidenceTextTransport     Evidence = "text_transport"
	EvidenceKnownTextFamily   Evidence = "known_text_family"
	ReasonMissingDistributor  Reason   = "missing_distributor_row"
	ReasonConflictingEvidence Reason   = "conflicting_classification_evidence"
	ReasonInsufficient        Reason   = "insufficient_classification_evidence"
	ReasonUnsupported         Reason   = "unsupported_classification_evidence"
	ReasonLanguageOverride    Reason   = "media_overrides_language_declaration"
	ReasonMediaEndpoint       Reason   = "media_endpoint"
	ReasonVideoUnit           Reason   = "declared_video_unit"
	ReasonMediaName           Reason   = "documented_media_name"
	ReasonCorroboratedText    Reason   = "corroborated_text"
)

func classify(id string, m Metadata, exists bool) Candidate {
	c := Candidate{ModelID: id, Kind: KindUnknown, Metadata: m, Evidence: []Evidence{EvidenceVisible}}
	if !exists {
		c.Reasons = []Reason{ReasonMissingDistributor}
		return c
	}
	add := func(e Evidence) { c.Evidence = append(c.Evidence, e) }
	reason := func(r Reason) { c.Reasons = append(c.Reasons, r) }
	add(EvidenceDistributor)
	declared := strings.ToLower(m.OriginalType)
	if declared != "" {
		add(EvidenceDeclaredType)
	}

	var imageEndpoint, imageEdit, videoEndpoint, textTransport, unsupportedEndpoint bool
	for _, label := range m.EndpointLabels {
		switch strings.ToLower(label) {
		case "image-generation":
			imageEndpoint = true
		case "image-edit":
			imageEdit = true
		case "openai-video":
			videoEndpoint = true
		case "openai", "openai-response", "anthropic", "gemini":
			textTransport = true
		case "audio", "speech", "tts", "transcription", "embedding", "embeddings", "rerank", "realtime", "moderation":
			unsupportedEndpoint = true
		}
	}
	if imageEndpoint {
		add(EvidenceImageGeneration)
	}
	if imageEdit {
		add(EvidenceImageEdit)
	}
	if videoEndpoint {
		add(EvidenceVideoEndpoint)
	}
	if textTransport {
		add(EvidenceTextTransport)
	}
	validVideoUnit := m.VideoUnit == "request" || m.VideoUnit == "second"
	if validVideoUnit {
		add(EvidenceVideoUnit)
	}
	nameKind, nameEvidence := documentedMedia(id)
	if nameKind != KindUnknown {
		add(nameEvidence)
	}
	knownText := knownTextFamily(id)
	if knownText {
		add(EvidenceKnownTextFamily)
	}

	// Shared OpenAI/Gemini labels occur on both text and media models. A raw
	// language declaration does not conflict with otherwise supported media;
	// the distributor is known to apply it to media models. Contradictory
	// image/video signals remain unknown rather than picking a winner.
	image := imageEndpoint || imageEdit || nameKind == KindImage
	video := videoEndpoint || validVideoUnit || nameKind == KindVideo
	declaredText := declared == "language" || declared == "text"
	corroboratedText := declaredText && textTransport && knownText
	switch {
	case image && video, image && declared == "video", video && declared == "image",
		(image || video) && (corroboratedText || unsupportedEndpoint || isUnsupportedType(declared)):
		reason(ReasonConflictingEvidence)
		return c
	}
	if image || video {
		c.Kind = KindImage
		if video {
			c.Kind = KindVideo
		}
		if imageEndpoint || imageEdit || videoEndpoint {
			reason(ReasonMediaEndpoint)
		}
		if validVideoUnit {
			reason(ReasonVideoUnit)
		}
		if nameKind != KindUnknown {
			reason(ReasonMediaName)
		}
		if declaredText {
			reason(ReasonLanguageOverride)
		}
		return c
	}
	if unsupportedEndpoint || isUnsupportedType(declared) || m.VideoUnit != "" {
		reason(ReasonUnsupported)
		return c
	}
	if corroboratedText {
		c.Kind = KindText
		reason(ReasonCorroboratedText)
		return c
	}
	reason(ReasonInsufficient)
	return c
}

func isUnsupportedType(t string) bool {
	switch t {
	case "", "image", "video", "language", "text":
		return false
	default:
		return true
	}
}

// These rules describe names, not wire formats or pricing. Exact aliases below
// come from documented/observed AiCost media models. Family rules are anchored
// and require a known shape; an arbitrary suffix after e.g. gpt-image-2 is not
// enough. Keep them independent of the execution registry and adapters.
func documentedMedia(id string) (Kind, Evidence) {
	switch id {
	case "gpt-image-mj", "gemini-3-pro-image-preview", "gemini-3.1-flash-image-preview",
		"gemini-nano-banana-2.1", "gemini-nano-banana-3", "gemini-nano-banana-3-8K", "seedream-5.5",
		"gpt-image-2-4k", "gpt-image-2.5-flare-4k", "gpt-image-2.5-sunburst-4k",
		"gpt-image-2.6-flare", "gpt-image-2.6-flare-4k", "gpt-image-2.6-flare-max",
		"gpt-image-2.6-sunburst", "gpt-image-2.6-sunburst-4k", "gpt-image-2.6-sunburst-max":
		return KindImage, EvidenceDocumentedExact
	case "KL-magi-2-1080p-2", "seedance2.0-900-fast", "seedance2.0-me",
		"h3-video", "h3-video-flex", "h3-video-prism", "muse-2",
		"火山-超分-1080p", "火山-超分-720p":
		return KindVideo, EvidenceDocumentedExact
	}
	name := strings.ToLower(id)
	for _, family := range imageFamilies {
		if family.MatchString(name) {
			return KindImage, EvidenceDocumentedFamily
		}
	}
	for _, family := range videoFamilies {
		if family.MatchString(name) {
			return KindVideo, EvidenceDocumentedFamily
		}
	}
	return KindUnknown, ""
}

var imageFamilies = []*regexp.Regexp{
	regexp.MustCompile(`^gpt-image-(1(?:\.5|-mini)?|2(?:\.[56])?(?:-(?:flare|sunburst))?(?:-(?:4k|max))?)$`),
	regexp.MustCompile(`^gemini-[0-9]+(?:\.[0-9]+)?-(?:flash|pro)-image(?:-preview)?$`),
	regexp.MustCompile(`^gemini-nano-banana-[0-9]+(?:\.[0-9]+)?(?:-(?:4k|8k))?$`),
	regexp.MustCompile(`^seedream-[0-9]+(?:\.[0-9]+)?$`),
}

var videoFamilies = []*regexp.Regexp{
	regexp.MustCompile(`^seedance-?2\.[056]-(?:(?:fast|flash|full|lec|cc|ff|mm|aa|af|bl|dj|kk|md|mj|qn|te|wd|bb|guanzhuan|v3)(?:-(?:fast|flash|cc|ff|[0-9]{3}))?-)?(?:480p|720p|1080p)(?:-(?:100%|on|[2-4]|ac|bb))?$`),
	regexp.MustCompile(`^seedance-?2\.[056]-fast-(?:[2-4]|15s)$`),
	regexp.MustCompile(`^kling-[0-9]+\.[0-9]+-(?:480p|720p|1080p)(?:-[2-4])?$`),
	regexp.MustCompile(`^minimax-h3-(?:480p|720p|768p|960p|1080p)(?:-[0-9]{1,3}){0,3}$`),
	regexp.MustCompile(`^wan[0-9]+\.[0-9]+-(?:480p|720p|1080p)(?:-[2-4])?$`),
	regexp.MustCompile(`^vt-happywan-prime-(?:480p|720p|1080p)(?:-[2-4])?$`),
}

// A recognized name alone or a broadly shared endpoint alone is insufficient.
func knownTextFamily(id string) bool {
	id = strings.ToLower(id)
	if nonTextName.MatchString(id) {
		return false
	}
	for _, family := range textFamilies {
		if family.MatchString(id) {
			return true
		}
	}
	return false
}

var nonTextName = regexp.MustCompile(`(?:^|-)(?:images?|video|audio|speech|tts|transcribe|transcription|embed|embedding|rerank|realtime|omni|imagine|nano-banana)(?:-|$)`)

var textFamilies = []*regexp.Regexp{
	regexp.MustCompile(`^gpt-[3-9](?:\.[0-9]+)?(?:o)?(?:-[a-z0-9]+)*$`),
	regexp.MustCompile(`^o[134](?:-[a-z0-9]+)*$`),
	regexp.MustCompile(`^claude-(?:(?:haiku|sonnet|opus|fable)-[0-9]+|[0-9]+(?:\.[0-9]+)?-(?:haiku|sonnet|opus))(?:-[0-9]+)*$`),
	regexp.MustCompile(`^gemini-[0-9]+(?:\.[0-9]+)?(?:-[a-z0-9]+)*$`),
	regexp.MustCompile(`^grok-[0-9]+(?:\.[0-9]+)?(?:-[a-z0-9]+)*$`),
	regexp.MustCompile(`^deepseek-(?:chat|reasoner|[rv][0-9]+(?:\.[0-9]+)?(?:-[a-z0-9]+)*)$`),
	regexp.MustCompile(`^glm-[0-9]+(?:\.[0-9]+)?(?:-[a-z0-9]+)*$`),
	regexp.MustCompile(`^kimi-k[0-9]+(?:\.[0-9]+)?(?:-[a-z0-9]+)*$`),
}
