package jobs

import (
	"context"
	"encoding/json"
	"math"
	"time"
)

// TaskMediaResult contains only downloadable, owner-scoped media outputs.
type TaskMediaResult struct {
	Outputs []MediaOutput `json:"outputs"`
}
type MediaOutput struct {
	Type      string     `json:"type"`
	URL       string     `json:"url"`
	MIMEType  string     `json:"mime_type,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}
type TaskError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// TaskMediaResultResolver resolves a page in one database query. Empty key means
// session-owner scope; a nonempty key must additionally constrain the query.
type TaskMediaResultResolver interface {
	ResolveMediaResults(context.Context, string, string, []string) (map[string]*TaskMediaResult, error)
}

func (s *Service) WithMediaResults(resolver TaskMediaResultResolver) *Service {
	s.mediaResults = resolver
	return s
}

// Media progress in storage is stage-local. Convert exactly once at the
// public boundary; internal workers and operator evidence retain raw values.
func publicMediaProgress(p *GenerationProgress, status string, updated time.Time) *GenerationProgress {
	if status == "completed" {
		percent := 100.0
		return &GenerationProgress{Stage: "completed", Percent: &percent, UpdatedAt: updated}
	}
	if p == nil || status == "failed" || status == "unknown" {
		return nil
	}
	out := *p
	out.CacheRequired = false
	switch p.Stage {
	case "queued":
		out.Stage = "queued"
		v := 0.0
		out.Percent = &v
	case "generating":
		out.Stage = "generating"
		if p.Percent != nil {
			v := *p.Percent
			if p.CacheRequired {
				v /= 2
			} else {
				v = math.Min(v, 99.99)
			}
			out.Percent = &v
		}
	case "caching_result":
		out.Stage = "caching"
		if p.Percent != nil {
			v := math.Min(99.99, 50+*p.Percent/2)
			out.Percent = &v
		} else {
			out.Percent = nil
		}
	case "caching_retry":
		out.Stage = "retrying"
		out.Percent = nil
	case "fetching_result":
		out.Stage = "fetching"
		out.Percent = nil
	case "reconciling":
		out.Stage = "fetching"
		out.Percent = nil
	default:
		return nil
	}
	return &out
}

func publicMediaStatus(j Generation) string {
	switch j.DeliveryStatus {
	case "delivered":
		return "completed"
	case "failed", "closed":
		return "failed"
	case "unconfirmed":
		return "unknown"
	}
	switch j.Status {
	case "failed", "expired":
		return "failed"
	case "submit_unknown":
		return "unknown"
	case "reserved", "submitting", "queued":
		return "queued"
	default:
		return "in_progress"
	}
}

func (s *Service) projectMedia(ctx context.Context, owner, key string, items []Generation) error {
	ids := make([]string, 0, len(items))
	for i := range items {
		j := &items[i]
		if j.Type != "image" && j.Type != "video" {
			continue
		}
		j.Status = publicMediaStatus(*j)
		j.Progress = publicMediaProgress(j.Progress, j.Status, j.UpdatedAt)
		if j.Status == "failed" {
			code, msg := "GENERATION_FAILED", "生成任务失败"
			if j.ResultState == "expired" {
				code, msg = "RESULT_EXPIRED", "结果已过期"
			}
			j.Error = &TaskError{Code: code, Message: msg}
		}
		if j.Status == "completed" && j.DownloadAvailable {
			ids = append(ids, j.ID)
		}
	}
	if len(ids) == 0 || s.mediaResults == nil {
		return nil
	}
	results, err := s.mediaResults.ResolveMediaResults(ctx, owner, key, ids)
	if err != nil {
		return err
	}
	for i := range items {
		if result := results[items[i].ID]; result != nil {
			items[i].Result = result
		}
	}
	return nil
}

func (s *Service) mediaDetail(ctx context.Context, owner, key string, j Generation, err error) (Generation, error) {
	j, err = publicDetail(j, err)
	if err != nil {
		return j, err
	}
	items := []Generation{j}
	if err = s.projectMedia(ctx, owner, key, items); err != nil {
		return Generation{}, err
	}
	return items[0], nil
}

// MarshalJSON keeps nullable media fields explicit while leaving text responses unchanged.
func (j Generation) MarshalJSON() ([]byte, error) {
	type plain Generation
	if j.Type != "image" && j.Type != "video" {
		return json.Marshal(plain(j))
	}
	return json.Marshal(struct {
		plain
		Progress *GenerationProgress `json:"progress"`
		Result   *TaskMediaResult    `json:"result"`
		Error    *TaskError          `json:"error"`
	}{plain: plain(j), Progress: j.Progress, Result: j.Result, Error: j.Error})
}
