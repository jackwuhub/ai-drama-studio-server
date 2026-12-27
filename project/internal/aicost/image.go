package aicost

import (
	"ai-drama-studio-server/internal/upstream"

	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"

	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstreammedia"
)

const (
	maxImageRequestBytes  = requestlimit.GenerationBytes
	maxImageResponseBytes = 16 << 20 // synchronous responses can contain a base64-encoded image
	maxImageIDBytes       = 128
	maxImageURLBytes      = 4096
)

// CreateImage submits one JSON object to the fixed image generation endpoint.
// A valid response request ID survives HTTP, read, and parse errors. A submission
// with an unknown outcome must not be retried automatically.
func (c *Client) CreateImage(ctx context.Context, payload json.RawMessage) (ImageResult, error) {
	if ctx == nil || len(payload) == 0 || len(payload) > maxImageRequestBytes || !json.Valid(payload) || bytes.TrimSpace(payload)[0] != '{' {
		return ImageResult{}, ErrImageInput
	}
	return c.submitImage(ctx, "/v1/images/generations", "application/json", payload)
}

// EditImageByURL submits an internally hosted HTTPS image to the same edits
// endpoint. Do not retry as multipart if this paid submission fails.
func (c *Client) EditImageByURL(ctx context.Context, fields map[string]json.RawMessage) (ImageResult, error) {
	var reference string
	if json.Unmarshal(fields["image"], &reference) != nil {
		return ImageResult{}, ErrImageInput
	}
	u, err := url.Parse(reference)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return ImageResult{}, ErrImageInput
	}
	payload, err := json.Marshal(fields)
	if err != nil || len(payload) > maxImageRequestBytes || ctx == nil {
		return ImageResult{}, ErrImageInput
	}
	return c.submitImage(ctx, "/v1/images/edits", "application/json", payload)
}

// EditImage submits a reference image to the fixed image edits endpoint.
func (c *Client) EditImage(ctx context.Context, fields map[string]json.RawMessage, image []byte, extension string) (ImageResult, error) {
	return c.EditImageReferences(ctx, fields, []ImageEditReference{{Data: image, Extension: extension}})
}

// EditImageReferences writes ordered files in one POST without any fallback
// retry. A reference count does not change the existing one-output contract.
func (c *Client) EditImageReferences(ctx context.Context, fields map[string]json.RawMessage, references []ImageEditReference) (ImageResult, error) {
	if ctx == nil || len(references) == 0 || len(references) > MaxImageEditReferences {
		return ImageResult{}, ErrImageInput
	}
	var payload bytes.Buffer
	form := multipart.NewWriter(&payload)
	partName := "image"
	var model string
	parts := newMappedParts(ctx)
	if parts.configured || len(references) > 1 || (json.Unmarshal(fields["model"], &model) == nil && model == "gpt-image-2") {
		partName = "image[]" // documented primary form, never retry a paid edit
	}
	partName, ok := parts.field("image", partName, true)
	if !ok {
		return ImageResult{}, ErrImageInput
	}
	for _, reference := range references {
		if len(reference.Data) == 0 {
			return ImageResult{}, ErrImageInput
		}
		if len(reference.Data) > maxImageRequestBytes-payload.Len() {
			return ImageResult{}, ErrImageRequestTooLarge
		}
		switch reference.Extension {
		case "png", "jpeg", "webp":
		default:
			return ImageResult{}, ErrImageInput
		}
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", `form-data; name="`+partName+`"; filename="reference.`+reference.Extension+`"`)
		header.Set("Content-Type", "image/"+reference.Extension)
		part, err := form.CreatePart(header)
		if err != nil {
			return ImageResult{}, ErrImageInput
		}
		if _, err := part.Write(reference.Data); err != nil {
			return ImageResult{}, ErrImageInput
		}
	}
	for name, raw := range fields {
		name, ok := parts.field(name, name, false)
		if !ok {
			return ImageResult{}, ErrImageInput
		}
		value := string(raw)
		if len(raw) != 0 && raw[0] == '"' && json.Unmarshal(raw, &value) != nil {
			return ImageResult{}, ErrImageInput
		}
		if err := form.WriteField(name, value); err != nil {
			return ImageResult{}, ErrImageInput
		}
		if payload.Len() > maxImageRequestBytes {
			return ImageResult{}, ErrImageRequestTooLarge
		}
	}
	if err := form.Close(); err != nil {
		return ImageResult{}, ErrImageInput
	}
	if payload.Len() > maxImageRequestBytes {
		return ImageResult{}, ErrImageRequestTooLarge
	}
	return c.submitImage(ctx, "/v1/images/edits", form.FormDataContentType(), payload.Bytes())
}

