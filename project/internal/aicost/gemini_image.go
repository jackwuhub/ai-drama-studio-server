package aicost

import (
	"ai-drama-studio-server/internal/upstream"

	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/media"
)

const GeminiImageSize, GeminiImageAspectRatio = "1K", "1:1"

// CreateGeminiImage submits a single text-to-image request using AICost's
// documented Gemini native interface. The requested size is fixed to 1K at
// 1:1 (nominal 1024x1024), with TEXT and IMAGE response modalities. Only a
// single verified inline image can succeed; text URLs and tasks are not used.
// A valid ledger request ID survives response errors. Do not retry an unknown
// outcome: the first submission might already have been billed.
func (c *Client) CreateGeminiImage(ctx context.Context, model, prompt string) (ImageResult, error) {
	return c.createGeminiImage(ctx, model, prompt, nil)
}

// CreateGeminiImageWithReference submits one validated reference image inline
// with the prompt. It has the same result and reconciliation contract as
// CreateGeminiImage and never retries the paid request.
func (c *Client) CreateGeminiImageWithReference(ctx context.Context, model, prompt string, reference []byte) (ImageResult, error) {
	if len(reference) == 0 {
		return ImageResult{}, ErrImageInput
	}
	return c.createGeminiImage(ctx, model, prompt, reference)
}

func ValidGeminiImageModel(model string, hasReference bool) bool {
	switch model {
	case "gemini-3-pro-image-preview", "gemini-3.1-flash-image-preview":
		return true
	case "gemini-nano-banana-2.1":
		return !hasReference
	default:
		return false
	}
}

// CreateGeminiImageNative sends the generation service's validated native
// request without dropping provider extensions. It shares the same fixed route
// and verified single-output response/reconciliation as the standard adapter.
func (c *Client) CreateGeminiImageNative(ctx context.Context, model string, payload json.RawMessage, hasReference bool) (ImageResult, error) {
	if len(payload) > maxImageRequestBytes {
		return ImageResult{}, ErrImageRequestTooLarge
	}
	if ctx == nil || !ValidGeminiImageModel(model, hasReference) || !utf8.Valid(payload) || !json.Valid(payload) || bytes.TrimSpace(payload)[0] != '{' {
		return ImageResult{}, ErrImageInput
	}
	return c.submitGeminiImage(ctx, "/v1beta/models/"+model+":generateContent", payload)
}

func (c *Client) createGeminiImage(ctx context.Context, model, prompt string, reference []byte) (ImageResult, error) {
	if !ValidGeminiImageModel(model, len(reference) > 0) || ctx == nil || len(prompt) > maxImageRequestBytes || !utf8.ValidString(prompt) || strings.TrimSpace(prompt) == "" && len(reference) == 0 {
		return ImageResult{}, ErrImageInput
	}
	parts := make([]map[string]any, 0, 2)
	if strings.TrimSpace(prompt) != "" {
		parts = append(parts, map[string]any{"text": prompt})
	}
	if len(reference) != 0 {
		// Bound both validation and encoding before allocating the JSON body.
		if len(reference) > base64.StdEncoding.DecodedLen(maxImageRequestBytes) ||
			base64.StdEncoding.EncodedLen(len(reference))+len(prompt) > maxImageRequestBytes {
			return ImageResult{}, ErrImageRequestTooLarge
		}
		mime, err := media.ValidateImage(reference)
		if err != nil || mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
			return ImageResult{}, ErrImageInput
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
			"imageConfig":        map[string]string{"imageSize": GeminiImageSize, "aspectRatio": GeminiImageAspectRatio},
		},
	})
	if err != nil {
		return ImageResult{}, ErrImageInput
	}
	return c.CreateGeminiImageNative(ctx, model, payload, len(reference) > 0)
}

func (c *Client) submitGeminiImage(ctx context.Context, path string, payload []byte) (ImageResult, error) {
	if c == nil || c.http == nil || c.http.Transport == nil || c.token == "" {
		return ImageResult{}, ErrCredential
	}
	submitCtx, cancel := context.WithTimeout(ctx, imageSubmitTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(submitCtx, http.MethodPost, c.endpoint+path, bytes.NewReader(payload))
	if err != nil {
		return ImageResult{}, ErrTransport
	}
	req.GetBody = nil // do not replay this paid POST
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	// Bypass redirect processing entirely: even a malformed Location on a
	// redirect response must not hide that response's ledger request ID.
	resp, err := c.http.Transport.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil {
			return ImageResult{}, ctx.Err()
		}
		return ImageResult{}, ErrTransport
	}
	defer resp.Body.Close()
	var result ImageResult
	result.RequestID = upstream.CaptureLedgerRequestID(ctx, resp.Header.Values(upstream.LedgerRequestIDHeader))
	if resp.StatusCode != http.StatusOK {
		return result, HTTPStatusError(resp.StatusCode)
	}
	if result.RequestID == "" && upstream.RequiresLedgerRequestID(ctx) || resp.ContentLength > maxImageResponseBytes {
		return result, ErrResponse
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxImageResponseBytes+1))
	if err != nil && ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err != nil || len(body) > maxImageResponseBytes {
		return result, ErrResponse
	}
	image, err := parseGeminiImage(body)
	if err != nil {
		return result, err
	}
	result.image = image
	return result, nil
}

