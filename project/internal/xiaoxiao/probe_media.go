package xiaoxiao

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	urlpkg "net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstreammedia"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

// ProbeImage sends a synchronous diagnostic request and previews its first image. Zero
// references uses JSON generation; nonzero references use one multipart edit.
// A paid request cannot fall back from one form to the other.
func (c *Client) ProbeImage(ctx context.Context, raw json.RawMessage, references []upstreammedia.ImageEditReference) (upstreammedia.ImageResult, error) {
	if len(raw) > requestlimit.GenerationBytes {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageRequestTooLarge
	}
	fields := probeFields(raw)
	if ctx == nil || fields == nil || len(references) > upstreammedia.MaxImageEditReferences {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	var count int
	if n := fields["n"]; n != nil && (json.Unmarshal(n, &count) != nil || count < 1 || count > 4) {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	// The new generation quality contract is single-output. Do not change
	// the pre-existing diagnostic shape for other requests or image edits.
	singleQuality := len(references) == 0 && fields["quality"] != nil
	if singleQuality && (!xiao.ValidImageQuality(stringField(fields["quality"])) || count > 1) {
		return upstreammedia.ImageResult{}, upstreammedia.ErrImageInput
	}
	path, contentType, payload := imageGenerationPath, "application/json", []byte(raw)
	if len(references) > 0 {
		var err error
		path = imageEditPath
		contentType, payload, err = probeImageMultipart(fields, references)
		if err != nil {
			return upstreammedia.ImageResult{}, err
		}
	}
	b, requestID, err := c.requestWithContentType(ctx, http.MethodPost, path, contentType, payload)
	if err != nil {
		return upstreammedia.ImageResult{RequestID: requestID}, mediaAPIError(err)
	}
	var output struct {
		RequestID string          `json:"request_id"`
		Status    string          `json:"status"`
		TaskID    json.RawMessage `json:"task_id"`
		Error     json.RawMessage `json:"error"`
		Data      []struct {
			URL    string `json:"url"`
			Base64 string `json:"b64_json"`
		} `json:"data"`
	}
	if !probeJSONObject(b) || json.Unmarshal(b, &output) != nil {
		return upstreammedia.ImageResult{RequestID: requestID}, mediaAPIError(ErrResponse)
	}
	result := upstreammedia.ImageResult{RequestID: responseID(ctx, requestID, output.RequestID)}
	if len(output.Data) < 1 || len(output.Data) > 4 || singleQuality && len(output.Data) != 1 || hasError(output.Error) ||
		output.Status != "" && videoStatus(output.Status) != "succeeded" || hasError(output.TaskID) && string(output.TaskID) != `""` {
		return result, mediaAPIError(ErrResponse)
	}
	image := output.Data[0]
	if image.URL != "" && image.Base64 == "" && validResultURL(image.URL) {
		return upstreammedia.NewSynchronousImageResult(result.RequestID, image.URL, nil), nil
	}
	if image.URL == "" && image.Base64 != "" {
		data, err := base64.StdEncoding.DecodeString(image.Base64)
		if err == nil {
			if _, err := media.ValidateImage(data); err == nil {
				return upstreammedia.NewSynchronousImageResult(result.RequestID, "", data), nil
			}
		}
	}
	return result, mediaAPIError(ErrResponse)
}

var nativeFormField = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_\[\].-]{0,127}$`)
var probeFormField = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

func probeImageMultipart(fields map[string]json.RawMessage, references []upstreammedia.ImageEditReference) (string, []byte, error) {
	return imageMultipart(fields, references, false)
}

func imageMultipart(fields map[string]json.RawMessage, references []upstreammedia.ImageEditReference, native bool) (string, []byte, error) {
	var payload bytes.Buffer
	form := multipart.NewWriter(&payload)
	partName := "image"
	if len(references) > 1 || stringField(fields["model"]) == "gpt-image-2" {
		partName = "image[]"
	}
	for _, ref := range references {
		if len(ref.Data) > requestlimit.GenerationBytes-payload.Len() {
			return "", nil, upstreammedia.ErrImageRequestTooLarge
		}
		switch ref.Extension {
		case "png", "jpeg", "webp":
		default:
			return "", nil, upstreammedia.ErrImageInput
		}
		mimeType, err := media.ValidateImage(ref.Data)
		if err != nil || mimeType != "image/"+ref.Extension {
			return "", nil, upstreammedia.ErrImageInput
		}
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", `form-data; name="`+partName+`"; filename="reference.`+ref.Extension+`"`)
		header.Set("Content-Type", mimeType)
		part, err := form.CreatePart(header)
		if err != nil {
			return "", nil, upstreammedia.ErrImageInput
		}
		if len(ref.Data) > requestlimit.GenerationBytes-payload.Len() {
			return "", nil, upstreammedia.ErrImageRequestTooLarge
		}
		if _, err := part.Write(ref.Data); err != nil {
			return "", nil, upstreammedia.ErrImageInput
		}
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		raw := bytes.TrimSpace(fields[name])
		stem := strings.ToLower(name)
		if len(raw) == 0 || native && !nativeFormField.MatchString(name) ||
			!native && (!probeFormField.MatchString(name) || stem == "image" || stem == "images" || stem == "mask" ||
				raw[0] == '[' || raw[0] == '{' || bytes.Equal(raw, []byte("null"))) {
			return "", nil, upstreammedia.ErrImageInput
		}
		value := string(raw)
		if raw[0] == '"' {
			value = stringField(raw)
		}
		if len(value) > requestlimit.GenerationBytes-payload.Len() {
			return "", nil, upstreammedia.ErrImageRequestTooLarge
		}
		if err := form.WriteField(name, value); err != nil {
			return "", nil, upstreammedia.ErrImageInput
		}
	}
	if err := form.Close(); err != nil {
		return "", nil, upstreammedia.ErrImageInput
	}
	if payload.Len() > requestlimit.GenerationBytes {
		return "", nil, upstreammedia.ErrImageRequestTooLarge
	}
	return form.FormDataContentType(), payload.Bytes(), nil
}

const probeVideoPath = "/v1/videos"

type probeVideoEnvelope struct {
	videoEnvelope
	TaskID     string          `json:"task_id"`
	VideoURL   string          `json:"video_url"`
	Seconds    json.RawMessage `json:"seconds"`
	Width      json.RawMessage `json:"width"`
	Height     json.RawMessage `json:"height"`
	Resolution json.RawMessage `json:"resolution"`
}

// ProbeVideo sends exactly the configured model JSON to the official video
// endpoint. When omitted, seconds use the upstream default. It never rewrites the model,
// injects production defaults, or repeats a paid submission.
func (c *Client) ProbeVideo(ctx context.Context, raw json.RawMessage) (upstreammedia.VideoResult, error) {
	fields := probeFields(raw)
	if ctx == nil || fields == nil || fields["seconds"] != nil && positiveProbeSeconds(fields["seconds"]) == 0 || fields["duration"] != nil {
		return upstreammedia.VideoResult{}, upstreammedia.ErrVideoInput
	}
	return c.submitOpenAIVideo(ctx, raw)
}

func (c *Client) submitOpenAIVideo(ctx context.Context, raw json.RawMessage) (upstreammedia.VideoResult, error) {
	b, requestID, err := c.request(ctx, http.MethodPost, probeVideoPath, raw)
	result := upstreammedia.VideoResult{RequestID: requestID}
	if err != nil {
		result.TaskID = responseTaskID(b)
		status, body := mediaResultError(err, requestID)
		result.HTTPStatus, result.ErrorBody = int(status), body
		return result, mediaAPIError(err)
	}
	output, err := parseProbeVideo(b)
	result.RequestID = responseID(ctx, requestID, output.RequestID)
	result.TaskID, result.Status, result.Progress = output.ID, output.Status, videoProgress(output.Progress)
	if err == nil && output.Status == "succeeded" && (output.VideoURL != "" || len(output.Outputs) != 0) {
		_, err = c.probeVideoURL(output)
	}
	return result, mediaAPIError(err)
}

func parseProbeVideo(b []byte) (probeVideoEnvelope, error) {
	var output probeVideoEnvelope
	if !probeJSONObject(b) || json.Unmarshal(b, &output) != nil ||
		output.ID != "" && output.TaskID != "" && output.ID != output.TaskID {
		return probeVideoEnvelope{}, ErrResponse
	}
	if output.ID == "" {
		output.ID = output.TaskID
	}
	if !safeID.MatchString(output.ID) {
		output.ID = ""
		return output, ErrResponse
	}
	output.Status = videoStatus(output.Status)
	if output.Status == "" || output.Status != "failed" && hasError(output.Error) {
		return output, ErrResponse
	}
	return output, nil
}

func positiveProbeSeconds(raw json.RawMessage) uint64 {
	var quoted string
	if len(raw) != 0 && raw[0] == '"' {
		if json.Unmarshal(raw, &quoted) != nil {
			return 0
		}
		raw = json.RawMessage(quoted)
	}
	seconds, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil {
		return 0
	}
	return seconds
}

func (c *Client) probeVideoURL(output probeVideoEnvelope) (string, error) {
	url := output.VideoURL
	if len(output.Outputs) > 0 {
		if len(output.Outputs) != 1 || url != "" && output.Outputs[0].DownloadURL != "" && output.Outputs[0].DownloadURL != url {
			return "", ErrResponse
		}
		if url == "" {
			url = output.Outputs[0].DownloadURL
		}
	}
	if !validResultURL(url) {
		return "", ErrResponse
	}
	return url, nil
}

func (c *Client) pollProbeVideo(ctx context.Context, id string) (probeVideoEnvelope, error) {
	if ctx == nil || !safeID.MatchString(id) {
		return probeVideoEnvelope{}, upstreammedia.ErrVideoInput
	}
	b, _, err := c.request(ctx, http.MethodGet, probeVideoPath+"/"+id, nil)
	if err != nil {
		return probeVideoEnvelope{}, mediaAPIError(err)
	}
	output, err := parseProbeVideo(b)
	if err != nil || output.ID != id {
		return probeVideoEnvelope{}, mediaAPIError(ErrResponse)
	}
	if output.Status == "succeeded" {
		if _, err := c.probeVideoURL(output); err != nil {

			return probeVideoEnvelope{}, mediaAPIError(err)
		}
	}
	return output, nil
}

// ProbeVideoStatus observes only the original ID; it never follows a URL
// supplied by the caller and does not download or expose private asset URLs.
func (c *Client) ProbeVideoStatus(ctx context.Context, id string) (upstreammedia.VideoStatus, error) {
	output, err := c.pollProbeVideo(ctx, id)
	if err != nil {
		return upstreammedia.VideoStatus{}, err
	}
	status := upstreammedia.VideoStatus{TaskID: output.ID, Status: output.Status, Progress: videoProgress(output.Progress)}
	if output.Status == "succeeded" {
		seconds, width, height := output.Seconds, output.Width, output.Height
		resolution := output.Resolution
		if len(output.Outputs) == 1 {
			md := output.Outputs[0].Metadata
			if md.DurationSeconds != nil {
				seconds = md.DurationSeconds
			}
			if md.Width != nil {
				width = md.Width
			}
			if md.Height != nil {
				height = md.Height
			}
			if md.Resolution != nil {
				resolution = md.Resolution
			}
		}
		status.DurationSeconds = positiveProbeSeconds(seconds)
		status.Width, status.Height = probeVideoDimension(width), probeVideoDimension(height)
		status.Resolution = strings.ToLower(strings.TrimSpace(stringField(resolution)))
	}
	return status, nil
}

func probeVideoDimension(raw json.RawMessage) int {
	if raw == nil {
		return 0
	}
	var px int
	if json.Unmarshal(raw, &px) != nil || px < 1 || px > 8192 {
		return -1
	}
	return px
}

// ProbeVideoContent rechecks the original task, then downloads the result
// using the separate, credentialless and DNS-pinned media transport.
func (c *Client) ProbeVideoContent(ctx context.Context, id string) ([]byte, error) {
	return c.downloadProbeVideo(ctx, "xiaoxiao-probe", id)
}

func (c *Client) downloadProbeVideo(ctx context.Context, model, id string) ([]byte, error) {
	output, err := c.pollProbeVideo(ctx, id)
	if err != nil {
		return nil, err
	}
	if output.Status != "succeeded" || c.fetchMedia == nil {
		return nil, mediaAPIError(ErrResponse)
	}
	url, err := c.probeVideoURL(output)
	if err != nil {
		return nil, mediaAPIError(err)
	}
	b, mimeType, err := c.fetchVideoResult(ctx, model, url)
	if errors.Is(err, media.ErrResultExpired) || errors.Is(err, upstreammedia.ErrVideoResultExpired) {
		return nil, upstreammedia.ErrVideoResultExpired
	}
	if err != nil || mimeType != "video/mp4" || media.ValidateVideo(b) != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, mediaAPIError(ErrResponse)
	}
	return b, nil
}

func (c *Client) fetchVideoResult(ctx context.Context, model, url string) ([]byte, string, error) {
	var b []byte
	var mimeType string
	var err error
	parsed, parseErr := urlpkg.Parse(url)
	if parseErr == nil && parsed.Scheme == "https" && parsed.Host == "xiaoxiao.lat" && parsed.User == nil && validResultURL(url) {
		// Official results can require authentication. Start with the
		// credentialed transport to avoid waiting for an anonymous download
		// to stall before retrying the same URL.
		b, mimeType, err = c.downloadOfficialVideo(ctx, url)
		if errors.Is(err, ErrResponse) && ctx.Err() == nil {
			b, mimeType, err = c.fetchMedia(ctx, model, media.VideoGeneration, url, c.mediaHosts)
		}
	} else {
		b, mimeType, err = c.fetchMedia(ctx, model, media.VideoGeneration, url, c.mediaHosts)
	}
	return b, mimeType, err
}

// downloadOfficialVideo uses the fixed supplier origin only. The API client
// verifies TLS and refuses redirects. Credentials never reach a result CDN.
func (c *Client) downloadOfficialVideo(ctx context.Context, raw string) ([]byte, string, error) {
	u, err := urlpkg.Parse(raw)
	if ctx == nil || err != nil || u.Scheme != "https" || u.Host != "xiaoxiao.lat" ||
		u.User != nil || !validResultURL(raw) {
		return nil, "", ErrResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", ErrResponse
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "video/mp4")
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", ErrTransport
	}
	defer resp.Body.Close()
	const maxVideoBytes = media.MaxGeneratedVideoBytes
	if resp.StatusCode == http.StatusGone {
		return nil, "", upstreammedia.ErrVideoResultExpired
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxVideoBytes {
		return nil, "", ErrResponse
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || typ != "video/mp4" {
		return nil, "", ErrResponse
	}
	data, err := io.ReadAll(media.ObserveDownloadBody(ctx, resp, io.LimitReader(resp.Body, maxVideoBytes+1)))
	if err != nil || media.ValidateVideo(data) != nil {
		return nil, "", ErrResponse
	}
	return data, typ, nil
}
