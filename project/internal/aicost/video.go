package aicost

import (
	"ai-drama-studio-server/internal/upstream"

	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"ai-drama-studio-server/internal/requestlimit"
)

const (
	maxVideoRequestBytes = requestlimit.GenerationBytes
	maxVideoContentBytes = 128 << 20
)

var ErrVideoInput = errors.New("aicost video input invalid or too large")

// VideoResult contains reconciliation metadata for a video submission.
type VideoResult struct {
	RequestID   string
	TaskID      string
	Status      string
	Progress    *float64
	FailureCode string
}

// VideoStatus contains the task ID and upstream status from a video poll.
type VideoStatus struct {
	TaskID string
	Status string
	// Progress is the optional upstream percentage, never inferred from status.
	Progress    *float64
	FailureCode string // fixed allowlist; no upstream error text
}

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
	// An identified terminal response proves delivery failed, never how much
	// the provider billed. Successful/active acknowledgements need the ID.
	if requestID == "" && requireLedgerID && (err != nil || !mediaFailureStatus(status.Status)) {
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
	body, err := c.GetVideo(ctx, taskID)
	if err != nil {
		return VideoStatus{}, err
	}
	status, err := parseVideoStatus(body)
	if err != nil || status.TaskID != taskID {
		return VideoStatus{}, ErrResponse
	}
	return status, nil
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
			if !mediaFailureStatus(phase) {
				return status, ErrResponse
			}
			status.FailureCode = mediaFailureCode(response.Error)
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
	resp, err := c.http.Do(req)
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
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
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
	return body, requestID, nil
}
