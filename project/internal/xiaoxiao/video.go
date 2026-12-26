package xiaoxiao

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstreammedia"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

type videoEnvelope struct {
	ID        string          `json:"id"`
	RequestID string          `json:"request_id"`
	Status    string          `json:"status"`
	Progress  json.RawMessage `json:"progress"`
	Error     json.RawMessage `json:"error"`
	Outputs   []videoOutput   `json:"outputs"`
}

type videoOutput struct {
	DownloadURL string `json:"download_url"`
	Metadata    struct {
		DurationSeconds json.RawMessage `json:"durationSeconds"`
		Width           json.RawMessage `json:"width"`
		Height          json.RawMessage `json:"height"`
		Resolution      json.RawMessage `json:"resolution"`
	} `json:"metadata"`
}

func (c *Client) CreateVideoTracked(ctx context.Context, p json.RawMessage) (upstreammedia.VideoResult, error) {
	return c.CreateVideoWithContract(ctx, xiao.LegacyVideoContract(), p)
}

// CreateVideoWithContract submits once under the exact frozen supplier
// contract. The original task ID is retained if its receipt cannot be read.
func (c *Client) CreateVideoWithContract(ctx context.Context, spec xiao.VideoContract, p json.RawMessage) (upstreammedia.VideoResult, error) {
	if ctx == nil {
		return upstreammedia.VideoResult{}, upstreammedia.ErrVideoInput
	}
	fields := probeFields(p)
	fields, _, ok := spec.Normalize(fields)
	if !ok {
		return upstreammedia.VideoResult{}, upstreammedia.ErrVideoInput
	}
	if spec.FramesOnly {
		if first := fields["start_frame"]; first != nil {
			fields["first_frame"] = first
			delete(fields, "start_frame")
		}
		if last := fields["end_frame"]; last != nil {
			fields["last_frame"] = last
			delete(fields, "end_frame")
		}
	}
	body, _ := json.Marshal(fields)
	if len(body) > requestlimit.GenerationBytes {
		return upstreammedia.VideoResult{}, upstreammedia.ErrVideoInput
	}
	if spec.Model != xiao.LegacyVideoModel || spec.PromptOnly || spec.FramesOnly {
		return c.submitOpenAIVideo(ctx, body)
	}
	b, id, err := c.request(ctx, http.MethodPost, "/v1/videos", body)
	result := upstreammedia.VideoResult{RequestID: id}
	if err != nil {
		result.TaskID = responseTaskID(b)
		status, body := mediaResultError(err, id)
		result.HTTPStatus, result.ErrorBody = int(status), body
		return result, mediaAPIError(err)
	}
	var x videoEnvelope
	if json.Unmarshal(b, &x) != nil {
		return result, ErrResponse
	}
	result.RequestID = responseID(ctx, id, x.RequestID)
	if !safeID.MatchString(x.ID) {
		return result, ErrResponse
	}
	result.TaskID, result.Status, result.Progress = x.ID, videoStatus(x.Status), videoProgress(x.Progress)
	if result.Status == "" || result.Status != "failed" && hasError(x.Error) {
		return result, ErrResponse
	}
	return result, nil
}

func videoStatus(status string) string {
	switch strings.ToLower(status) {
	case "queued", "pending", "submitted", "not_started", "not_start":
		return "queued"
	case "running", "processing", "in_progress":
		return "processing"
	case "success", "succeeded", "completed":
		return "succeeded"
	case "failed", "failure", "rejected", "error", "canceled", "cancelled", "content_filter":
		return "failed"
	default:
		return ""
	}
}

func videoProgress(raw json.RawMessage) *float64 {
	var p *float64
	if json.Unmarshal(raw, &p) == nil && p != nil && *p >= 0 && *p <= 100 {
		return p
	}
	return nil
}

func hasError(raw json.RawMessage) bool { return len(raw) != 0 && string(raw) != "null" }

func (c *Client) pollVideo(ctx context.Context, id string) (videoEnvelope, error) {
	var x videoEnvelope
	if !safeID.MatchString(id) || ctx == nil {
		return x, upstreammedia.ErrVideoInput
	}
	b, _, err := c.request(ctx, http.MethodGet, "/v1/videos/"+id, nil)
	if err != nil {
		return x, mediaAPIError(err)
	}
	if json.Unmarshal(b, &x) != nil || x.ID != id {
		return videoEnvelope{}, ErrResponse
	}
	x.Status = videoStatus(x.Status)
	if x.Status == "" || x.Status != "failed" && hasError(x.Error) {
		return videoEnvelope{}, ErrResponse
	}
	if x.Status == "succeeded" && (len(x.Outputs) != 1 || !validResultURL(x.Outputs[0].DownloadURL)) {
		return videoEnvelope{}, ErrResponse
	}
	return x, nil
}

