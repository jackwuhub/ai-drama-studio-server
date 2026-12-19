package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"ai-drama-studio-server/internal/servererrorlog"
	"github.com/gin-gonic/gin"
)

func registerServerErrorLogRoutes(admin *gin.RouterGroup, logs *servererrorlog.Store) {
	if logs == nil {
		return
	}
	admin.GET("/server-error-logs", func(c *gin.Context) {
		limit, ok := serverErrorLogLimit(c)
		if !ok {
			return
		}
		cursor, ok := serverErrorLogSingleQuery(c, "cursor")
		if !ok {
			return
		}
		level, ok := serverErrorLogSingleQuery(c, "level")
		if !ok {
			return
		}
		page, err := logs.List(c.Request.Context(), cursor, level, limit)
		if errors.Is(err, servererrorlog.ErrInvalid) {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "查询条件无效")
			return
		}
		if err != nil {
			authError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用")
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, page)
	})
}

func serverErrorLogLimit(c *gin.Context) (int, bool) {
	raw, ok := serverErrorLogSingleQuery(c, "limit")
	if !ok {
		return 0, false
	}
	if raw == "" {
		return 20, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > 100 {
		authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "查询条件无效")
		return 0, false
	}
	return limit, true
}

func serverErrorLogSingleQuery(c *gin.Context, name string) (string, bool) {
	values, present := c.GetQueryArray(name)
	if !present {
		return "", true
	}
	if len(values) != 1 {
		authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "查询条件无效")
		return "", false
	}
	return values[0], true
}
