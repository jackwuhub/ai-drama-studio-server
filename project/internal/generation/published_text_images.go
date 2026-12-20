package generation

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/models"
)

// Validate the native wire's inline media without rewriting the upstream body.
// A published slot, when present, narrows the default MIME/size policy and may
// additionally require images or limit their count. The text request as a whole
// is already bounded by the generation service's 1 MiB JSON limit.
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
		field, wire = "contents", wireGeminiText
	default:
		return ErrAdmission
	}
	if hasTextFieldAlias(body, field, "system", "systemInstruction") {
		return ErrStoreInput
	}
	input, hasSlot := configured[wire]
	if hasSlot && !input.Valid() {
		return ErrAdmission
	}
	if !hasSlot {
		input.MaxBytes = models.MaxTextImageBytes
		input.MIMETypes = []string{"image/png", "image/jpeg", "image/webp"}
	}
	policy := nativeTextImagePolicy{slot: input}
	if protocol == TextResponses {
		var text string
		if json.Unmarshal(body[field], &text) == nil && text != "" {
			return policy.finish()
		}
	}
	var messages []json.RawMessage
	if json.Unmarshal(body[field], &messages) != nil || len(messages) == 0 || len(messages) > 256 {
		return ErrStoreInput
	}
	for _, raw := range messages {
		message, err := DecodeRawMediaObject(raw)
		if err != nil {
			return err
		}
		if hasTextFieldAlias(message, "type", "content", "parts", "audio", "output") {
			return ErrStoreInput
		}
		if protocol == TextGemini {
			if err := policy.geminiParts(message["parts"], true, false); err != nil {
				return err
			}
			continue
		}
		if partName == "image_url" && !absentTextField(message["audio"]) {
			return ErrStoreInput // Chat assistant audio references are upstream account resources.
		}
		if err := policy.messageParts(message["content"], partName, true, false); err != nil {
			return err
		}
		if protocol == TextResponses && rawStringIn(message["type"], "function_call_output") {
			// Responses may accept typed tool output parts, not just a string.
			if err := policy.messageParts(message["output"], partName, true, true); err != nil {
				return err
			}
		}
	}
	if protocol == TextAnthropic {
		if err := policy.messageParts(body["system"], partName, false, true); err != nil {
			return err
		}
	}
	if protocol == TextGemini && body["systemInstruction"] != nil {
		instruction, err := DecodeRawMediaObject(body["systemInstruction"])
		if err != nil {
			return err
		}
		if hasTextFieldAlias(instruction, "parts") {
			return ErrStoreInput
		}
		if err := policy.geminiParts(instruction["parts"], false, false); err != nil {
			return err
		}
	}
	return policy.finish()
}

// Some JSON implementations match struct fields case-insensitively. Don't
// validate one spelling and forward a second spelling of an attachment field.
func hasTextFieldAlias(fields map[string]json.RawMessage, names ...string) bool {
	for key := range fields {
		for _, name := range names {
			if key != name && strings.EqualFold(key, name) {
				return true
			}
		}
	}
	return false
}

// Translators still enforce their own narrower, text-only request schemas.
func nativeTextImageWire(protocol TextProtocol, upstream string) bool {
	switch protocol {
	case "", TextOpenAI:
		return upstream == ""
	case TextAnthropic:
		return upstream == wireAnthropic
	case TextResponses:
		return upstream == wireOpenAIResponses
	case TextGemini:
		return upstream == wireGeminiText
	default:
		return false
	}
}

type nativeTextImagePolicy struct {
	slot  models.TextImageInput
	count uint
}

func (p *nativeTextImagePolicy) finish() error {
	if p.slot.Required && p.count == 0 {
		return ErrAdmission
	}
	return nil
}

func absentTextField(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(raw, []byte("null"))
}