func (c *Client) GetVideoStatus(ctx context.Context, id string) (upstreammedia.VideoStatus, error) {
	x, err := c.pollVideo(ctx, id)
	if err != nil {
		return upstreammedia.VideoStatus{}, err
	}
	status := upstreammedia.VideoStatus{TaskID: x.ID, Status: x.Status, Progress: videoProgress(x.Progress)}
	if x.Status == "succeeded" {
		metadata := x.Outputs[0].Metadata
		var resolution string
		if json.Unmarshal(metadata.Resolution, &resolution) == nil {
			status.Resolution = strings.ToLower(strings.TrimSpace(resolution))
		}
		var duration uint64
		if json.Unmarshal(metadata.DurationSeconds, &duration) == nil && duration > 0 {
			status.DurationSeconds = duration
		}
		if metadata.Width != nil {
			var width int
			if json.Unmarshal(metadata.Width, &width) == nil && width > 0 && width <= 8192 {
				status.Width = width
			} else {
				status.Width = -1 // Do not confuse malformed metadata with a legacy omission.
			}
		}
		var height int
		if json.Unmarshal(metadata.Height, &height) == nil && height > 0 && height <= 8192 {
			status.Height = height
		}
	}
	return status, nil
}

// GetVideoContent rechecks the exact original task before fetching its single
// completed output using the credentialless result transport.
func (c *Client) GetVideoContent(ctx context.Context, id string) ([]byte, error) {
	return c.getVideoContent(ctx, xiao.LegacyVideoModel, id)
}

func (c *Client) GetVideoStatusWithContract(ctx context.Context, spec xiao.VideoContract, hosts []string, id string) (upstreammedia.VideoStatus, error) {
	if !spec.Valid() {
		return upstreammedia.VideoStatus{}, upstreammedia.ErrVideoInput
	}
	c = c.withFrozenVideoHosts(hosts)
	if spec.Model == xiao.LegacyVideoModel && !spec.PromptOnly && !spec.FramesOnly {
		return c.GetVideoStatus(ctx, id)
	}
	return c.ProbeVideoStatus(ctx, id)
}

func (c *Client) GetVideoContentWithContract(ctx context.Context, spec xiao.VideoContract, hosts []string, id string) ([]byte, error) {
	if !spec.Valid() {
		return nil, upstreammedia.ErrVideoInput
	}
	c = c.withFrozenVideoHosts(hosts)
	if spec.Model == xiao.LegacyVideoModel && (spec.PromptOnly || spec.FramesOnly) {
		return c.downloadProbeVideo(ctx, "xiaoxiao-video", id)
	}
	return c.getVideoContent(ctx, spec.Model, id)
}

// A frozen allowlist cannot be silently expanded by a later deployment; a
// revoked current host must also never be contacted by historical jobs.
func (c *Client) withFrozenVideoHosts(hosts []string) *Client {
	copy := *c
	copy.mediaHosts = nil
	for _, current := range c.mediaHosts {
		// Historical contracts recorded the API hostname alone. The
		// supplier also returns result links on its official origin.
		// Permit only this reviewed alias while it remains currently allowed.
		officialOriginAlias := current == "xiaoxiao.lat" && slices.Contains(hosts, "api.xiaoxiao.lat")
		if slices.Contains(hosts, current) || officialOriginAlias {
			copy.mediaHosts = append(copy.mediaHosts, current)
		}
	}
	return &copy
}

func (c *Client) getVideoContent(ctx context.Context, model, id string) ([]byte, error) {
	if model != xiao.LegacyVideoModel {
		// Registry identifiers are local policy keys, not model names; supplier
		// IDs can contain spaces (and are already bound to the original task).
		return c.downloadProbeVideo(ctx, "xiaoxiao-video", id)
	}
	x, err := c.pollVideo(ctx, id)
	if err != nil {
		return nil, err
	}
	if x.Status != "succeeded" {
		return nil, ErrResponse
	}
	b, mime, err := c.fetchVideoResult(ctx, model, x.Outputs[0].DownloadURL)
	if errors.Is(err, upstreammedia.ErrVideoResultExpired) || errors.Is(err, media.ErrResultExpired) {
		return nil, upstreammedia.ErrVideoResultExpired
	}
	if err != nil || mime != "video/mp4" {
		return nil, ErrResponse
	}
	return b, nil
}

func (c *Client) CreateVideoMultipartTracked(context.Context, json.RawMessage, []upstreammedia.VideoUpload) (upstreammedia.VideoResult, error) {
	return upstreammedia.VideoResult{}, errors.Join(ErrUnsupported, upstreammedia.ErrVideoInput)
}
