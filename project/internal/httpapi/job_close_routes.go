package httpapi

import (
	"context"
	"errors"
	"net/http"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
)

type jobCloseFunc func(context.Context, auth.Principal, string, string) (jobs.CloseResult, error)

func registerJobCloseRoute(admin *gin.RouterGroup, closeJob jobCloseFunc) {
	admin.POST("/generations/:id/close", func(c *gin.Context) {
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
		result, err := closeJob(c.Request.Context(), p, c.Param("id"), req.Reason)
		switch {
		case errors.Is(err, jobs.ErrNotClosable):
			authError(c, http.StatusConflict, "GENERATION_NOT_CLOSABLE", "任务状态已变化，或存在预占、账务、上游任务或结果，不能直接结束")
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