func (c *Client) submitImage(ctx context.Context, path, contentType string, payload []byte) (ImageResult, error) {
	if c == nil || c.http == nil || c.token == "" {
		return ImageResult{}, ErrCredential
	}
	payload, ok := mappedMediaRequest(ctx, path, contentType, payload, maxImageRequestBytes)
	if !ok {
		return ImageResult{}, ErrImageInput
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+path, bytes.NewReader(payload))
	if err != nil {
		return ImageResult{}, ErrTransport
	}
	req.GetBody = nil // prevent replay of the paid POST
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")

	// This transfer uses the caller lifetime, not the discovery client's timeout.
	resp, err := c.submitNoRedirect(req)
	if err != nil {
		if ctx.Err() != nil {
			return ImageResult{}, ctx.Err()
		}
		return ImageResult{}, ErrTransport
	}
	defer resp.Body.Close()
	var result ImageResult
	result.RequestID = upstream.CaptureLedgerRequestID(ctx, resp.Header.Values(upstream.LedgerRequestIDHeader))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, HTTPStatusError(resp.StatusCode)
	}
	if result.RequestID == "" && upstream.RequiresLedgerRequestID(ctx) {
		return result, fmt.Errorf("%w: missing valid request ID", ErrResponse)
	}
	if resp.ContentLength > maxImageResponseBytes {
		return result, fmt.Errorf("%w: declared body exceeds limit", ErrResponse)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxImageResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, fmt.Errorf("%w: body read failed after %d bytes (declared %d)", ErrResponse, len(body), resp.ContentLength)
	}
	if len(body) > maxImageResponseBytes {
		return result, fmt.Errorf("%w: received body exceeds limit", ErrResponse)
	}
	body, err = mappedMediaResponse(ctx, body, maxImageResponseBytes, "url", "b64_json")
	if err != nil {
		return result, err
	}
	var parsed ImageResult
	if upstreammedia.RequiresAnonymousResultURL(ctx) {
		parsed, err = c.parseAnonymousImageSubmit(body)
	} else {
		parsed, err = parseImageResponse(body, true)
	}
	parsed.RequestID = result.RequestID
	if err != nil {
		return parsed, fmt.Errorf("%w: unrecognized image envelope (%d bytes)", err, len(body))
	}
	parsed.PriceParameters = imageResponsePriceParameters(body)
	return parsed, nil
}

