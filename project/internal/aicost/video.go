package aicost

import (
	"ai-drama-studio-server/internal/upstream"

	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstreammedia"
)

const (
	maxVideoRequestBytes = requestlimit.GenerationBytes
	maxVideoContentBytes = 128 << 20
	videoSubmitTimeout   = 3 * time.Minute
)

// CreateVideo submits a single JSON video task and returns the raw response.
// A transport error after submission has an unknown outcome. Do not retry the POST automatically.
func (c *Client) CreateVideo(ctx context.Context, payload json.RawMessage) ([]byte, error) {
	body, _, err := c.submitVideo(ctx, payload)
	return body, err
}

// CreateVideoTracked submits a single JSON video task. The request ID, when
// available, is returned even if the HTTP response or task metadata is invalid.
// A transport error after submission has an unknown outcome. Do not retry the POST automatically.
func (c *Client) CreateVideoTracked(ctx context.Context, payload json.RawMessage) (VideoResult, error) {
	body, requestID, err := c.submitVideo(ctx, payload)
	return trackedVideoResultForMode(body, requestID, err, upstream.RequiresLedgerRequestID(ctx))
}

func trackedVideoResultForMode(body []byte, requestID string, err error, requireLedgerID bool) (VideoResult, error) {
	result := VideoResult{RequestID: requestID}
	if err != nil {
		return result, err
	}
	status, err := parseVideoStatus(body)
	result.TaskID, result.Status, result.Progress = status.TaskID, status.Status, status.Progress
	result.FailureCode = status.FailureCode
	if requestID == "" && requireLedgerID {
		return result, ErrResponse
	}
	return result, err
}

func (c *Client) submitVideo(ctx context.Context, payload json.RawMessage) ([]byte, string, error) {
	if ctx == nil || !validVideoPayload(payload) {
		return nil, "", ErrVideoInput
	}
	return c.videoRequest(ctx, http.MethodPost, "/v1/videos", payload, "application/json", true)
}

func validVideoPayload(payload json.RawMessage) bool {
	return len(payload) > 0 && len(payload) <= maxVideoRequestBytes && json.Valid(payload) && bytes.TrimSpace(payload)[0] == '{'
}

// GetVideo retrieves task metadata using only a validated task ID, never a URL.
func (c *Client) GetVideo(ctx context.Context, taskID string) ([]byte, error) {
	if !validVideoTaskID(taskID) {
		return nil, ErrVideoInput
	}
	body, _, err := c.videoRequest(ctx, http.MethodGet, "/v1/videos/"+taskID, nil, "", true)
	return body, err
}

// GetVideoStatus retrieves the status of the requested task.
func (c *Client) GetVideoStatus(ctx context.Context, taskID string) (VideoStatus, error) {
	if !anonymousTaskPathAllowed(ctx, "/v1/videos/{id}") {
		return VideoStatus{}, ErrVideoInput
	}
	body, err := c.GetVideo(ctx, taskID)
	if err != nil {
		return VideoStatus{}, err
	}
	body, err = mappedAnonymousTask(ctx, body, "result_url", "url", "progress_text")
	if err != nil {
		return VideoStatus{}, err
	}
	status, err := parseVideoStatus(body)
	if err != nil || status.TaskID != taskID {
		return VideoStatus{}, ErrResponse
	}
	if upstreammedia.RequiresAnonymousResultURL(ctx) {
		c.applyAnonymousVideoReceipt(body, &status)
	}
	return status, nil
}

func (c *Client) applyAnonymousVideoReceipt(body []byte, status *VideoStatus) {
	switch strings.ToLower(status.Status) {
	case "completed", "succeeded", "success":
	default:
		return
	}
	var receipt struct {
		ResultURL  string          `json:"result_url"`
		VideoURL   string          `json:"video_url"`
		URL        string          `json:"url"`
		Duration   json.RawMessage `json:"duration_seconds"`
		Seconds    json.RawMessage `json:"seconds"`
		Width      json.RawMessage `json:"width"`
		Height     json.RawMessage `json:"height"`
		Resolution json.RawMessage `json:"resolution"`
	}
	if json.Unmarshal(body, &receipt) != nil {
		return
	}
	var result string
	for _, candidate := range []string{receipt.VideoURL, receipt.ResultURL, receipt.URL} {
		if candidate == "" {
			continue
		}
		if result != "" && candidate != result || !c.anonymousResultURL(candidate) {
			return
		}
		result = candidate
	}
	status.ResultURL = result
	var duration, seconds uint64
	validDuration := !hasImageValue(receipt.Duration) || json.Unmarshal(receipt.Duration, &duration) == nil
	validSeconds := !hasImageValue(receipt.Seconds) || json.Unmarshal(receipt.Seconds, &seconds) == nil
	if validDuration && validSeconds && (duration == 0 || seconds == 0 || duration == seconds) {
		status.DurationSeconds = max(duration, seconds)
	}
	_ = json.Unmarshal(receipt.Width, &status.Width)
	_ = json.Unmarshal(receipt.Height, &status.Height)
	_ = json.Unmarshal(receipt.Resolution, &status.Resolution)
}

