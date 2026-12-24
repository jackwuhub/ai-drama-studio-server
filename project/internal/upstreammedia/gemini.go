package upstreammedia

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/requestlimit"
)

// These defaults preserve the platform's native single-image contract when a
// saved model configuration does not specify image size or aspect ratio.
const DefaultGeminiImageSize, DefaultGeminiImageAspectRatio = "1K", "1:1"

// GeminiImagePayload encodes a native single-output request. It does not
// choose an upstream model, validate its capabilities, or address an endpoint.
func GeminiImagePayload(prompt string, reference []byte, size, ratio string) (json.RawMessage, error) {
	const limit = requestlimit.GenerationBytes
	if len(prompt) > limit || !utf8.ValidString(prompt) || strings.TrimSpace(prompt) == "" && len(reference) == 0 || size == "" || ratio == "" {
		return nil, ErrImageInput
	}
	parts := make([]map[string]any, 0, 2)
	if strings.TrimSpace(prompt) != "" {
		parts = append(parts, map[string]any{"text": prompt})
	}
	if len(reference) != 0 {
		// Bound both validation and encoding before allocating the JSON body.
		if len(reference) > base64.StdEncoding.DecodedLen(limit) ||
			base64.StdEncoding.EncodedLen(len(reference))+len(prompt) > limit {
			return nil, ErrImageRequestTooLarge
		}
		mime, err := media.ValidateImage(reference)
		if err != nil || mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
			return nil, ErrImageInput
		}
		parts = append(parts, map[string]any{"inlineData": map[string]string{
			"mimeType": mime,
			"data":     base64.StdEncoding.EncodeToString(reference),
		}})
	}
	payload, err := json.Marshal(map[string]any{
		"contents": []any{map[string]any{
			"role":  "user",
			"parts": parts,
		}},
		"generationConfig": map[string]any{
			"responseModalities": []string{"TEXT", "IMAGE"},
			"imageConfig":        map[string]string{"imageSize": size, "aspectRatio": ratio},
		},
	})
	if err != nil || len(payload) > limit {
		return nil, ErrImageRequestTooLarge
	}
	return payload, nil
}