// GetImageResult reads the status of a known image task without submitting a generation.
func (c *Client) GetImageResult(ctx context.Context, taskID string) (ImageResult, error) {
	if ctx == nil || !validImageID(taskID) || !anonymousTaskPathAllowed(ctx, "/v1/images/generations/{id}") {
		return ImageResult{}, ErrImageInput
	}
	// Legacy callers can receive an inline image. The direct-link contract
	// accepts only metadata receipts and never needs that larger body budget.
	limit := int64(maxImageResponseBytes)
	direct := upstreammedia.RequiresAnonymousResultURL(ctx)
	if direct {
		limit = maxResponseBytes
	}
	body, err := c.getWithLimit(ctx, "/v1/images/generations/"+taskID, limit)
	if err != nil {
		return ImageResult{}, err
	}
	body, err = mappedAnonymousTask(ctx, body, "url", "b64_json")
	if err != nil {
		return ImageResult{}, err
	}
	// The diagnostic poller accepts up to three nested data envelopes.
	for depth := 0; depth <= 3; depth++ {
		var response imageEnvelope
		if json.Unmarshal(body, &response) != nil {
			return ImageResult{}, ErrResponse
		}
		if len(response.TaskID) != 0 || len(response.Status) != 0 {
			var code string
			if hasImageValue(response.Error) {
				var status string
				if json.Unmarshal(response.Status, &status) != nil || !mediaFailureStatus(status) {
					return ImageResult{}, ErrResponse
				}
				code = mediaFailureCode(response.Error)
				response.Error = nil // validated failed task only; not a result or submit receipt
			}
			var result ImageResult
			var err error
			if direct {
				result, err = c.parseAnonymousImageTask(response, taskID)
			} else {
				result, err = parseImageTask(response)
			}
			if err != nil || result.TaskID != taskID {
				return ImageResult{}, ErrResponse
			}
			result.FailureCode = code
			result.PriceParameters = imageResponsePriceParameters(body)
			return result, nil
		}
		if hasImageValue(response.Error) {
			return ImageResult{}, ErrResponse
		}
		body = bytes.TrimSpace(response.Data)
		if len(body) == 0 || body[0] != '{' {
			return ImageResult{}, ErrResponse
		}
	}
	return ImageResult{}, ErrResponse
}

// GetImageStatus reads only task metadata while reconciliation is polling. It
// deliberately does not decode or retain the completed image payload; callers
// should use GetImageResult only when the user explicitly requests the image.
func (c *Client) GetImageStatus(ctx context.Context, taskID string) (ImageResult, error) {
	if ctx == nil || !validImageID(taskID) {
		return ImageResult{}, ErrImageInput
	}
	body, err := c.getWithLimit(ctx, "/v1/images/generations/"+taskID, maxResponseBytes)
	if err != nil {
		return ImageResult{}, err
	}
	for depth := 0; depth <= 3; depth++ {
		var response imageEnvelope
		if json.Unmarshal(body, &response) != nil {
			return ImageResult{}, ErrResponse
		}
		if len(response.TaskID) != 0 || len(response.Status) != 0 {
			var found string
			var status string
			if json.Unmarshal(response.TaskID, &found) != nil || found != taskID || json.Unmarshal(response.Status, &status) != nil {
				return ImageResult{}, ErrResponse
			}
			progress, err := parseProgress(response.Progress)
			if err != nil || !validImageTaskStatus(status) {
				return ImageResult{}, ErrResponse
			}
			var code string
			if hasImageValue(response.Error) {
				if !mediaFailureStatus(status) {
					return ImageResult{}, ErrResponse
				}
				code = mediaFailureCode(response.Error)
			}
			return ImageResult{TaskID: found, Status: status, Progress: progress, FailureCode: code}, nil
		}
		if hasImageValue(response.Error) {
			return ImageResult{}, ErrResponse
		}
		body = bytes.TrimSpace(response.Data)
		if len(body) == 0 || body[0] != '{' {
			return ImageResult{}, ErrResponse
		}
	}
	return ImageResult{}, ErrResponse
}

func validImageTaskStatus(status string) bool {
	switch strings.ToLower(status) {
	case "completed", "succeeded", "success", "queued", "pending", "processing", "running", "in_progress",
		"failed", "cancelled", "canceled", "error", "rejected", "content_filter", "not_start", "failure":
		return true
	default:
		return false
	}
}

func validImageID(id string) bool {
	return len(id) <= maxImageIDBytes && validVideoTaskID(id)
}

type imageEnvelope struct {
	TaskID   json.RawMessage `json:"task_id"`
	Status   json.RawMessage `json:"status"`
	Progress json.RawMessage `json:"progress"`
	Data     json.RawMessage `json:"data"`
	Error    json.RawMessage `json:"error"`
	URL      json.RawMessage `json:"url"`
	B64      json.RawMessage `json:"b64_json"`
}

