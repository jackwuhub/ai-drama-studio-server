package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"time"

	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

// NewRouter configures only the public liveness endpoint. Business routes
// are added after their authentication and authorization contracts are ready.
func NewRouter(logger *slog.Logger, databasePing func(context.Context) error, authentication ...*auth.Service) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	_ = router.SetTrustedProxies(nil)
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
	router.GET("/readyz", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := databasePing(ctx); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "dependency": "database"})
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	if len(authentication) > 0 && authentication[0] != nil {
		router.Use(operationAudit(authentication[0], logger))
		RegisterAuthRoutes(router, authentication[0])
	}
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
