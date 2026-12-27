// Package upstreammedia defines the shared contract between media adapters and
// their callers. It does not implement any provider's transport or protocol.
package upstreammedia

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"

	"ai-drama-studio-server/internal/requestlimit"
)

const (
	MaxImageEditReferences      = requestlimit.ImageEditReferences
	MaxVideoMultipartParts      = 256 // Total form parts, including scalar fields and files.
	ImageRequestTooLargeMessage = "图片与参数的请求体超过 100 MiB 限制"
)

var (
	ErrCredential = errors.New("upstream media credential unavailable or invalid")
	ErrTransport  = errors.New("upstream media request failed")
	ErrStatus     = errors.New("upstream media returned an unsuccessful status")
	ErrResponse   = errors.New("upstream media response invalid or too large")
	ErrImageInput = errors.New("upstream image input invalid or too large")
	ErrVideoInput = errors.New("upstream video input invalid or too large")
	// ErrVideoResultExpired means the refreshed source explicitly returned Gone.
	ErrVideoResultExpired = errors.New("upstream video result expired")

	// ErrImageRequestTooLarge classifies an image input rejected by the request size limit.
	ErrImageRequestTooLarge = fmt.Errorf("%s: %w", ImageRequestTooLargeMessage, ErrImageInput)
)

// HTTPStatusError carries only the numeric status, never headers or bodies.
type HTTPStatusError int

func (e HTTPStatusError) Error() string { return ErrStatus.Error() + ": HTTP " + strconv.Itoa(int(e)) }
func (e HTTPStatusError) Unwrap() error { return ErrStatus }

// ErrorBody is a bounded public upstream response envelope for request errors.
// It is returned to the client but never attached to a log or task record.
type ErrorBody struct {
	Status int
	Body   []byte
}

func (e ErrorBody) Error() string { return ErrStatus.Error() }
func (e ErrorBody) Unwrap() error { return ErrStatus }

type HTTPError struct{ Status int }

func (e HTTPError) Error() string { return ErrStatus.Error() }
func (e HTTPError) Unwrap() error { return ErrStatus }

// ImageResult contains reconciliation metadata and an optional result payload.
// Use TaskID and Status to distinguish an asynchronous task response.
type ImageResult struct {
	RequestID string
	TaskID    string
	Status    string
	// Progress is an explicitly supplied percentage; nil means unavailable.
	Progress        *float64
	FailureCode     string // fixed allowlist; no upstream error text
	HTTPStatus      int
	ErrorBody       []byte
	PriceParameters MediaPriceParameters
	reference       string
	image           []byte
	additional      []ImageOutput
}

// MediaPriceParameters contains optional provider-reported output settings.
type MediaPriceParameters struct {
	Size, Quality, AspectRatio string
}

// ImageOutput is a validated synchronous image payload or private reference.
type ImageOutput struct {
	Reference string
	Bytes     []byte
}

type imageBatchKey struct{}

func WithImageBatch(ctx context.Context, maximum int) context.Context {
	return context.WithValue(ctx, imageBatchKey{}, maximum)
}

func ImageBatchMaximum(ctx context.Context) int {
	if n, ok := ctx.Value(imageBatchKey{}).(int); ok && n > 0 && n <= 16 {
		return n
	}
	return 1
}

func ImageBatchEnabled(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	n, ok := ctx.Value(imageBatchKey{}).(int)
	return ok && n >= 1 && n <= 16
}

func (r ImageResult) WithAdditionalImages(images []ImageOutput) ImageResult {
	r.additional = images
	return r
}

func (r ImageResult) AdditionalImages() []ImageOutput {
	out := make([]ImageOutput, len(r.additional))
	for i, image := range r.additional {
		out[i] = ImageOutput{Reference: image.Reference, Bytes: bytes.Clone(image.Bytes)}
	}
	return out
}

func (r ImageResult) String() string   { return "upstreammedia.ImageResult(redacted)" }
func (r ImageResult) GoString() string { return r.String() }

// NewSynchronousImageResult constructs a completed result with a hosted URL
// or inline image bytes supplied by a provider.
func NewSynchronousImageResult(requestID, reference string, image []byte) ImageResult {
	return ImageResult{RequestID: requestID, Status: "completed"}.WithPayload(reference, image)
}

// WithPayload returns a copy of r with its private result payload replaced.
// The adapter must validate the reference and bytes before passing them here.
func (r ImageResult) WithPayload(reference string, image []byte) ImageResult {
	r.reference, r.image = reference, bytes.Clone(image)
	return r
}

// ResultReference returns a private HTTPS result URL, if supplied. Callers must
// apply the reviewed result-host policy and use the protected downloader.
func (r ImageResult) ResultReference() string { return r.reference }

// ImageBytes returns a copy of the decoded inline result, if supplied. Callers
// must validate the media before serving it.
func (r ImageResult) ImageBytes() []byte { return bytes.Clone(r.image) }

// ImageEditReference is an in-memory reference image for an edit request.
type ImageEditReference struct {
	Data      []byte
	Extension string
}

// VideoResult contains reconciliation metadata for a video submission.
type VideoResult struct {
	RequestID   string
	TaskID      string
	Status      string
	Progress    *float64
	FailureCode string
	HTTPStatus  int
	ErrorBody   []byte
}

// VideoStatus contains the task ID and upstream status from a video poll.
type VideoStatus struct {
	TaskID string
	Status string
	// Completed-asset evidence, when supplied by the provider.
	DurationSeconds uint64
	Width           int
	Height          int
	Resolution      string
	// ResultURL is an optional private receipt from the direct URL transport.
	// It is not interchangeable with an authenticated task content endpoint.
	ResultURL string
	// Progress is the optional upstream percentage, never inferred from status.
	Progress    *float64
	FailureCode string // fixed allowlist; no upstream error text
}

func (r VideoStatus) String() string   { return "upstreammedia.VideoStatus(redacted)" }
func (r VideoStatus) GoString() string { return r.String() }

// VideoUpload defines an in-memory file part for video creation. Field is the
// exact upstream form field name and may also be used for text parts.
type VideoUpload struct {
	Field       string
	Filename    string
	ContentType string
	Data        []byte
}

// SafeMediaFailureCode validates codes at the diagnostics boundary. Arbitrary
// provider codes may contain prompts, credentials, or signed URLs.
func SafeMediaFailureCode(code string) string {
	switch code {
	case "content_policy_violation", "content_filter", "invalid_request_error", "invalid_parameter",
		"model_not_found", "insufficient_quota", "rate_limit_exceeded", "server_error":
		return code
	}
	return ""
}
