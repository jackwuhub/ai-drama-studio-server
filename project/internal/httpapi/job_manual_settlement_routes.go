package httpapi

import (
	"context"
	"errors"
	"net/http"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

type manualSettlementFunc func(context.Context, auth.Principal, string, string, string, string, string) (generation.Phase, error)

func registerManualGenerationSettlement(admin *gin.RouterGroup, settle manualSettlementFunc) {
	admin.POST("/generations/:id/manual-settlement", func(c *gin.Context) {
		p, ok := principal(c)
		if !ok || p.Domain != auth.Operator {
			routeError(c, auth.ErrUnauthorized)
			return
		}
		var req struct {
			RequestID string `json:"request_id"`
			Consume   string `json:"consume_usd"`
			Refund    string `json:"refund_usd"`
			Reason    string `json:"reason"`
		}
		if !body(c, &req) {
			return
		}
		status, err := settle(c.Request.Context(), p, c.Param("id"), req.RequestID, req.Consume, req.Refund, req.Reason)
		switch {
		case err == nil:
			c.JSON(http.StatusOK, gin.H{"status": status})
		case errors.Is(err, auth.ErrUnauthorized):
			routeError(c, err)
		case errors.Is(err, generation.ErrStoreInput):
			routeError(c, auth.ErrInvalidInput)
		case errors.Is(err, pgx.ErrNoRows), errors.Is(err, jobs.ErrNotFound):
			jobError(c, jobs.ErrNotFound)
		case errors.Is(err, generation.ErrEvidence), errors.Is(err, generation.ErrTransition), errors.Is(err, generation.ErrStoreConflict):
			authError(c, http.StatusConflict, "MANUAL_SETTLEMENT_CONFLICT", "任务状态已变化、已扣费，或上游金额与已保存的生成证据不符")
		default:
			jobError(c, err)
		}
	})
}
