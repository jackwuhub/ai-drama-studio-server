package generation

import (
	"bytes"
	"encoding/json"
	"strings"
)

func validateGeminiInput(body map[string]json.RawMessage) error {
	for key, value := range body {
		switch semanticParameterName(key) {
		case "cachedcontent", "filedata", "toolsconfig", "toolresources", "model", "fileids", "fileid":
			return ErrStoreInput
		case "stream", "contents", "systeminstruction", "generationconfig", "tools", "toolconfig":
			if key != "stream" && key != "contents" && key != "systemInstruction" && key != "generationConfig" && key != "tools" && key != "toolConfig" {
				return ErrStoreInput
			}
		default:
			if key != "safetySettings" && key != "labels" && !validRawMediaExtension(key, value) {
				return ErrStoreInput
			}
		}
	}
	if stream := body["stream"]; !bytes.Equal(stream, []byte("true")) && !bytes.Equal(stream, []byte("false")) {
		return ErrStoreInput
	}
	var contents []geminiInputContent
	if json.Unmarshal(body["contents"], &contents) != nil || len(contents) == 0 || len(contents) > 256 {
		return ErrStoreInput
	}
	for _, content := range contents {
		if (content.Role != "user" && content.Role != "model" && content.Role != "") || !content.valid() {
			return ErrStoreInput
		}
	}
	if raw := body["systemInstruction"]; raw != nil {
		var content geminiInputContent
		if json.Unmarshal(raw, &content) != nil || !content.valid() {
			return ErrStoreInput
		}
	}
	var tools []map[string]json.RawMessage
	if raw := body["tools"]; raw != nil {
		if json.Unmarshal(raw, &tools) != nil || tools == nil {
			return ErrStoreInput
		}
		for _, tool := range tools {
			if len(tool) != 1 || tool["functionDeclarations"] == nil {
				return ErrStoreInput // do not execute hosted tools on the shared credential
			}
		}
	}
	_, err := geminiConfig(body)
	return err
}

type geminiInputContent struct {
	Role  string                       `json:"role"`
	Parts []map[string]json.RawMessage `json:"parts"`
}

func (c geminiInputContent) valid() bool {
	if len(c.Parts) == 0 {
		return false
	}
	for _, part := range c.Parts {
		var known int
		for field := range part {
			switch field {
			case "text", "inlineData", "functionCall", "functionResponse":
				known++
			case "thought", "thoughtSignature", "videoMetadata", "mediaResolution":
			default:
				return false // no remote file references or hosted execution
			}
		}
		if known != 1 {
			return false
		}
	}
	return true
}

func geminiConfig(body map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	config := make(map[string]json.RawMessage)
	if raw := body["generationConfig"]; raw != nil && (json.Unmarshal(raw, &config) != nil || config == nil) {
		return nil, ErrStoreInput
	}
	for key := range config {
		switch strings.ToLower(strings.ReplaceAll(key, "_", "")) {
		case "maxoutputtokens":
			if key != "maxOutputTokens" {
				return nil, ErrStoreInput
			}
		case "responsemodalities":
			var modes []string
			if key != "responseModalities" || json.Unmarshal(config[key], &modes) != nil || len(modes) != 1 || modes[0] != "TEXT" {
				return nil, ErrStoreInput
			}
		}
	}
	return config, nil
}

func applyGeminiLimit(body map[string]json.RawMessage, limit uint64) error {
	if limit == 0 {
		return ErrAdmission
	}
	config, err := geminiConfig(body)
	if err != nil {
		return err
	}
	if raw := config["maxOutputTokens"]; raw != nil {
		var provided uint64
		if json.Unmarshal(raw, &provided) != nil || provided == 0 || provided > limit {
			return ErrStoreInput
		}
	} else {
		config["maxOutputTokens"], _ = json.Marshal(limit)
	}
	body["generationConfig"], _ = json.Marshal(config)
	return nil
}
