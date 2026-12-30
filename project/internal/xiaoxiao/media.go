package xiaoxiao

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstreammedia"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

const (
	imageGenerationPath = "/v1/images/generations"
	imageEditPath       = "/v1/images/edits"
)

// DownloadImageResult uses the supplier transport for fixed official origins and the
// protected downloader for other hosts. Other hosts remain pinned
// and credentialless. Redirects are never followed by the supplier client.
func (c *Client) DownloadImageResult(ctx context.Context, model, raw string, hosts []string) ([]byte, string, error) {
	if c == nil || ctx == nil || !validResultURL(raw) {
		return nil, "", ErrResponse
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, "", ErrResponse
	}
	if u.Scheme != "https" || u.User != nil || (u.Host != "xiaoxiao.lat" && u.Host != "api.xiaoxiao.lat") {
		return downloadMedia(ctx, model, media.ImageGeneration, raw, hosts)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil || c.http == nil {
		return nil, "", ErrResponse
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "image/png, image/jpeg, image/webp, image/gif")
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", ErrTransport
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxResponse ||
		(resp.Header.Get("Content-Encoding") != "" && !strings.EqualFold(resp.Header.Get("Content-Encoding"), "identity")) {
		return nil, "", ErrResponse
	}
	declared, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, "", ErrResponse
	}
	data, err := io.ReadAll(media.ObserveDownloadBody(ctx, resp, io.LimitReader(resp.Body, maxResponse+1)))
	if err != nil || len(data) > maxResponse {
		return nil, "", ErrResponse
	}
	actual, err := media.ValidateImage(data)
	if err != nil || actual != declared {
		return nil, "", ErrResponse
	}
	return data, actual, nil
}

// DownloadImageResultProbed uses bounded, resumable reads for the fixed
// official origin. Other origins retain the credentialless download policy.
func (c *Client) DownloadImageResultProbed(ctx context.Context, model, raw string, hosts []string) ([]byte, string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "xiaoxiao.lat" || u.User != nil {
		return c.DownloadImageResult(ctx, model, raw, hosts)
	}
	if ctx == nil {
		return nil, "", ErrResponse
	}
	// Limit whole downloads as well as individual probes, so queued jobs do
	// not consume their probe deadline while waiting for stream capacity.
	select {
	case imageJobSlots <- struct{}{}:
		defer func() { <-imageJobSlots }()
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	work, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return media.DownloadProbedImage(work, func(attempt context.Context, _ int, offset int64, etag string) (*http.Response, error) {
		select {
		case imageStreamSlots <- struct{}{}:
		case <-attempt.Done():
			return nil, attempt.Err()
		}
		resp, err := c.openOfficialImageRange(attempt, raw, offset, etag)
		if err != nil {
			<-imageStreamSlots
			return nil, err
		}
		resp.Body = &imageSlotBody{ReadCloser: resp.Body, release: func() { <-imageStreamSlots }}
		return resp, nil
	})
}

// Bound all official image streams across jobs, including probe requests.
var imageStreamSlots = make(chan struct{}, 8)
var imageJobSlots = make(chan struct{}, 2)

type imageSlotBody struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (b *imageSlotBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.release)
	return err
}

func (c *Client) openOfficialImageRange(ctx context.Context, raw string, offset int64, etag string) (*http.Response, error) {
	u, err := url.Parse(raw)
	if c == nil || c.http == nil || err != nil || u.Scheme != "https" || u.Host != "xiaoxiao.lat" || u.User != nil || !validResultURL(raw) {
		return nil, ErrResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, ErrResponse
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "image/png, image/jpeg, image/webp, image/gif")
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
		if etag != "" {
			req.Header.Set("If-Range", etag)
		}
	}
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrTransport
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, ErrResponse
	}
	return resp, nil
}

type mediaFetcher func(context.Context, string, media.Endpoint, string, []string) ([]byte, string, error)

func mediaHostList(hosts []string) ([]string, error) {
	all := []string{"xiaoxiao.lat", "api.xiaoxiao.lat"}
	for _, host := range hosts {
		if host != "xiaoxiao.lat" && host != "api.xiaoxiao.lat" {
			all = append(all, host)
		}
	}
	// Validate the whole allowlist, including exact names and uniqueness.
	if media.ValidateURL(BaseURL, all) != nil {
		return nil, ErrMediaHosts
	}
	return all, nil
}

func allowedMediaURL(raw string, hosts []string) bool {
	return strings.HasPrefix(raw, "https://") && media.ValidateURL(raw, hosts) == nil
}

func validResultURL(raw string) bool { return media.ValidateResultURL(raw) == nil }