func parseVideoStatus(body []byte) (VideoStatus, error) {
	var response struct {
		ID       string          `json:"id"`
		TaskID   string          `json:"task_id"`
		Status   string          `json:"status"`
		Progress json.RawMessage `json:"progress"`
		Error    json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &response) != nil ||
		response.ID != "" && response.TaskID != "" && response.ID != response.TaskID {
		return VideoStatus{}, ErrResponse
	}
	taskID := response.TaskID
	if taskID == "" {
		taskID = response.ID
	}
	if !validVideoTaskID(taskID) {
		return VideoStatus{}, ErrResponse
	}
	progress, err := parseProgress(response.Progress)
	if err != nil {
		return VideoStatus{}, err
	}
	phase := strings.ToLower(response.Status)
	switch phase {
	case "queued", "submitted", "pending", "processing", "running", "in_progress", "completed", "succeeded", "failed", "cancelled", "canceled", "error", "rejected", "content_filter", "not_start", "success", "failure":
		status := VideoStatus{TaskID: taskID, Status: response.Status, Progress: progress}
		if hasImageValue(response.Error) {
			switch phase {
			case "failed", "error", "failure", "rejected", "content_filter":
				status.FailureCode = mediaFailureCode(response.Error)
			default:
				return status, ErrResponse
			}
		}
		return status, nil
	default:
		return VideoStatus{}, ErrResponse
	}
}

// GetVideoContent retrieves the video through the fixed same-origin content path.
// Redirects, including redirects to result_url, are deliberately not followed.
func (c *Client) GetVideoContent(ctx context.Context, taskID string) ([]byte, error) {
	if !validVideoTaskID(taskID) {
		return nil, ErrVideoInput
	}
	body, _, err := c.videoRequest(ctx, http.MethodGet, "/v1/videos/"+taskID+"/content", nil, "", false)
	return body, err
}

func validVideoTaskID(id string) bool {
	if id == "" || len(id) > 200 {
		return false
	}
	for _, b := range []byte(id) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func (c *Client) videoRequest(ctx context.Context, method, path string, payload []byte, contentType string, jsonResponse bool) ([]byte, string, error) {
	if c == nil || c.http == nil || c.token == "" {
		return nil, "", ErrCredential
	}
	if method == http.MethodPost {
		var ok bool
		payload, ok = mappedMediaRequest(ctx, path, contentType, payload, maxVideoRequestBytes)
		if !ok {
			return nil, "", ErrVideoInput
		}
	}
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, reader)
	if err != nil {
		return nil, "", ErrTransport
	}
	// A POST must never be replayable by the transport if its outcome is unknown.
	if method == http.MethodPost {
		req.GetBody = nil
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if jsonResponse {
		req.Header.Set("Accept", "application/json")
	}
	var resp *http.Response
	if method == http.MethodPost {
		// Video submission can take longer than ordinary API requests. Keep
		// the caller's cancellation and deadline, and never replay the POST.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, videoSubmitTimeout)
		defer cancel()
		req = req.WithContext(ctx)
		resp, err = c.submitNoRedirect(req)
	} else {
		resp, err = c.http.Do(req)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", ErrTransport
	}
	defer resp.Body.Close()
	var requestID string
	requestID = upstream.CaptureLedgerRequestID(ctx, resp.Header.Values(upstream.LedgerRequestIDHeader))
	if resp.StatusCode != http.StatusOK && !(method == http.MethodPost && resp.StatusCode == http.StatusAccepted) {
		return nil, requestID, HTTPStatusError(resp.StatusCode)
	}
	limit := maxVideoContentBytes
	if jsonResponse {
		limit = maxResponseBytes
	}
	if resp.ContentLength > int64(limit) {
		return nil, requestID, ErrResponse
	}
	resultReader := io.Reader(io.LimitReader(resp.Body, int64(limit)+1))
	if !jsonResponse {
		resultReader = media.ObserveDownloadBody(ctx, resp, resultReader)
	}
	body, err := io.ReadAll(resultReader)
	if err != nil {
		if ctx.Err() != nil {
			return nil, requestID, ctx.Err()
		}
		return nil, requestID, ErrResponse
	}
	if len(body) == 0 || len(body) > limit {
		return nil, requestID, ErrResponse
	}
	if jsonResponse && (!json.Valid(body) || bytes.TrimSpace(body)[0] != '{') {
		return nil, requestID, ErrResponse
	}
	if method == http.MethodPost && jsonResponse {
		body, err = mappedMediaResponse(ctx, body, limit, "result_url", "url", "progress_text")
		if err != nil {
			return nil, requestID, err
		}
	}
	return body, requestID, nil
}
