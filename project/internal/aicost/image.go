package aicost

import (
	"ai-drama-studio-server/internal/upstream"

	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"ai-drama-studio-server/internal/requestlimit"
)

const (
	maxImageRequestBytes  = requestlimit.GenerationBytes
	maxImageResponseBytes = 16 << 20 // synchronous responses can contain a base64-encoded image
	imageSubmitTimeout    = 160 * time.Second
	maxImageIDBytes       = 128
	maxImageURLBytes      = 4096
)

var ErrImageInput = errors.New("aicost image input invalid or too large")

// ErrImageRequestTooLarge is safe to display verbatim to the caller.
var ErrImageRequestTooLarge = fmt.Errorf("%s: %w", ImageRequestTooLargeMessage, ErrImageInput)

const ImageRequestTooLargeMessage = "图片与参数的请求体超过 100 MiB 限制"

// ImageResult contains reconciliation metadata and at most one synchronous
// result. Use TaskID and Status to distinguish an asynchronous task response.
type ImageResult struct {
	RequestID string
	TaskID    string
	Status    string
	// Progress is an explicitly supplied percentage; nil means unavailable.
	Progress    *float64
	FailureCode string // fixed allowlist; no upstream error text
	reference   string
	image       []byte
}

func (r ImageResult) String() string   { return "aicost.ImageResult(redacted)" }
func (r ImageResult) GoString() string { return r.String() }

// ResultReference returns a private HTTPS result URL, if supplied. Callers must
// apply the reviewed result-host policy and use the protected downloader.
func (r ImageResult) ResultReference() string { return r.reference }

// ImageBytes returns a copy of the decoded inline result, if supplied. Callers
// must validate the media before serving it.
func (r ImageResult) ImageBytes() []byte { return bytes.Clone(r.image) }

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
	if ctx == nil || len(image) == 0 || len(image) > maxImageRequestBytes {
		return ImageResult{}, ErrImageInput
	}
	switch extension {
	case "png", "jpeg", "webp":
	default:
		return ImageResult{}, ErrImageInput
	}
	var payload bytes.Buffer
	form := multipart.NewWriter(&payload)
	header := make(textproto.MIMEHeader)
	partName := "image"
	var model string
	if json.Unmarshal(fields["model"], &model) == nil && model == "gpt-image-2" {
		partName = "image[]" // documented primary form, never retry a paid edit
	}
	header.Set("Content-Disposition", `form-data; name="`+partName+`"; filename="reference.`+extension+`"`)
	header.Set("Content-Type", "image/"+extension)
	part, err := form.CreatePart(header)
	if err != nil {
		return ImageResult{}, ErrImageInput
	}
	if _, err := part.Write(image); err != nil {
		return ImageResult{}, ErrImageInput
	}
	for name, raw := range fields {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+path, bytes.NewReader(payload))
	if err != nil {
		return ImageResult{}, ErrTransport
	}
	req.GetBody = nil // prevent replay of the paid POST
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")

	client := *c.http
	client.Timeout = imageSubmitTimeout
	resp, err := client.Do(req)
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
	missingLedgerID := result.RequestID == "" && upstream.RequiresLedgerRequestID(ctx)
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
	parsed, err := parseImageResponse(body, true)
	parsed.RequestID = result.RequestID
	// A complete, identified failed task is terminal delivery evidence even
	// without a ledger request ID. It is not evidence of the supplier's bill.
	if missingLedgerID && (err != nil || !mediaFailureStatus(parsed.Status)) {
		return result, fmt.Errorf("%w: missing valid request ID", ErrResponse)
	}
	if err != nil {
		return parsed, fmt.Errorf("%w: unrecognized image envelope (%d bytes)", err, len(body))
	}
	return parsed, nil
}

// GetImageResult reads the status of a known image task without submitting a generation.
func (c *Client) GetImageResult(ctx context.Context, taskID string) (ImageResult, error) {
	if ctx == nil || !validImageID(taskID) {
		return ImageResult{}, ErrImageInput
	}
	// Polls can deliver the same inline image as a synchronous submit. Use
	// the image response budget, not the smaller catalogue JSON budget.
	body, err := c.getWithLimit(ctx, "/v1/images/generations/"+taskID, maxImageResponseBytes)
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
			result, err := parseImageTask(response)
			if err != nil || result.TaskID != taskID {
				return ImageResult{}, ErrResponse
			}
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
	if json.Unmarshal(body, &response) != nil {
		return ImageResult{}, ErrResponse
	}
	if len(response.TaskID) != 0 || len(response.Status) != 0 {
		return parseImageTask(response)
	}
	if hasImageValue(response.Error) {
		return ImageResult{}, ErrResponse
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
		return ImageResult{reference: reference}, nil
	case encoded != "" && (reference == "" || validImageReference(reference)) && !strings.ContainsAny(encoded, "\r\n"):
		image, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err == nil && len(image) != 0 {
			return ImageResult{reference: reference, image: image}, nil
		}
	}
	return ImageResult{}, ErrResponse
}

func parseImageTask(response imageEnvelope) (ImageResult, error) {
	var taskID, status string
	if json.Unmarshal(response.TaskID, &taskID) != nil || !validImageID(taskID) || json.Unmarshal(response.Status, &status) != nil {
		return ImageResult{}, ErrResponse
	}
	progress, err := parseProgress(response.Progress)
	if err != nil {
		return ImageResult{}, err
	}
	result := ImageResult{TaskID: taskID, Status: status, Progress: progress}
	if hasImageValue(response.Error) {
		if !mediaFailureStatus(status) {
			return ImageResult{}, ErrResponse
		}
		result.FailureCode = mediaFailureCode(response.Error)
	}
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
		result.reference, result.image = payload.reference, payload.image
		return result, nil
	case "queued", "pending", "processing", "running", "in_progress", "failed", "cancelled", "canceled", "error", "rejected", "content_filter", "not_start", "failure":
		if hasImageValue(response.Data) || mediaFailureStatus(status) && (hasImageValue(response.URL) || hasImageValue(response.B64)) {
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
