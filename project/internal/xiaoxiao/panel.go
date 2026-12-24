package xiaoxiao

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const PanelOrigin = "https://xiaoxiao.lat"

const (
	maxPanelResponse = 2 << 20
	MaxPanelPage     = 10000
	MaxPanelPageSize = 100
)

var ErrPanelQuery = errors.New("xiaoxiao panel query invalid")

// PanelClient uses a separate caller-supplied panel access token, cannot submit
// generation, and does not represent a verified billing ledger.
type PanelClient struct {
	token   string
	http    *http.Client
	billing panelBillingLane
}

func (c *PanelClient) String() string   { return "xiaoxiao.PanelClient(redacted)" }
func (c *PanelClient) GoString() string { return c.String() }

func NewPanelClient(token string, wrap ...func(http.RoundTripper) http.RoundTripper) (*PanelClient, error) {
	if !validToken(token) {
		return nil, ErrCredential
	}
	client, err := newHTTPClient(wrap)
	if err != nil {
		return nil, err
	}
	client.Timeout = 15 * time.Second
	return &PanelClient{token: token, http: client}, nil
}

// PanelAccount contains only the observed numeric account totals, in vendor
// quota units. They are not platform wallet balances or monetary amounts.
type PanelAccount struct {
	Quota        int64 `json:"quota"`
	UsedQuota    int64 `json:"used_quota"`
	RequestCount int64 `json:"request_count"`
}

type PanelLog struct {
	ID        int64  `json:"id"`
	RequestID string `json:"request_id"`
	Quota     *int64 `json:"quota"` // nil distinguishes unavailable quota from zero
	Type      int    `json:"type"`
	ModelName string `json:"model_name"`
}

type PanelTask struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
	Quota  *int64 `json:"quota"` // vendor quota, not net paid amount
}

