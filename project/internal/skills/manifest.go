package skills

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// style_tags_en is the author's complete medium identity, as used by Wails'
// styleIdentityFrom. Do not synthesize it from a medium family or sample anchors.
var mediumRenderWord = regexp.MustCompile(`(?i)(render|animat|film|cinema|photograph|photoreal|illustrat|paint|draw|comic|pixel|felt|stop.?motion|gouache|\bCG\b)`)

func primaryMediaIdentity(body string) string {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(body), "\r\n", "\n"), "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	var identity string
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "---" {
			if !utf8.ValidString(identity) || utf8.RuneCountInString(identity) < 40 ||
				strings.ContainsAny(identity, "【】") || !mediumRenderWord.MatchString(identity) {
				return ""
			}
			return identity
		}
		if value, ok := strings.CutPrefix(line, "style_tags_en:"); ok {
			if identity != "" {
				return ""
			}
			identity = strings.TrimSpace(value)
		}
	}
	return ""
}

// Surface language is declared by the selected art manual, never inferred
// from the generated text or from another style.
func declaredSurfaceLanguage(body string) string {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(body), "\r\n", "\n"), "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	var surface string
	var found bool
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "---" {
			return surface
		}
		if value, ok := strings.CutPrefix(line, "asset_surface:"); ok {
			if found {
				return ""
			}
			found = true
			surface = strings.TrimSpace(value)
		}
	}
	return ""
}

// ManifestHeaders returns a single RawURL-encoded manifest and the SHA-256
// of its UTF-8 JSON bytes. Only selected manuals actually assembled are included.
func (trace *SkillTrace) ManifestHeaders() map[string]string {
	if trace == nil || len(trace.primaryMedia) == 0 && trace.contextManuals == nil && !trace.Recognition.Evaluated {
		return nil
	}
	// Wails permits one art option per request. Bind the receipt to the
	// actually assembled option, whose ID also indexes the legacy field.
	if len(trace.primaryMedia) > 1 && trace.contextManuals == nil {
		return nil
	}
	styles := make(map[string]imageStyleReceipt, len(trace.primaryMedia))
	for id, identity := range trace.primaryMedia {
		styles[id] = imageStyleReceipt{StyleTags: identity, AssetSurface: trace.surfaceLanguage[id]}
	}
	var recognition *SkillRecognition
	if trace.Recognition.Evaluated {
		recognition = &trace.Recognition
	}
	data, err := json.Marshal(struct {
		ImageStyle   map[string]imageStyleReceipt `json:"image_style"`
		PrimaryMedia map[string]string            `json:"primary_media"`
		Manuals      *map[string]string           `json:"manuals,omitempty"`
		Recognition  *SkillRecognition            `json:"recognition,omitempty"`
	}{styles, trace.primaryMedia, trace.manualManifest(), recognition})
	if err != nil {
		return nil
	}
	encoded := base64.RawURLEncoding.EncodeToString(data)
	if len(encoded) > 24*1024 {
		return nil
	}
	digest := sha256.Sum256(data)
	return map[string]string{
		"X-Skill-Manifest":        encoded,
		"X-Skill-Manifest-Sha256": hex.EncodeToString(digest[:]),
	}
}

type imageStyleReceipt struct {
	StyleTags    string `json:"style_tags_en"`
	AssetSurface string `json:"asset_surface"`
}
