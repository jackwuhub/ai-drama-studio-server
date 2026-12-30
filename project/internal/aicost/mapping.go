package aicost

import (
	"context"
	"encoding/json"
	"net/http"
	"unicode/utf8"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/media"
)

// Only the selected protocol's generation endpoint may receive credentials.
// A configured path is an assertion, not permission to call another endpoint.
func mappedMediaRequest(ctx context.Context, path, contentType string, payload []byte, max int) ([]byte, bool) {
	m, ok := channelmap.From(ctx)
	if !ok {
		return payload, true
	}
	canonicalImages := (path == "/v1/images/edits" || path == "/v1/images/generations") &&
		(m.SubmitPath == "/v1/images/edits" || m.SubmitPath == "/v1/images/generations")
	if m.SubmitPath != "" && m.SubmitPath != path && !canonicalImages {
		return nil, false
	}
	if contentType != "application/json" {
		return payload, true // multipart fields are mapped before the body is assembled
	}
	result, err := m.RequestBody(payload)
	return result, err == nil && len(result) <= max
}

func mappedMediaResponse(ctx context.Context, raw []byte, max int, native ...string) ([]byte, error) {
	if m, ok := channelmap.From(ctx); ok {
		mapped, err := m.ResponseBodyWithFields(raw, false, native...)
		if err != nil || len(mapped) > max {
			return nil, ErrResponse
		}
		return mapped, nil
	}
	return raw, nil
}

// mappedParts rejects collisions between independent fields, including file
// and scalar fields. Repeated files of the same original kind stay together.
type mappedParts struct {
	configured bool
	fields     map[string]string
	seen       map[string]string
}

func newMappedParts(ctx context.Context) mappedParts {
	m, ok := channelmap.From(ctx)
	return mappedParts{configured: ok, fields: m.Request, seen: make(map[string]string)}
}

func (p mappedParts) field(name, wireDefault string, file bool) (string, bool) {
	if len(p.fields) == 0 {
		return wireDefault, true
	}
	target := wireDefault
	if v, ok := p.fields[name]; ok {
		target = v
	}
	owner := name
	if file {
		owner = "\x00" + name
	}
	if previous, exists := p.seen[target]; exists && previous != owner {
		return "", false
	}
	p.seen[target] = owner
	return target, true
}

func (c *Client) submitNoRedirect(req *http.Request) (*http.Response, error) {
	if c.http.Transport == nil {
		return nil, ErrTransport
	}
	return c.http.Transport.RoundTrip(req)
}

func mappedGeminiImageResponse(ctx context.Context, payload []byte) (ImageResult, error) {
	if !utf8.Valid(payload) {
		return ImageResult{}, ErrResponse
	}
	body, err := mappedMediaResponse(ctx, payload, maxImageResponseBytes, "candidates", "promptFeedback")
	if err != nil {
		return ImageResult{}, err
	}
	if m, ok := channelmap.From(ctx); ok && (m.Submit["image_url"] != "" || m.Submit["image_base64"] != "" || m.Submit["data"] != "" || m.Submit["task_id"] != "") {
		// Only an explicit saved rule permits a standardized image receipt on
		// this native route. Native candidates and safety feedback take priority.
		var mapped struct {
			imageEnvelope
			Candidates     json.RawMessage `json:"candidates"`
			PromptFeedback json.RawMessage `json:"promptFeedback"`
		}
		if json.Unmarshal(body, &mapped) != nil {
			return ImageResult{}, ErrResponse
		}
		if len(mapped.Candidates) == 0 && len(mapped.PromptFeedback) == 0 && (hasImageValue(mapped.Data) || hasImageValue(mapped.TaskID)) {
			result, err := parseImageResponse(body, true)
			if err != nil {
				return result, err
			}
			if inline := result.ImageBytes(); len(inline) != 0 {
				if _, err := media.ValidateImage(inline); err != nil {
					return ImageResult{}, ErrResponse
				}
			}
			return result, nil
		}
	}
	image, err := parseGeminiImage(body)
	return ImageResult{}.WithPayload("", image), err
}