type PanelPage[T any] struct {
	Items    []T   `json:"items"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	Total    int64 `json:"total"`
}

func (c *PanelClient) Account(ctx context.Context) (PanelAccount, error) {
	var wire struct {
		Quota        *int64 `json:"quota"`
		UsedQuota    *int64 `json:"used_quota"`
		RequestCount *int64 `json:"request_count"`
	}
	if err := c.get(ctx, "/api/user/self", nil, &wire); err != nil {
		return PanelAccount{}, err
	}
	if wire.Quota == nil || wire.UsedQuota == nil || wire.RequestCount == nil || *wire.UsedQuota < 0 || *wire.RequestCount < 0 {
		return PanelAccount{}, ErrResponse
	}
	return PanelAccount{Quota: *wire.Quota, UsedQuota: *wire.UsedQuota, RequestCount: *wire.RequestCount}, nil
}

func (c *PanelClient) Logs(ctx context.Context, page, pageSize int) (PanelPage[PanelLog], error) {
	out, err := scanPanelPage[PanelLog](ctx, c, "/api/log/self", page, pageSize)
	if err != nil {
		return out, err
	}
	for _, item := range out.Items {
		if item.ID <= 0 || item.RequestID != "" && !safeID.MatchString(item.RequestID) || item.ModelName != "" && !validModelID(item.ModelName) {
			return PanelPage[PanelLog]{}, ErrResponse
		}
	}
	return out, nil
}

func (c *PanelClient) Tasks(ctx context.Context, page, pageSize int) (PanelPage[PanelTask], error) {
	out, err := scanPanelPage[PanelTask](ctx, c, "/api/task/self", page, pageSize)
	if err != nil {
		return out, err
	}
	for _, item := range out.Items {
		if !safeID.MatchString(item.TaskID) || !safeID.MatchString(item.Status) {
			return PanelPage[PanelTask]{}, ErrResponse
		}
	}
	return out, nil
}

// LogsForRequest returns exact matches from one bounded page, never unrelated
// rows. A missing match on this page does not prove nonexistence or no charge.
func (c *PanelClient) LogsForRequest(ctx context.Context, requestID string, page, pageSize int) ([]PanelLog, error) {
	if !safeID.MatchString(requestID) {
		return nil, ErrPanelQuery
	}
	listed, err := c.Logs(ctx, page, pageSize)
	if err != nil {
		return nil, err
	}
	return exactMatches(listed.Items, func(log PanelLog) bool { return log.RequestID == requestID }), nil
}

// TasksForID returns exact matches from one bounded page. It does not assume
// the vendor will deduplicate multiple records for the same identifier.
func (c *PanelClient) TasksForID(ctx context.Context, taskID string, page, pageSize int) ([]PanelTask, error) {
	if !safeID.MatchString(taskID) {
		return nil, ErrPanelQuery
	}
	listed, err := c.Tasks(ctx, page, pageSize)
	if err != nil {
		return nil, err
	}
	return exactMatches(listed.Items, func(task PanelTask) bool { return task.TaskID == taskID }), nil
}

func exactMatches[T any](items []T, match func(T) bool) []T {
	out := []T{}
	for _, item := range items {
		if match(item) {
			out = append(out, item)
		}
	}
	return out
}

func scanPanelPage[T any](ctx context.Context, c *PanelClient, path string, page, pageSize int) (PanelPage[T], error) {
	return scanPanelPageWithQuery[T](ctx, c.get, path, page, pageSize, nil)
}

func scanPanelPageWithQuery[T any](ctx context.Context, get func(context.Context, string, url.Values, any) error, path string, page, pageSize int, query url.Values) (PanelPage[T], error) {
	var result PanelPage[T]
	if page < 1 || page > MaxPanelPage || pageSize < 1 || pageSize > MaxPanelPageSize {
		return result, ErrPanelQuery
	}
	if query == nil {
		query = make(url.Values)
	}
	query.Set("p", strconv.Itoa(page))
	query.Set("page_size", strconv.Itoa(pageSize))
	var wire struct {
		Items    []T    `json:"items"`
		Page     int    `json:"page"`
		PageSize int    `json:"page_size"`
		Total    *int64 `json:"total"`
	}
	if err := get(ctx, path, query, &wire); err != nil {
		return result, err
	}
	if wire.Items == nil || wire.Page != page || wire.PageSize < 1 || wire.PageSize > pageSize || len(wire.Items) > wire.PageSize || wire.Total == nil || *wire.Total < int64(len(wire.Items)) {
		return result, ErrResponse
	}
	return PanelPage[T]{Items: wire.Items, Page: wire.Page, PageSize: wire.PageSize, Total: *wire.Total}, nil
}

func (c *PanelClient) get(ctx context.Context, path string, query url.Values, result any) error {
	return c.getPanel(ctx, path, query, result, false)
}

func (c *PanelClient) getBilling(ctx context.Context, path string, query url.Values, result any) error {
	return c.getPanel(ctx, path, query, result, true)
}

func (c *PanelClient) getPanel(ctx context.Context, path string, query url.Values, result any, billing bool) error {
	if c == nil || c.http == nil || !validToken(c.token) {
		return ErrCredential
	}
	if ctx == nil {
		return ErrPanelQuery
	}
	switch path {
	case "/api/log/self", "/api/task/self", "/api/user/self", "/api/status":
	default:
		return ErrPanelQuery
	}
	endpoint := PanelOrigin + path
	if len(query) != 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ErrPanelQuery
	}
	if path != "/api/status" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/json")
	if billing {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.billing.acquire(time.Now()); err != nil {
			return err
		}
		defer c.billing.release()
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrTransport
	}
	defer resp.Body.Close()
	if billing && resp.StatusCode == http.StatusTooManyRequests {
		return c.billing.observe429(time.Now(), resp.Header.Get("Retry-After"))
	}
	if resp.StatusCode != http.StatusOK {
		return HTTPStatusError(resp.StatusCode)
	}
	if resp.ContentLength > maxPanelResponse {
		return ErrResponse
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxPanelResponse+1))
	if err != nil || len(b) > maxPanelResponse {
		return ErrResponse
	}
	var envelope struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(b, &envelope) != nil || !envelope.Success || !validObject(envelope.Data) || json.Unmarshal(envelope.Data, result) != nil {
		return ErrResponse
	}
	return nil
}
