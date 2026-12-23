package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/hostmetrics"
	"ai-drama-studio-server/internal/opsruntime"
	"ai-drama-studio-server/internal/opsstats"
	"ai-drama-studio-server/internal/workermetrics"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
)

type overviewReader interface {
	Read(context.Context, int) (opsstats.Report, error)
	ReadHistory(context.Context, int) (opsstats.Report, error)
	ReadQueue(context.Context) (opsstats.Queue, error)
}

type opsRuntimeReader interface {
	Timing(context.Context) (opsruntime.QueueTiming, error)
	Stability(context.Context, time.Time) (opsruntime.ModelStability, error)
	Recent(context.Context, string) ([]opsruntime.RecentTask, error)
}

type reconciliationController interface {
	TriggerReconciliation(string) bool
	RestartReconciliation(string) bool
}

type realtimeTextDispatchReader interface {
	RealtimeTextDispatch(time.Time) generation.RealtimeTextDispatchSnapshot
}

func overviewDays(c *gin.Context) (int, bool) {
	days := 7
	if raw, ok := c.GetQueryArray("days"); ok {
		var err error
		if len(raw) == 1 {
			days, err = strconv.Atoi(raw[0])
		}
		if len(raw) != 1 || err != nil || days < 1 || days > 90 {
			authError(c, http.StatusBadRequest, "INVALID_INPUT", "统计范围必须是 1 至 90 天")
			return 0, false
		}
	}
	return days, true
}

func registerOverviewRoutes(admin *gin.RouterGroup, stats overviewReader, host *hostmetrics.Sampler, live opsRuntimeReader, worker *workermetrics.Reconciliation, controller reconciliationController, dispatch realtimeTextDispatchReader) {
	readRuntime := func() gin.H {
		now := time.Now()
		runtime := gin.H{"worker": worker.Read(now)}
		if dispatch != nil {
			runtime["realtime_text_dispatch"] = dispatch.RealtimeTextDispatch(now)
		}
		return runtime
	}
	readHost := func() hostmetrics.Snapshot {
		local := hostmetrics.Snapshot{Scope: "local_host"}
		if host != nil {
			local = host.Read(time.Now().UTC())
		}
		return local
	}
	admin.GET("/overview/live", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		out := gin.H{"queue": nil, "host": readHost(), "runtime": readRuntime()}
		if stats != nil {
			ctx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
			defer cancel()
			if queue, err := stats.ReadQueue(ctx); err == nil {
				out["queue"] = queue
			} else if c.Request.Context().Err() == nil {
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) {
					slog.Warn("live task queue unavailable", "sqlstate", pgErr.Code)
				} else {
					slog.Warn("live task queue unavailable", "timeout", errors.Is(ctx.Err(), context.DeadlineExceeded))
				}
			}
		}
		c.JSON(http.StatusOK, out)
	})
	admin.GET("/overview/history", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		days, ok := overviewDays(c)
		if !ok {
			return
		}
		out := gin.H{"stats": nil, "stats_unavailable": true}
		if stats != nil {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
			defer cancel()
			if report, err := stats.ReadHistory(ctx, days); err == nil {
				out = gin.H{"stats": report}
			}
		}
		c.JSON(http.StatusOK, out)
	})
	admin.GET("/overview", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		days, ok := overviewDays(c)
		if !ok {
			return
		}
		out := gin.H{"stats": nil, "queue": nil, "host": readHost()}
		runtime := readRuntime()
		if live != nil {
			ctx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
			if timing, err := live.Timing(ctx); err == nil {
				runtime["queue_timing"] = timing
			}
			cancel()
			ctx, cancel = context.WithTimeout(c.Request.Context(), time.Second)
			if stability, err := live.Stability(ctx, time.Now()); err == nil {
				runtime["model_stability"] = stability
			}
			cancel()
		}
		out["runtime"] = runtime
		if stats != nil {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
			var haveQueue bool
			if report, err := stats.Read(ctx, days); err == nil {
				out["stats"] = report
				if report.Queue != nil {
					out["queue"], haveQueue = report.Queue, true
				}
			}
			cancel()
			if !haveQueue {
				ctx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
				if queue, err := stats.ReadQueue(ctx); err == nil {
					out["queue"] = queue
				}
				cancel()
			}
		}
		if out["stats"] == nil {
			out["stats_unavailable"] = true
		}
		c.JSON(http.StatusOK, out)
	})
	admin.GET("/overview/recent-tasks", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		status := "all"
		if raw, present := c.GetQueryArray("status"); present {
			if len(raw) != 1 || raw[0] != "all" && raw[0] != "failed" && raw[0] != "settlement_pending" && raw[0] != "submit_unknown" {
				authError(c, http.StatusBadRequest, "INVALID_INPUT", "无效的任务状态筛选")
				return
			}
			status = raw[0]
		}
		if live != nil {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
			defer cancel()
			if items, err := live.Recent(ctx, status); err == nil {
				c.JSON(http.StatusOK, gin.H{"items": items})
				return
			}
		}
		authError(c, http.StatusServiceUnavailable, "RECENT_TASKS_UNAVAILABLE", "最近任务暂不可用")
	})
	admin.POST("/overview/worker/run", func(c *gin.Context) {
		workerControlResponse(c, worker, controller, "run")
	})
	admin.POST("/overview/worker/restart", func(c *gin.Context) {
		workerControlResponse(c, worker, controller, "restart")
	})
}

func workerControlResponse(c *gin.Context, worker *workermetrics.Reconciliation, controller reconciliationController, action string) {
	if controller == nil || worker == nil || !worker.Read(time.Now()).ControlAvailable {
		authError(c, http.StatusServiceUnavailable, "WORKER_CONTROL_UNAVAILABLE", "本 API 节点 Worker 控制当前不可用")
		return
	}
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if len(key) < 16 || len(key) > 128 {
		authError(c, http.StatusBadRequest, "INVALID_INPUT", "缺少有效的操作幂等键")
		return
	}
	key = string(c.Request.Method) + ":" + key + ":" + OperatorID(c)
	accepted := false
	if action == "run" {
		accepted = controller.TriggerReconciliation(key)
	} else {
		accepted = controller.RestartReconciliation(key)
	}
	if !accepted {
		authError(c, http.StatusConflict, "WORKER_CONTROL_BUSY", "Worker 正忙或操作过于频繁，请稍后重试")
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted", "action": action, "worker": worker.Read(time.Now())})
}
