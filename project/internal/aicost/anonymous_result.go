package aicost

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/upstreammedia"
)

func mappedAnonymousTask(ctx context.Context, body []byte, native ...string) ([]byte, error) {
	if upstreammedia.RequiresAnonymousResultURL(ctx) {
		if mapping, ok := channelmap.From(ctx); ok {
			mapped, err := mapping.ResponseBodyWithFields(body, true, native...)
			if err != nil || len(mapped) > maxResponseBytes {
				return nil, ErrResponse
			}
			return mapped, nil
		}
	}
	return body, nil
}

func anonymousTaskPathAllowed(ctx context.Context, fixedTemplate string) bool {
	if upstreammedia.RequiresAnonymousResultURL(ctx) {
		if mapping, ok := channelmap.From(ctx); ok && mapping.TaskPath != "" {
			return mapping.TaskPath == fixedTemplate
		}
	}
	return true
}

func (c *Client) anonymousResultURL(raw string) bool {
	if !media.ValidAnonymousResultURL(raw) {
		return false
	}
	// Reject exact bearer reflections anywhere, including percent-encoded
	// path/query components; only the adapter has access to the bearer.
	decoded, err := url.PathUnescape(raw)
	queryDecoded, queryErr := url.QueryUnescape(raw)
	if err != nil || queryErr != nil || c == nil || c.token == "" {
		return false
	}
	return !strings.Contains(raw, c.token) && !strings.Contains(decoded, c.token) && !strings.Contains(queryDecoded, c.token)
}

func (c *Client) safeAnonymousImageReceipt(r ImageResult) ImageResult {
	ref := r.ResultReference()
	if ref != "" && !c.anonymousResultURL(ref) {
		ref = ""
	}
	batch := r.AdditionalImages()
	for i, output := range batch {
		batch[i].Bytes = nil
		if output.Reference != "" && !c.anonymousResultURL(output.Reference) {
			// Keep the slot so an invalid member cannot turn a partly unsafe
			// batch into a successful (and count-priced) smaller batch.
			batch[i] = upstreammedia.ImageOutput{}
		}
	}
	return r.WithPayload(ref, nil).WithAdditionalImages(batch)
}

func (c *Client) parseAnonymousImageSubmit(body []byte) (ImageResult, error) {
	for depth := 0; depth <= 1; depth++ {
		var envelope imageEnvelope
		if json.Unmarshal(body, &envelope) != nil || hasImageValue(envelope.Error) {
			return ImageResult{}, ErrResponse
		}
		if hasImageValue(envelope.TaskID) || hasImageValue(envelope.Status) {
			var taskID string
			if json.Unmarshal(envelope.TaskID, &taskID) != nil || !validImageID(taskID) {
				return ImageResult{}, ErrResponse
			}
			return c.parseAnonymousImageTask(envelope, taskID)
		}
		data := bytes.TrimSpace(envelope.Data)
		if depth == 0 && len(data) != 0 && data[0] == '{' {
			body = data
			continue
		}
		if depth == 0 && (hasImageValue(envelope.URL) || hasImageValue(envelope.B64)) {
			return ImageResult{}, ErrResponse // preserve the native envelope boundary
		}
		outputs, ok := anonymousImageReceiptOutputs(envelope)
		if !ok || len(outputs) == 0 {
			return ImageResult{}, ErrResponse
		}
		return c.safeAnonymousImageReceipt(ImageResult{}.WithPayload(outputs[0].Reference, nil).WithAdditionalImages(outputs[1:])), nil
	}
	return ImageResult{}, ErrResponse
}

// parseAnonymousImageTask reads result references in the task receipt without
// decoding inline bytes. A missing/unsafe link is not delivery evidence.
func (c *Client) parseAnonymousImageTask(response imageEnvelope, taskID string) (ImageResult, error) {
	var id, state string
	if json.Unmarshal(response.TaskID, &id) != nil || id != taskID || json.Unmarshal(response.Status, &state) != nil || !validImageTaskStatus(state) {
		return ImageResult{}, ErrResponse
	}
	progress, err := parseProgress(response.Progress)
	if err != nil {
		return ImageResult{}, err
	}
	r := ImageResult{TaskID: taskID, Status: state, Progress: progress}
	switch strings.ToLower(state) {
	case "completed", "succeeded", "success":
	default:
		if hasImageValue(response.Data) {
			return r, ErrResponse
		}
		return r, nil
	}
	outputs, ok := anonymousImageReceiptOutputs(response)
	if !ok {
		return r, ErrResponse
	}
	if len(outputs) > 0 {
		r = c.safeAnonymousImageReceipt(r.WithPayload(outputs[0].Reference, nil).WithAdditionalImages(outputs[1:]))
	}
	return r, nil
}

func anonymousImageReceiptOutputs(response imageEnvelope) ([]upstreammedia.ImageOutput, bool) {
	data := bytes.TrimSpace(response.Data)
	var items [17]json.RawMessage // extra slot detects an over-limit batch
	if hasImageValue(data) {
		if hasImageValue(response.URL) || hasImageValue(response.B64) {
			return nil, false
		}
		switch data[0] {
		case '{':
			var item imageEnvelope
			if json.Unmarshal(data, &item) != nil {
				return nil, false
			}
			if hasImageValue(item.Data) {
				if hasImageValue(item.URL) || hasImageValue(item.B64) || hasImageValue(item.Error) || hasImageValue(item.Status) || hasImageValue(item.TaskID) {
					return nil, false
				}
				nested := bytes.TrimSpace(item.Data)
				if len(nested) == 0 || nested[0] != '[' || json.Unmarshal(nested, &items) != nil {
					return nil, false
				}
			} else {
				items[0] = data
			}
		case '[':
			if json.Unmarshal(data, &items) != nil {
				return nil, false
			}
		default:
			return nil, false
		}
	} else {
		if !hasImageValue(response.URL) && !hasImageValue(response.B64) {
			return nil, true
		}
		out, ok := anonymousImageReceiptOutput(imageEnvelope{URL: response.URL, B64: response.B64})
		return []upstreammedia.ImageOutput{out}, ok
	}
	var outputs []upstreammedia.ImageOutput
	for i, raw := range items {
		if len(raw) == 0 {
			break
		}
		var item imageEnvelope
		if i == 16 || json.Unmarshal(raw, &item) != nil {
			return nil, false
		}
		out, ok := anonymousImageReceiptOutput(item)
		if !ok {
			return nil, false
		}
		outputs = append(outputs, out)
	}
	return outputs, true
}

func anonymousImageReceiptOutput(item imageEnvelope) (upstreammedia.ImageOutput, bool) {
	var out upstreammedia.ImageOutput
	if hasImageValue(item.Data) || hasImageValue(item.Error) || hasImageValue(item.TaskID) || hasImageValue(item.Status) ||
		!hasImageValue(item.URL) && !hasImageValue(item.B64) || hasImageValue(item.URL) && json.Unmarshal(item.URL, &out.Reference) != nil {
		return out, false
	}
	return out, true
}