func parseImageResponse(body []byte, allowWrapper bool) (ImageResult, error) {
	var response imageEnvelope
	if json.Unmarshal(body, &response) != nil || hasImageValue(response.Error) {
		return ImageResult{}, ErrResponse
	}
	if len(response.TaskID) != 0 || len(response.Status) != 0 {
		return parseImageTask(response)
	}
	if len(response.URL) != 0 || len(response.B64) != 0 {
		if allowWrapper {
			return ImageResult{}, ErrResponse
		}
		return parseImageItem(response)
	}
	data := bytes.TrimSpace(response.Data)
	if len(data) == 0 {
		return ImageResult{}, ErrResponse
	}
	switch data[0] {
	case '{':
		if allowWrapper {
			// Probe fixtures include a data object containing a result or task.
			return parseImageResponse(data, false)
		}
	case '[':
		// The second slot detects more than one item without allocating a slice
		// proportional to the size of an unexpected array.
		var items [2]json.RawMessage
		var item imageEnvelope
		if json.Unmarshal(data, &items) == nil && len(items[1]) == 0 && json.Unmarshal(items[0], &item) == nil {
			return parseImageItem(item)
		}
	}
	return ImageResult{}, ErrResponse
}

func parseImageItem(item imageEnvelope) (ImageResult, error) {
	var reference, encoded string
	if hasImageValue(item.Error) || hasImageValue(item.Data) || len(item.TaskID) != 0 || len(item.Status) != 0 ||
		len(item.URL) != 0 && json.Unmarshal(item.URL, &reference) != nil || len(item.B64) != 0 && json.Unmarshal(item.B64, &encoded) != nil {
		return ImageResult{}, ErrResponse
	}
	switch {
	case encoded == "" && validImageReference(reference):
		return ImageResult{}.WithPayload(reference, nil), nil
	case encoded != "" && (reference == "" || validImageReference(reference)) && !strings.ContainsAny(encoded, "\r\n"):
		image, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err == nil && len(image) != 0 {
			return ImageResult{}.WithPayload(reference, image), nil
		}
	}
	return ImageResult{}, ErrResponse
}

func parseImageTask(response imageEnvelope) (ImageResult, error) {
	var taskID, status string
	if hasImageValue(response.Error) ||
		json.Unmarshal(response.TaskID, &taskID) != nil || !validImageID(taskID) || json.Unmarshal(response.Status, &status) != nil {
		return ImageResult{}, ErrResponse
	}
	progress, err := parseProgress(response.Progress)
	if err != nil {
		return ImageResult{}, err
	}
	result := ImageResult{TaskID: taskID, Status: status, Progress: progress}
	switch strings.ToLower(status) {
	case "completed", "succeeded", "success":
		var payload ImageResult
		var err error
		if hasImageValue(response.Data) {
			if hasImageValue(response.URL) || hasImageValue(response.B64) {
				return ImageResult{}, ErrResponse
			}
			data, marshalErr := json.Marshal(map[string]json.RawMessage{"data": response.Data})
			if marshalErr != nil {
				return ImageResult{}, ErrResponse
			}
			payload, err = parseImageResponse(data, true)
		} else if hasImageValue(response.URL) || hasImageValue(response.B64) {
			payload, err = parseImageItem(imageEnvelope{URL: response.URL, B64: response.B64})
		}
		if err != nil || payload.TaskID != "" {
			return ImageResult{}, ErrResponse
		}
		payload.TaskID, payload.Status, payload.Progress = taskID, status, progress
		return payload, nil
	case "queued", "pending", "processing", "running", "in_progress", "failed", "cancelled", "canceled", "error", "rejected", "content_filter", "not_start", "failure":
		if hasImageValue(response.Data) {
			return ImageResult{}, ErrResponse
		}
		return result, nil
	default:
		return ImageResult{}, ErrResponse
	}
}

func hasImageValue(raw json.RawMessage) bool {
	return len(raw) != 0 && !bytes.Equal(raw, []byte("null"))
}

func validImageReference(raw string) bool {
	if len(raw) > maxImageURLBytes || !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, " \\#") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host != u.Hostname() {
		return false
	}
	host := u.Hostname()
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".") && net.ParseIP(host) == nil
}
