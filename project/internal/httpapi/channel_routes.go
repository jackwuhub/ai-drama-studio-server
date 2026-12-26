package httpapi

import (
	"net/http"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

// Only operator-facing presentation fields are returned. Connection also
// contains a credential reference, so it must not be serialized directly.
func registerChannelRoutes(router *gin.Engine, authentication *auth.Service, configured bool) {
	if authentication == nil {
		return
	}
	type summary struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Adapter    string `json:"adapter"`
		Scope      string `json:"credential_scope"`
		Configured bool   `json:"configured"`
	}
	items := []summary{{"xiaoxiao", "笑笑", "xiaoxiao", models.XiaoxiaoCatalogScope, configured}}
	group := router.Group("/api/v1/admin/upstream/channels")
	group.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	group.GET("", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"items": items}) })
}