func downloadMedia(ctx context.Context, model string, endpoint media.Endpoint, raw string, hosts []string) ([]byte, string, error) {
	registry, err := media.NewRegistry([]media.Contract{{ModelID: model, Endpoint: endpoint,
		Reviewed: true, ContractPassed: true, Fields: map[string]media.Field{"prompt": {Required: true, Values: []string{"unused"}}}, ResultHosts: hosts}})
	if err != nil {
		return nil, "", err
	}
	// This client is independent of the API transport. It has no bearer or
	// cookie jar, validates every redirect, and pins IPs after validating DNS.
	return media.NewDownloader(registry).DownloadResult(ctx, model, endpoint, func(context.Context) (string, error) { return raw, nil })
}

// CreateImage submits only the synchronous one-output generation contract.
// The platform binds optional quality to its catalog and activation before
// calling this transport. Upstream transport format is independent of the
// format requested by the caller from our public API.
func (c *Client) CreateImage(ctx context.Context, p json.RawMessage) (upstreammedia.ImageResult, error) {
	var fields map[string]json.RawMessage
	if ctx == nil || len(p) > requestlimit.GenerationBytes || !generationJSON(p) || json.Unmarshal(p, &fields) != nil {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	fields, valid := xiao.NormalizeImageRequest(fields, true, upstreammedia.ImageBatchMaximum(ctx))
	if !valid {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	fields["response_format"] = json.RawMessage(`"b64_json"`)
	payload, _ := json.Marshal(fields)
	if len(payload) > requestlimit.GenerationBytes {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageRequestTooLarge
	}
	return c.submitSingleImage(ctx, imageGenerationPath, "application/json", fields, payload)
}

// Native requests retain an explicit format and prefer inline data by default.
func preferInlineGeneration(fields map[string]json.RawMessage) bool {
	if _, specified := fields["response_format"]; specified {
		return false
	}
	fields["response_format"] = json.RawMessage(`"b64_json"`)
	return true
}

// EditImage is the narrow transport for one local reference. Availability and
// edit fee evidence are validated separately by the platform; a generation
// receipt cannot authorize this call. Never fall back to generation or retry
// the paid POST using a different file field.
func (c *Client) EditImage(ctx context.Context, fields map[string]json.RawMessage, image []byte, extension string) (upstreammedia.ImageResult, error) {
	if len(image) > xiao.MaxImageEditBytes {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageRequestTooLarge
	}
	if ctx == nil {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	fields, valid := xiao.NormalizeImageRequest(fields, false, upstreammedia.ImageBatchMaximum(ctx))
	if ctx == nil || !valid || len(image) == 0 {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	switch extension {
	case "png", "jpeg", "webp":
	default:
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	mime, err := media.ValidateImage(image)
	if err != nil || mime != "image/"+extension {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	model, prompt := stringField(fields["model"]), stringField(fields["prompt"])
	if len(prompt) > requestlimit.GenerationBytes-len(image)-4096 {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageRequestTooLarge
	}
	var payload bytes.Buffer
	form := multipart.NewWriter(&payload)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="image"; filename="reference.`+extension+`"`)
	header.Set("Content-Type", mime)
	part, err := form.CreatePart(header)
	if err != nil {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	if _, err := part.Write(image); err != nil {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	for _, field := range []struct{ name, value string }{
		{"model", model}, {"prompt", prompt}, {"n", string(fields["n"])}, {"response_format", "b64_json"},
	} {
		if err := form.WriteField(field.name, field.value); err != nil {
			return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
		}
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		switch name {
		case "model", "prompt", "n", "response_format":
			continue
		}
		raw := bytes.TrimSpace(fields[name])
		if len(raw) == 0 || !json.Valid(raw) {
			return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
		}
		value := string(raw)
		if raw[0] == '"' {
			value = stringField(raw)
		}
		if len(value) > requestlimit.GenerationBytes-payload.Len() {
			return upstreammedia.ImageResult{}, upstreammedia.ErrImageRequestTooLarge
		}
		if err := form.WriteField(name, value); err != nil {
			return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
		}
	}
	if err := form.Close(); err != nil {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	if payload.Len() > requestlimit.GenerationBytes {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageRequestTooLarge
	}
	return c.submitSingleImage(ctx, imageEditPath, form.FormDataContentType(), fields, payload.Bytes())
}

func (c *Client) submitSingleImage(ctx context.Context, path, contentType string, fields map[string]json.RawMessage, payload []byte) (upstreammedia.ImageResult, error) {
	b, id, err := c.requestWithContentType(ctx, http.MethodPost, path, contentType, payload)
	if err != nil {
		result := upstreammedia.ImageResult{RequestID: id, TaskID: responseTaskID(b)}
		status, errorBody := mediaResultError(err, id)
		result.HTTPStatus, result.ErrorBody = int(status), errorBody
		return result, mediaAPIError(err)
	}
	var x struct {
		RequestID string          `json:"request_id"`
		Model     *string         `json:"model"`
		Size      json.RawMessage `json:"size"`
		Quality   json.RawMessage `json:"quality"`
		Status    string          `json:"status"`
		TaskID    json.RawMessage `json:"task_id"`
		Error     json.RawMessage `json:"error"`
		Data      []struct {
			URL    string `json:"url"`
			Base64 string `json:"b64_json"`
		} `json:"data"`
	}
	if !generationJSON(b) || json.Unmarshal(b, &x) != nil {
		return invalidImageResponse(ctx, "json_shape", upstreammedia.ImageResult{RequestID: id})
	}
	id = responseID(ctx, id, x.RequestID)
	var taskID string
	if json.Unmarshal(x.TaskID, &taskID) != nil || !safeID.MatchString(taskID) {
		taskID = ""
	}
	partial := upstreammedia.ImageResult{RequestID: id, TaskID: taskID}
	switch {
	case len(x.Data) < 1 || len(x.Data) > 16 || len(x.Data) != 1 && !upstreammedia.ImageBatchEnabled(ctx):
		return invalidImageResponse(ctx, "data_count", partial)
	case x.Status != "" && videoStatus(x.Status) != "succeeded":
		return invalidImageResponse(ctx, "status", partial)
	case x.Model != nil && *x.Model != stringField(fields["model"]):
		return invalidImageResponse(ctx, "model", partial)
	case len(x.Error) != 0 && string(x.Error) != "null":
		return invalidImageResponse(ctx, "error_field", partial)
	case len(x.TaskID) != 0 && string(x.TaskID) != "null" && string(x.TaskID) != `""`:
		// A terminal synchronous image can carry a task identifier as
		// metadata. Queued or ambiguous replies still cannot be delivered.
		if taskID == "" || videoStatus(x.Status) != "succeeded" {
			return invalidImageResponse(ctx, "task_identity", partial)
		}
	}
	// Size and quality can be fixed or normalized by a model. Compare explicit
	// echoes for diagnostics without rejecting a valid, downloadable image.
	for _, field := range []struct {
		name string
		echo json.RawMessage
	}{{"size", x.Size}, {"quality", x.Quality}} {
		requested, reported := stringField(fields[field.name]), stringField(field.echo)
		if requested != "" && requested != "auto" && reported != "" && reported != "auto" && requested != reported {
			slog.InfoContext(ctx, "xiaoxiao image parameter differs", "field", field.name)
		}
	}
	outputs := make([]upstreammedia.ImageOutput, 0, len(x.Data))
	for index, image := range x.Data {
		// Prefer validated inline bytes even when the supplier also sends a URL.
		if image.Base64 != "" {
			if decoded, ok := decodeImageBase64(image.Base64); ok {
				outputs = append(outputs, upstreammedia.ImageOutput{Bytes: decoded})
				continue
			}
			if image.URL == "" {
				return invalidImageResponse(ctx, "invalid_inline_image", partial)
			}
		}
		switch {
		case image.URL != "" && validResultURL(image.URL):
			outputs = append(outputs, upstreammedia.ImageOutput{Reference: image.URL})
		default:
			reason := "url_not_allowed"
			if image.URL == "" {
				reason = "missing_image_data"
			}
			return invalidImageResponse(ctx, "reference_or_encoding", partial,
				"image_index", index, "reason", reason, "has_url", image.URL != "",
				"has_base64", image.Base64 != "", "url_check", imageURLDiagnostic(image.URL, c.mediaHosts))
		}
	}
	first := outputs[0]
	result := upstreammedia.NewSynchronousImageResult(id, first.Reference, first.Bytes).WithAdditionalImages(outputs[1:])
	result.PriceParameters = upstreammedia.MediaPriceParameters{Size: stringField(x.Size), Quality: stringField(x.Quality)}
	return result, nil
}

func decodeImageBase64(encoded string) ([]byte, bool) {
	if len(encoded) > base64.StdEncoding.EncodedLen(maxResponse) {
		return nil, false
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(decoded) > maxResponse {
		return nil, false
	}
	if _, err := media.ValidateImage(decoded); err != nil {
		return nil, false
	}
	return decoded, true
}

// Describe the URL check without recording the URL, hostname or query string.
func imageURLDiagnostic(raw string, _ []string) string {
	if raw == "" {
		return "missing"
	}
	if validResultURL(raw) {
		return "allowed"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "invalid_url"
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "invalid_scheme"
	}
	return "invalid_url"
}

// URLs, image bytes, prompts and upstream payloads must never be logged.
func invalidImageResponse(ctx context.Context, stage string, result upstreammedia.ImageResult, details ...any) (upstreammedia.ImageResult, error) {
	attrs := []any{"stage", stage}
	if panelGatewayRequestID.MatchString(result.RequestID) {
		attrs = append(attrs, "upstream_request_id", result.RequestID)
	}
	attrs = append(attrs, details...)
	slog.WarnContext(ctx, "xiaoxiao image response rejected", attrs...)
	return result, errors.Join(ErrResponse, upstreammedia.ErrResponse)
}

func stringField(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func mediaAPIError(err error) error {
	var response HTTPErrorResponse
	if errors.As(err, &response) {
		if response.Status >= 400 {
			return errors.Join(err, upstreammedia.ErrorBody{Status: response.Status, Body: response.Body})
		}
		return errors.Join(err, upstreammedia.HTTPError{Status: response.Status})
	}
	var status HTTPStatusError
	switch {
	case errors.As(err, &status):
		return errors.Join(err, upstreammedia.HTTPStatusError(status))
	case errors.Is(err, ErrTransport):
		return errors.Join(err, upstreammedia.ErrTransport)
	case errors.Is(err, ErrResponse):
		return errors.Join(err, upstreammedia.ErrResponse)
	case errors.Is(err, ErrCredential):
		return errors.Join(err, upstreammedia.ErrCredential)
	default:
		return err
	}
}

func mediaResultError(err error, requestID string) (upstreammedia.HTTPStatusError, []byte) {
	var response HTTPErrorResponse
	if errors.As(err, &response) {
		return upstreammedia.HTTPStatusError(response.Status), bytes.Clone(response.Body)
	}
	var status HTTPStatusError
	if errors.As(err, &status) {
		return upstreammedia.HTTPStatusError(status), nil
	}
	return 0, nil
}

func (c *Client) EditImageByURL(context.Context, map[string]json.RawMessage) (upstreammedia.ImageResult, error) {
	return upstreammedia.ImageResult{}, errors.Join(ErrUnsupported, upstreammedia.ErrImageInput)
}
func (c *Client) CreateGeminiImage(context.Context, string, string) (upstreammedia.ImageResult, error) {
	return upstreammedia.ImageResult{}, errors.Join(ErrUnsupported, upstreammedia.ErrImageInput)
}
func (c *Client) CreateGeminiImageWithReference(context.Context, string, string, []byte) (upstreammedia.ImageResult, error) {
	return upstreammedia.ImageResult{}, errors.Join(ErrUnsupported, upstreammedia.ErrImageInput)
}
func (c *Client) GetImageStatus(context.Context, string) (upstreammedia.ImageResult, error) {
	return upstreammedia.ImageResult{}, ErrUnsupported
}
func (c *Client) GetImageResult(context.Context, string) (upstreammedia.ImageResult, error) {
	return upstreammedia.ImageResult{}, ErrUnsupported
}

// Only the explicit task_id field can identify a task in an error response.
// Error object IDs and arbitrary response IDs must never be used for polling.
func responseTaskID(body []byte) string {
	if !generationJSON(body) {
		return ""
	}
	var envelope struct {
		TaskID string `json:"task_id"`
	}
	if json.Unmarshal(body, &envelope) != nil || !safeID.MatchString(envelope.TaskID) {
		return ""
	}
	return envelope.TaskID
}

// SubmitNativeImage preserves native options while retaining the normal
// production response validation and delivery path.
func (c *Client) SubmitNativeImage(ctx context.Context, body json.RawMessage, refs []upstreammedia.ImageEditReference) (upstreammedia.ImageResult, error) {
	fields := probeFields(body)
	if ctx == nil || fields == nil {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	preferInlineGeneration(fields)
	body, _ = json.Marshal(fields)
	path, contentType, payload := imageGenerationPath, "application/json", []byte(body)
	if len(refs) > 0 {
		var err error
		path = imageEditPath
		contentType, payload, err = imageMultipart(fields, refs, true)
		if err != nil {
			return upstreammedia.ImageResult{}, err
		}
	}
	if len(payload) > requestlimit.GenerationBytes {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageRequestTooLarge
	}
	return c.submitSingleImage(ctx, path, contentType, fields, payload)
}
