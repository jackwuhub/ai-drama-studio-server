package httpapi

import (
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
)

func RegisterBusinessRoutes(router *gin.Engine, authentication *auth.Service, jobService *jobs.Service, catalogs ...userModelNameCatalog) {
	if authentication == nil {
		return
	}
	user := router.Group("/api/v1")
	user.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireUser(authentication))
	admin := router.Group("/api/v1/admin")
	admin.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	RegisterJobRoutes(user, admin, jobService, catalogs...)
	if jobService.Available() {
		registerJobRefundRoute(admin, jobService.Refund)
		registerJobCloseRoute(admin, jobService.Close)
	}
}
