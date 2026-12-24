package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/gin-gonic/gin"
)

const (
	xiaoxiaoCostPages    = 5
	xiaoxiaoCostPageSize = 100
	xiaoxiaoCostTimeout  = 8 * time.Second
	// Only expose consumption-log quota, never a refund or signed aggregate.
	xiaoxiaoConsumeLogType = 2
)

type xiaoxiaoCostEvidence struct {
	Status   string `json:"status"`
	Reason   string `json:"reason,omitempty"`
	Source   string `json:"source,omitempty"`
	QuotaRaw string `json:"quota_raw,omitempty"`
}

// registerXiaoxiaoCostRoute requires the operator-authenticated admin group.
// It does not run in detail/list requests, workers, or settlements.
func registerXiaoxiaoCostRoute(admin *gin.RouterGroup, jobsService *jobs.Service, panel *xiaoxiao.PanelClient) {
	if !jobsService.Available() {
		return
	}
	admin.GET("/generations/:id/xiaoxiao-cost", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if OperatorID(c) == "" {
			authError(c, http.StatusUnauthorized, "UNAUTHORIZED", "需要运营登录会话")
			return
		}
		id := c.Param("id")
		if !requiredID(c, id) {
			return
		}
		if c.Request.URL.RawQuery != "" || c.Request.ContentLength != 0 {
			jobError(c, jobs.ErrInvalid)
			return
		}
		target, err := jobsService.XiaoxiaoCostTarget(c.Request.Context(), id)
		if err != nil {
			jobError(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), xiaoxiaoCostTimeout)
		defer cancel()
		c.JSON(http.StatusOK, lookupXiaoxiaoCost(ctx, panel, target))
	})
}

func unknownXiaoxiaoCost(reason string) xiaoxiaoCostEvidence {
	return xiaoxiaoCostEvidence{Status: "unknown", Reason: reason}
}

func lookupXiaoxiaoCost(ctx context.Context, panel *xiaoxiao.PanelClient, target jobs.XiaoxiaoCostTarget) xiaoxiaoCostEvidence {
	switch {
	case !target.Xiaoxiao:
		return unknownXiaoxiaoCost("not_xiaoxiao")
	case target.Conflict:
		return unknownXiaoxiaoCost("conflict")
	case target.TaskID == "" && (target.RequestID == "" || target.ModelID == ""):
		return unknownXiaoxiaoCost("missing_identity")
	case panel == nil:
		return unknownXiaoxiaoCost("panel_unconfigured")
	}
	if target.TaskID != "" {
		// The task is the more direct evidence for this dispatch. Never mask
		// task conflicts or missing evidence by falling back to a log.
		return scanXiaoxiaoCost(ctx, "task", panel.Tasks, func(row xiaoxiao.PanelTask) (match, conflict bool, quota *int64) {
			return row.TaskID == target.TaskID, false, row.Quota
		})
	}
	return scanXiaoxiaoCost(ctx, "log", panel.Logs, func(row xiaoxiao.PanelLog) (match, conflict bool, quota *int64) {
		if row.RequestID != target.RequestID {
			return false, false, nil
		}
		return true, row.ModelName != target.ModelID || row.Type != xiaoxiaoConsumeLogType, row.Quota
	})
}

// Scan the bounded window to completion before returning an observation, so
// conflicting rows on later pages cannot be hidden by an early positive match.
// Pagination is not a provider snapshot or proof of absence; changing totals,
// short pages and over-budget histories fail closed.
func scanXiaoxiaoCost[T any](ctx context.Context, source string,
	read func(context.Context, int, int) (xiaoxiao.PanelPage[T], error), match func(T) (bool, bool, *int64),
) xiaoxiaoCostEvidence {
	var total, consumed int64
	var pageSize int
	var matched bool
	var quota *int64
	for page := 1; page <= xiaoxiaoCostPages; page++ {
		result, err := read(ctx, page, xiaoxiaoCostPageSize)
		if err != nil {
			return unknownXiaoxiaoCost("panel_unavailable")
		}
		if page == 1 {
			total, pageSize = result.Total, result.PageSize
		}
		if result.Total != total || result.PageSize != pageSize || pageSize <= 0 ||
			int64(len(result.Items)) != min(int64(pageSize), total-consumed) {
			return unknownXiaoxiaoCost("incomplete_scan")
		}
		for _, row := range result.Items {
			ok, conflict, raw := match(row)
			if !ok {
				continue
			}
			if conflict || matched || raw != nil && *raw < 0 {
				return unknownXiaoxiaoCost("conflict")
			}
			matched, quota = true, raw
		}
		consumed += int64(len(result.Items))
		if consumed == total {
			if !matched {
				return unknownXiaoxiaoCost("not_found")
			}
			if quota == nil {
				return unknownXiaoxiaoCost("quota_unavailable")
			}
			return xiaoxiaoCostEvidence{Status: "observed", Source: source, QuotaRaw: strconv.FormatInt(*quota, 10)}
		}
	}
	return unknownXiaoxiaoCost("incomplete_scan")
}
