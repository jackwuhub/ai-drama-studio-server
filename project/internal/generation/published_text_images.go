package generation

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/models"
)

// This first version admits only bounded inline images. It does not fetch
// external URLs or expose upstream file IDs, and does not affect old contracts.
func validatePublishedTextImages(protocol TextProtocol, body map[string]json.RawMessage, configured map[string]models.TextImageInput) error {
	var field, partName, wire string
	switch protocol {
	case "", TextOpenAI:
		field, partName, wire = "messages", "image_url", wireOpenAIChat
	case TextResponses:
		field, partName, wire = "input", "input_image", wireOpenAIResponses
	case TextAnthropic:
		field, partName, wire = "messages", "image", wireAnthropic
	case TextGemini:
		var contents []geminiInputContent
		if json.Unmarshal(body["contents"], &contents) != nil {
			return ErrStoreInput
		}
		if raw := body["systemInstruction"]; len(raw) > 0 {
			var instruction geminiInputContent
			if json.Unmarshal(raw, &instruction) != nil {
				return ErrStoreInput
			}
			contents = append(contents, instruction)
		}
		for _, content := range contents {
			for _, part := range content.Parts {
				if part["inlineData"] != nil {
					return ErrAdmission
				}
			}
		}
		return nil
	default:
		return nil // These protocols do not yet use this image-slot contract.
	}
	input, enabled := configured[wire]
	if enabled && !input.Valid() {
		return ErrAdmission
	}
	var text string
	if protocol == TextResponses && json.Unmarshal(body[field], &text) == nil && text != "" {
		if input.Required {
			return ErrAdmission
		}
		return nil
	}
	var messages []struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(body[field], &messages) != nil || len(messages) == 0 || len(messages) > 256 {
		return ErrStoreInput
	}
	var count uint
	for _, message := range messages {
		var parts []struct {
			Type   string          `json:"type"`
			URL    json.RawMessage `json:"image_url"`
			FileID json.RawMessage `json:"file_id"`
		}
		content := bytes.TrimSpace(message.Content)
		if len(content) == 0 || content[0] != '[' {
			continue
		}
		if json.Unmarshal(message.Content, &parts) != nil {
			return ErrStoreInput
		}
		for _, part := range parts {
			if part.Type == "input_file" || part.Type == "input_audio" {
				return ErrStoreInput
			}
			if part.Type != "image_url" && part.Type != "input_image" && part.Type != "image" && part.Type != "document" {
				continue
			}
			if !enabled || part.Type != partName {
				return ErrAdmission
			}
			count++
			if count > input.MaxCount || len(part.FileID) > 0 && string(part.FileID) != "null" {
				return ErrStoreInput
			}
			var uri string
			if protocol == TextResponses {
				if json.Unmarshal(part.URL, &uri) != nil {
					return ErrStoreInput
				}
			} else {
				var source struct {
					URL string `json:"url"`
				}
				if json.Unmarshal(part.URL, &source) != nil {
					return ErrStoreInput
				}
				uri = source.URL
			}
			header, encoded, ok := strings.Cut(uri, ",")
			mime := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
			if !ok || header != "data:"+mime+";base64" || !slices.Contains(input.MIMETypes, mime) || len(encoded) > base64.StdEncoding.EncodedLen(input.MaxBytes) {
				return ErrStoreInput
			}
			data, kind, err := decodeEditImage(json.RawMessage(`"` + encoded + `"`))
			if err != nil || "image/"+kind != mime || len(data) > input.MaxBytes {
				return ErrStoreInput
			}
		}
	}
	if input.Required && count == 0 {
		return ErrAdmission
	}
	return nil
}
