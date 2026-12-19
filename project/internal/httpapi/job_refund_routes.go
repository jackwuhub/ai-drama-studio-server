package httpapi

import (
	"context"
	"errors"
	"net/http"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
)

type jobRefundFunc func(context.Context, auth.Principal, string, string) (jobs.RefundResult, error)

func registerJobRefundRoute(admin *gin.RouterGroup, refund jobRefundFunc) {
	admin.POST("/generations/:id/refund", func(c *gin.Context) {
		p, ok := principal(c)
		if !ok || p.Domain != auth.Operator {
			routeError(c, auth.ErrUnauthorized)
			return
		}
		var req struct {
			Reason string `json:"reason"`
		}
		if !body(c, &req) {
			return
		}
		result, err := refund(c.Request.Context(), p, c.Param("id"), req.Reason)
		switch {
		case errors.Is(err, jobs.ErrNotRefundable):
			authError(c, http.StatusConflict, "GENERATION_NOT_REFUNDABLE", "该任务没有可退还的已结算积分")
		case errors.Is(err, jobs.ErrInvalid):
			routeError(c, auth.ErrInvalidInput)
		case errors.Is(err, auth.ErrUnauthorized):
			routeError(c, err)
		case err != nil:
			jobError(c, err)
		default:
			c.JSON(http.StatusOK, result)
		}
	})
}