func (p *nativeTextImagePolicy) messageParts(raw json.RawMessage, imageType string, allowImages, nested bool) error {
	raw = bytes.TrimSpace(raw)
	if absentTextField(raw) || raw[0] == '"' {
		return nil // strings, omitted content, and Chat tool-call null content have no attachments
	}
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return ErrStoreInput
	}
	for _, raw := range parts {
		part, err := DecodeRawMediaObject(raw)
		if err != nil {
			return err
		}
		if hasTextFieldAlias(part, "type", "content", "source", "image_url", "file_id") {
			return ErrStoreInput
		}
		var kind string
		if json.Unmarshal(part["type"], &kind) != nil || kind == "" {
			return ErrStoreInput
		}
		switch kind {
		case "input_file", "file", "input_audio", "audio", "video_url", "input_video", "document", "container_upload":
			return ErrStoreInput
		case "image_url", "input_image", "image":
			if !allowImages || kind != imageType {
				return ErrAdmission
			}
			if !absentTextField(part["file_id"]) {
				return ErrStoreInput
			}
			if err := p.imagePart(kind, part); err != nil {
				return err
			}
		case "tool_result":
			if imageType != "image" || nested {
				return ErrStoreInput
			}
			if err := p.messageParts(part["content"], imageType, allowImages, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *nativeTextImagePolicy) imagePart(kind string, part map[string]json.RawMessage) error {
	for key := range part {
		switch {
		case key == "type", key == "file_id": // A null file_id was already checked.
		case kind == "image" && (key == "source" || key == "cache_control"):
		case kind == "image_url" && key == "image_url":
		case kind == "input_image" && (key == "image_url" || key == "detail"):
		default:
			return ErrStoreInput
		}
	}
	switch kind {
	case "image": // Anthropic Messages
		source, err := DecodeRawMediaObject(part["source"])
		if err != nil || !rawStringIn(source["type"], "base64") || len(source) != 3 {
			return ErrStoreInput
		}
		return p.base64Fields(source["media_type"], source["data"])
	case "image_url": // OpenAI Chat Completions
		image, err := DecodeRawMediaObject(part["image_url"])
		if err != nil {
			return err
		}
		for key := range image {
			if key != "url" && key != "detail" {
				return ErrStoreInput
			}
		}
		return p.dataURI(image["url"])
	case "input_image": // OpenAI Responses
		return p.dataURI(part["image_url"])
	default:
		return ErrStoreInput
	}
}

func (p *nativeTextImagePolicy) geminiParts(raw json.RawMessage, allowImages, nested bool) error {
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return ErrStoreInput
	}
	for _, raw := range parts {
		part, err := DecodeRawMediaObject(raw)
		if err != nil {
			return err
		}
		for key := range part {
			switch key {
			case "inlineData":
				if !allowImages {
					return ErrAdmission
				}
				blob, err := DecodeRawMediaObject(part[key])
				if err != nil || len(blob) != 2 {
					return ErrStoreInput
				}
				if err := p.base64Fields(blob["mimeType"], blob["data"]); err != nil {
					return err
				}
			case "functionResponse":
				if nested {
					return ErrStoreInput
				}
				response, err := DecodeRawMediaObject(part[key])
				if err != nil {
					return err
				}
				if hasTextFieldAlias(response, "parts") {
					return ErrStoreInput
				}
				if response["parts"] != nil {
					if err := p.geminiParts(response["parts"], allowImages, true); err != nil {
						return err
					}
				}
			case "text", "functionCall", "thought", "thoughtSignature", "videoMetadata", "mediaResolution":
				// Ordinary text and function payloads are left untouched.
			default:
				// Includes fileData and protobuf's snake_case aliases: never
				// send an unchecked attachment or URI on the upstream credential.
				return ErrStoreInput
			}
		}
	}
	return nil
}

func (p *nativeTextImagePolicy) dataURI(raw json.RawMessage) error {
	var uri string
	if json.Unmarshal(raw, &uri) != nil {
		return ErrStoreInput
	}
	header, encoded, ok := strings.Cut(uri, ",")
	mime := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
	if !ok || header != "data:"+mime+";base64" {
		return ErrStoreInput
	}
	return p.inline(mime, encoded)
}

func (p *nativeTextImagePolicy) base64Fields(rawMIME, rawData json.RawMessage) error {
	var mime, encoded string
	if json.Unmarshal(rawMIME, &mime) != nil || json.Unmarshal(rawData, &encoded) != nil {
		return ErrStoreInput
	}
	return p.inline(mime, encoded)
}

func (p *nativeTextImagePolicy) inline(mime, encoded string) error {
	p.count++
	if (p.slot.MaxCount != 0 && p.count > p.slot.MaxCount) || !slices.Contains(p.slot.MIMETypes, mime) ||
		len(encoded) > base64.StdEncoding.EncodedLen(p.slot.MaxBytes) {
		return ErrStoreInput
	}
	raw, _ := json.Marshal(encoded)
	data, kind, err := decodeEditImage(raw)
	if err != nil || "image/"+kind != mime || len(data) > p.slot.MaxBytes {
		return ErrStoreInput
	}
	return nil
}