func parseGeminiImage(body []byte) ([]byte, error) {
	if !utf8.Valid(body) {
		return nil, ErrResponse
	}
	response := geminiImageObject(body)
	if response == nil || hasImageValue(response["error"]) {
		return nil, ErrResponse
	}
	if raw := response["promptFeedback"]; len(raw) != 0 {
		feedback := geminiImageObject(raw)
		if feedback == nil || len(feedback["blockReason"]) != 0 && geminiImageString(feedback["blockReason"]) != "BLOCK_REASON_UNSPECIFIED" {
			return nil, ErrResponse
		}
	}
	// The native endpoint must return a single candidate; the second slot
	// detects excess entries without allocating an unbounded candidate slice.
	var candidates [2]json.RawMessage
	if json.Unmarshal(response["candidates"], &candidates) != nil || len(candidates[1]) != 0 {
		return nil, ErrResponse
	}
	candidate := geminiImageObject(candidates[0])
	if candidate == nil || len(candidate["finishReason"]) != 0 && geminiImageString(candidate["finishReason"]) != "STOP" {
		return nil, ErrResponse
	}
	content := geminiImageObject(candidate["content"])
	if content == nil || len(content["role"]) != 0 && geminiImageString(content["role"]) != "model" {
		return nil, ErrResponse
	}
	const maxParts = 32
	var parts [maxParts + 1]json.RawMessage
	if json.Unmarshal(content["parts"], &parts) != nil || len(parts[maxParts]) != 0 {
		return nil, ErrResponse
	}
	var image []byte
	for _, raw := range parts[:maxParts] {
		if len(raw) == 0 {
			break
		}
		part := geminiImageObject(raw)
		if part == nil {
			return nil, ErrResponse
		}
		// Only text and inline data are supported part payloads. The optional
		// Gemini thought metadata is never consumed or exposed to the caller.
		for key, value := range part {
			switch key {
			case "text", "thoughtSignature":
				if len(value) == 0 || value[0] != '"' {
					return nil, ErrResponse
				}
			case "thought":
				if !bytes.Equal(value, []byte("true")) && !bytes.Equal(value, []byte("false")) {
					return nil, ErrResponse
				}
			case "inlineData":
			default:
				return nil, ErrResponse
			}
		}
		inline, hasInline := part["inlineData"]
		_, hasText := part["text"]
		if hasText == hasInline { // missing or ambiguous part payload
			return nil, ErrResponse
		}
		if !hasInline {
			continue
		}
		if bytes.Equal(part["thought"], []byte("true")) {
			return nil, ErrResponse
		}
		data := geminiImageObject(inline)
		mime := geminiImageString(data["mimeType"])
		if len(data) != 2 || mime != "image/png" && mime != "image/jpeg" {
			return nil, ErrResponse
		}
		encoded := geminiImageString(data["data"])
		if encoded == "" || strings.ContainsAny(encoded, "\r\n") {
			return nil, ErrResponse
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil {
			return nil, ErrResponse
		}
		detected, err := media.ValidateImage(decoded)
		if err != nil || detected != mime {
			return nil, ErrResponse
		}
		// The AICost Gemini channel may repeat the same inline image in
		// multiple parts with separate thought signatures. Collapse exact
		// copies without admitting more than one distinct output.
		if image != nil && !bytes.Equal(image, decoded) {
			return nil, ErrResponse
		}
		image = decoded
	}
	if image == nil {
		return nil, ErrResponse
	}
	return image, nil
}

// Read consumed objects using exact names and reject duplicate members rather
// than silently letting one representation overwrite another in encoding/json.
func geminiImageObject(raw []byte) map[string]json.RawMessage {
	const maxMembers = 32
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		token, err := d.Token()
		name, ok := token.(string)
		if err != nil || !ok || len(fields) >= maxMembers || fields[name] != nil {
			return nil
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil
		}
		fields[name] = value
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return nil
	}
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	return fields
}

func geminiImageString(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}
