// Package aicosttest contains an operator-only, bounded media transport for
// controlled experiments. It has no HTTP handlers, wallet integration or
// credential discovery. Calling its methods can incur upstream charges.
package aicosttest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/videoduration"
)

const (
	trustedOrigin = "https://www.aicost.me"
	maxJSONBytes  = 1 << 20
	requestLimit  = 20 * time.Second
	// These original prompts deliberately contain no real person's identity.
	imagePrompt = "A tiny paper lighthouse on a floating island, illustrated in a whimsical watercolor style."
	videoPrompt = "A paper lighthouse on a floating island slowly rotates beneath a painted night sky."
)

var (
	ErrInput     = errors.New("media experiment input invalid")
	ErrTransport = errors.New("media experiment transport failed")
	ErrStatus    = upstream.ErrUsageStatus
	ErrResponse  = errors.New("media experiment response invalid or too large")
)

// Client never exposes its credential or permits an operator-supplied origin.
// No retry is performed, even for an ambiguous POST failure.
type Client struct {
	token  string
	origin string
	http   *http.Client
	usage  *usageLimiter
}

func (c *Client) String() string   { return "aicosttest.Client(redacted)" }
func (c *Client) GoString() string { return c.String() }

// NewClient takes an explicitly supplied server-side token. It never reads
// environment variables and must not be wired to an end-user HTTP request.
func NewClient(token string, wrap ...func(http.RoundTripper) http.RoundTripper) (*Client, error) {
	if token == "" || len(token) > 4096 || strings.TrimSpace(token) != token {
		return nil, ErrInput
	}
	for _, r := range token {
		if r <= 0x20 || r == 0x7f {
			return nil, ErrInput
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // never forward credentials through environment proxies
	var roundTripper http.RoundTripper = transport
	if len(wrap) > 0 {
		roundTripper = wrap[0](transport)
	}
	return &Client{token: token, origin: trustedOrigin, usage: &sharedUsageLimiter, http: &http.Client{
		Timeout:       requestLimit,
		Transport:     roundTripper,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// ImageSummary retains only a count or an opaque asynchronous task ID/status;
// it never retains URL or base64 response content.
type ImageSummary struct {
	Count      int
	TaskID     string
	Status     string
	RequestID  string
	Shape      string // allowlisted structure only, recorded before interpretation
	Diagnostic ImageDiagnostic
}

// ImageDiagnostic contains only fixed, bounded transport classifications.
// Zero HTTPStatus and Outcome unknown mean no HTTP response was received.
type ImageDiagnostic struct {
	HTTPStatus    int
	ContentType   string // absent, json, text, other
	ContentLength string // unknown, zero, within_limit, over_limit
	ReadBytes     int    // at most maxJSONBytes+1
	Outcome       string // unknown, unread, oversize, read_error, invalid_json, not_object, parsed_shape
}

// SafeImageDiagnostic rejects diagnostics fabricated by an alternate client.
// In particular, it cannot pass through an arbitrary header or body string.
func SafeImageDiagnostic(d ImageDiagnostic) ImageDiagnostic {
	if d.HTTPStatus == 0 {
		if d == (ImageDiagnostic{}) {
			return ImageDiagnostic{Outcome: "unknown"}
		}
		if d == (ImageDiagnostic{Outcome: "unknown"}) {
			return d
		}
		return ImageDiagnostic{Outcome: "unknown"}
	}
	if d.HTTPStatus < 100 || d.HTTPStatus > 599 || d.ReadBytes < 0 || d.ReadBytes > maxJSONBytes+1 {
		return ImageDiagnostic{Outcome: "unknown"}
	}
	switch d.ContentType {
	case "absent", "json", "text", "other":
	default:
		return ImageDiagnostic{Outcome: "unknown"}
	}
	switch d.ContentLength {
	case "unknown", "zero", "within_limit", "over_limit":
	default:
		return ImageDiagnostic{Outcome: "unknown"}
	}
	switch d.Outcome {
	case "unread", "oversize", "read_error", "invalid_json", "not_object", "parsed_shape":
	default:
		return ImageDiagnostic{Outcome: "unknown"}
	}
	return d
}

// VideoSummary retains only a validated opaque task ID and a bounded state.
type VideoSummary struct {
	TaskID string
	Status string
}

// GenerateImage submits exactly one chargeable POST for the explicitly chosen
// gpt-image-2 model, with a single low-resolution JPEG and a fixed prompt.
func (c *Client) GenerateImage(ctx context.Context, model string) (ImageSummary, error) {
	if model != "gpt-image-2" {
		return ImageSummary{}, ErrInput
	}
	body, requestID, diagnostic, err := c.requestWithDiagnostic(ctx, http.MethodPost, "/v1/images/generations", map[string]any{
		"model": model, "prompt": imagePrompt, "n": 1, "size": "1024x1024",
		"quality": "auto", "output_format": "jpeg", "moderation": "auto",
	})
	if err != nil {
		return ImageSummary{RequestID: requestID, Diagnostic: diagnostic}, err
	}
	shape := ImageShapeDiagnostic(imageShapeError(body))
	result, parseErr := parseImage(body)
	result.RequestID = requestID
	result.Shape = shape
	result.Diagnostic = diagnostic
	if requestID == "" {
		return result, ErrResponse // no safe ID to reconcile this paid POST
	}
	return result, parseErr
}

// GetImage queries the documented GET /v1/images/generations/{task_id} path
// (https://www.aicost.me/api/api-docs). It never submits
// or retries a generation. A task ID must have come from a trusted source;
// an unknown result from a prior POST is not grounds to issue another POST.
func (c *Client) GetImage(ctx context.Context, taskID string) (ImageSummary, error) {
	if !validTaskID(taskID) {
		return ImageSummary{}, ErrInput
	}
	body, err := c.request(ctx, http.MethodGet, "/v1/images/generations/"+taskID, nil)
	if err != nil {
		return ImageSummary{}, err
	}
	result, err := parseImage(body)
	if err != nil {
		return ImageSummary{}, err
	}
	if result.TaskID != taskID {
		return ImageSummary{}, imageShapeError(body)
	}
	return result, nil
}

// CreateVideo submits exactly one chargeable POST with no default model or
// settings. Operators must first check the model's current availability,
// allowed resolution/ratio/duration and price against their allowlist.
func (c *Client) CreateVideo(ctx context.Context, model string, seconds int, resolution, aspectRatio string) (VideoSummary, error) {
	if !validModel(model) || !videoduration.Valid(seconds) ||
		resolution != "480p" && resolution != "720p" ||
		aspectRatio != "16:9" && aspectRatio != "9:16" && aspectRatio != "1:1" {
		return VideoSummary{}, ErrInput
	}
	body, err := c.request(ctx, http.MethodPost, "/v1/videos", map[string]any{
		"model": model, "prompt": videoPrompt, "seconds": seconds,
		"resolution": resolution, "aspect_ratio": aspectRatio,
	})
	if err != nil {
		return VideoSummary{}, err
	}
	return parseVideo(body)
}

// GetVideo checks only the exact fixed path for a validated task identifier.
func (c *Client) GetVideo(ctx context.Context, taskID string) (VideoSummary, error) {
	if !validTaskID(taskID) {
		return VideoSummary{}, ErrInput
	}
	body, err := c.request(ctx, http.MethodGet, "/v1/videos/"+taskID, nil)
	if err != nil {
		return VideoSummary{}, err
	}
	result, err := parseVideo(body)
	if err != nil || result.TaskID != taskID {
		return VideoSummary{}, ErrResponse
	}
	return result, nil
}

// No log endpoint is implemented until its exact trusted path and response
// contract are known; accepting an arbitrary log URL would leak the token.

func (c *Client) request(ctx context.Context, method, path string, payload any) ([]byte, error) {
	body, _, err := c.requestWithID(ctx, method, path, payload)
	return body, err
}

func (c *Client) requestWithID(ctx context.Context, method, path string, payload any) ([]byte, string, error) {
	body, id, _, err := c.requestWithDiagnostic(ctx, method, path, payload)
	return body, id, err
}

func (c *Client) requestWithDiagnostic(ctx context.Context, method, path string, payload any) ([]byte, string, ImageDiagnostic, error) {
	unknown := ImageDiagnostic{Outcome: "unknown"}
	if c == nil || c.http == nil || c.token == "" || ctx == nil {
		return nil, "", unknown, ErrInput
	}
	var reader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil || len(encoded) > maxJSONBytes {
			return nil, "", unknown, ErrInput
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, reader)
	if err != nil {
		return nil, "", unknown, ErrTransport
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, "", unknown, ErrTransport // net/http errors may contain URLs and headers
	}
	defer response.Body.Close()
	// Capture this exact header before status or body handling. A network error
	// without an HTTP response remains unknown and must never trigger a retry.
	requestID := ""
	if values := response.Header.Values("X-Oneapi-Request-Id"); len(values) == 1 && validRequestID(values[0]) {
		requestID = values[0]
	}
	diagnostic := ImageDiagnostic{
		HTTPStatus: response.StatusCode, ContentType: imageContentType(response.Header.Get("Content-Type")),
		ContentLength: imageContentLength(response.ContentLength), Outcome: "unread",
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if response.StatusCode == http.StatusTooManyRequests {
			return nil, requestID, diagnostic, &usageRateLimitError{retryAfter: parseRetryAfter(response.Header.Get("Retry-After"), time.Now())}
		}
		return nil, requestID, diagnostic, ErrStatus // never read upstream diagnostic bodies
	}
	if response.ContentLength > maxJSONBytes {
		diagnostic.Outcome = "oversize"
		return nil, requestID, diagnostic, ErrResponse
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxJSONBytes+1))
	diagnostic.ReadBytes = len(body)
	if err != nil {
		diagnostic.Outcome = "read_error"
		return nil, requestID, diagnostic, ErrResponse
	}
	if len(body) > maxJSONBytes {
		diagnostic.Outcome = "oversize"
		return nil, requestID, diagnostic, ErrResponse
	}
	if len(body) == 0 || !json.Valid(body) {
		diagnostic.Outcome = "invalid_json"
		return nil, requestID, diagnostic, ErrResponse
	}
	if bytes.TrimSpace(body)[0] != '{' {
		diagnostic.Outcome = "not_object"
		return nil, requestID, diagnostic, ErrResponse
	}
	diagnostic.Outcome = "parsed_shape"
	return body, requestID, diagnostic, nil
}

func imageContentType(raw string) string {
	if raw == "" {
		return "absent"
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "other"
	}
	if mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") {
		return "json"
	}
	if strings.HasPrefix(mediaType, "text/") {
		return "text"
	}
	return "other"
}

func imageContentLength(n int64) string {
	switch {
	case n < 0:
		return "unknown"
	case n == 0:
		return "zero"
	case n > maxJSONBytes:
		return "over_limit"
	default:
		return "within_limit"
	}
}

func validRequestID(s string) bool { return validTaskID(s) }

func parseVideo(body []byte) (VideoSummary, error) {
	var response struct {
		ID     string `json:"id"`
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if json.Unmarshal(body, &response) != nil || (response.ID != "" && response.TaskID != "" && response.ID != response.TaskID) || !validStatus(response.Status) {
		return VideoSummary{}, ErrResponse
	}
	if response.ID == "" {
		response.ID = response.TaskID
	}
	if !validTaskID(response.ID) {
		return VideoSummary{}, ErrResponse
	}
	return VideoSummary{TaskID: response.ID, Status: response.Status}, nil
}

// parseImage deliberately retains neither URL nor image bytes. Only known
// response forms are interpreted as successful; an unfamiliar envelope stays
// an error, with structural diagnostics that contain no upstream field values.
func parseImage(body []byte) (ImageSummary, error) {
	return parseImageEnvelope(body, 0)
}

func parseImageEnvelope(body []byte, depth int) (ImageSummary, error) {
	if depth > 3 {
		return ImageSummary{}, imageShapeError(body)
	}
	var response struct {
		TaskID json.RawMessage `json:"task_id"`
		Status json.RawMessage `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil || len(body) == 0 || bytes.TrimSpace(body)[0] != '{' {
		return ImageSummary{}, imageShapeError(body)
	}
	if len(response.TaskID) != 0 || len(response.Status) != 0 {
		var taskID, status string
		if json.Unmarshal(response.TaskID, &taskID) != nil || json.Unmarshal(response.Status, &status) != nil ||
			!validTaskID(taskID) || !validStatus(status) || len(response.Data) != 0 && string(response.Data) != "null" {
			return ImageSummary{}, imageShapeError(body)
		}
		return ImageSummary{TaskID: taskID, Status: status}, nil
	}
	if len(response.Data) == 0 {
		return ImageSummary{}, imageShapeError(body)
	}
	switch bytes.TrimSpace(response.Data)[0] {
	case '[':
		var items []json.RawMessage
		if json.Unmarshal(response.Data, &items) != nil || len(items) != 1 {
			return ImageSummary{}, imageShapeError(body)
		}
		if !validImageItem(items[0]) {
			return ImageSummary{}, imageShapeError(body)
		}
		return ImageSummary{Count: 1}, nil
	case '{':
		// Some gateways wrap the documented result in a data object. Do not
		// turn an unrecognized object into a claimed successful generation.
		if validImageItem(response.Data) {
			return ImageSummary{Count: 1}, nil
		}
		result, err := parseImageEnvelope(response.Data, depth+1)
		if err != nil {
			return ImageSummary{}, imageShapeError(body)
		}
		return result, nil
	default:
		return ImageSummary{}, imageShapeError(body)
	}
}

func validImageItem(body []byte) bool {
	var item struct {
		URL json.RawMessage `json:"url"`
		B64 json.RawMessage `json:"b64_json"`
	}
	if json.Unmarshal(body, &item) != nil || len(body) == 0 || bytes.TrimSpace(body)[0] != '{' {
		return false
	}
	var url, b64 string
	if len(item.URL) != 0 && json.Unmarshal(item.URL, &url) != nil || len(item.B64) != 0 && json.Unmarshal(item.B64, &b64) != nil {
		return false
	}
	return (url != "") != (b64 != "")
}

// imageShapeError reports only allowlisted top-level key names, bounded data
// cardinality, and an allowlisted status. Never report arbitrary keys or values.
func imageShapeError(body []byte) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return imageShapeDiagnostic("image shape=non-object")
	}
	keys := make([]string, 0, 4)
	for _, key := range []string{"data", "id", "status", "task_id"} {
		if _, ok := fields[key]; ok {
			keys = append(keys, key)
		}
	}
	status := "absent"
	if raw, ok := fields["status"]; ok {
		status = "unknown"
		var value string
		if json.Unmarshal(raw, &value) == nil && validStatus(value) {
			status = value
		}
	}
	data := "absent"
	if raw, ok := fields["data"]; ok {
		trimmed := bytes.TrimSpace(raw)
		switch {
		case len(trimmed) == 0:
			data = "invalid"
		case trimmed[0] == '[':
			var items []json.RawMessage
			if json.Unmarshal(raw, &items) == nil {
				if len(items) > 10 {
					data = "array-count=>10"
				} else {
					data = "array-count=" + strconv.Itoa(len(items))
				}
			} else {
				data = "invalid-array"
			}
		case trimmed[0] == '{':
			data = "object"
		default:
			data = "scalar"
		}
	}
	return imageShapeDiagnostic(fmt.Sprintf("image shape keys=%s data=%s status=%s", strings.Join(keys, ","), data, status))
}

type imageShapeDiagnostic string

func (d imageShapeDiagnostic) Error() string { return ErrResponse.Error() + ": " + string(d) }
func (d imageShapeDiagnostic) Unwrap() error { return ErrResponse }

// ImageShapeDiagnostic extracts only the parser's allowlisted shape summary;
// arbitrary upstream or transport errors are never reflected to an operator.
func ImageShapeDiagnostic(err error) string {
	var shape imageShapeDiagnostic
	if errors.As(err, &shape) {
		return string(shape)
	}
	return "unavailable"
}

// SafeImageShape rejects arbitrary strings at the CLI boundary, including
// strings supplied by a replacement client in an offline test.
func SafeImageShape(shape string) string {
	if shape == "image shape=non-object" || shape == "unavailable" {
		return shape
	}
	if !strings.HasPrefix(shape, "image shape keys=") {
		return "unavailable"
	}
	parts := strings.Split(strings.TrimPrefix(shape, "image shape keys="), " data=")
	if len(parts) != 2 {
		return "unavailable"
	}
	keys := parts[0]
	allowed := []string{"data", "id", "status", "task_id"}
	actual := strings.Split(keys, ",")
	if keys == "" {
		actual = nil
	}
	last := -1
	for _, key := range actual {
		index := -1
		for i, candidate := range allowed {
			if candidate == key {
				index = i
			}
		}
		if index <= last {
			return "unavailable"
		}
		last = index
	}
	meta := strings.Split(parts[1], " status=")
	if len(meta) != 2 {
		return "unavailable"
	}
	switch meta[0] {
	case "absent", "invalid", "invalid-array", "object", "scalar", "array-count=>10", "array-count=0", "array-count=1", "array-count=2", "array-count=3", "array-count=4", "array-count=5", "array-count=6", "array-count=7", "array-count=8", "array-count=9", "array-count=10":
	default:
		return "unavailable"
	}
	if meta[1] != "absent" && meta[1] != "unknown" && !validStatus(meta[1]) {
		return "unavailable"
	}
	return shape
}

func validModel(s string) bool {
	if s == "" || len(s) > 200 || strings.Contains(s, "..") || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == ':' || r == '/') {
			return false
		}
	}
	return true
}

func validTaskID(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func validStatus(s string) bool {
	switch s {
	case "queued", "pending", "processing", "running", "in_progress", "completed", "succeeded", "failed", "cancelled", "canceled", "error", "rejected", "content_filter", "NOT_START", "IN_PROGRESS", "SUCCESS", "FAILURE":
		return true
	}
	return false
}
