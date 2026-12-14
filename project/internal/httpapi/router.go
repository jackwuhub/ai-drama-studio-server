package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// NewRouter configures only the public liveness endpoint. Business routes
// are added after their authentication and authorization contracts are ready.
func NewRouter(logger *slog.Logger) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ any) {
		logger.Error("request panic recovered", "route", safeRoute(c))
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR", "message": "服务暂时不可用"}})
	}), accessLog(logger))
	router.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "NOT_FOUND", "message": "资源不存在"}})
	})
	router.GET("/healthz", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	return router
}

// accessLog never records the URL, query string, headers or request body.
// Route templates are allowed, but unknown paths are represented as a constant.
func accessLog(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()
		logger.Info("http request", "method", c.Request.Method, "route", safeRoute(c),
			"status", c.Writer.Status(), "duration_ms", time.Since(started).Milliseconds())
	}
}

func safeRoute(c *gin.Context) string {
	if c.FullPath() == "" {
		return "<unmatched>"
	}
	return c.FullPath()
}
