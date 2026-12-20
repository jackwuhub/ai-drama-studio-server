package httpapi

import (
	"net/http"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/upstream"
	"github.com/gin-gonic/gin"
)

// Only operator-facing presentation fields are returned. Connection also
// contains a credential reference, so it must not be serialized directly.
func registerChannelRoutes(router *gin.Engine, authentication *auth.Service, hasPrimary bool, connections []upstream.Connection, exits map[string]CatalogExit) {
	if authentication == nil {
		return
	}
	type summary struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Adapter string `json:"adapter"`
		Scope   string `json:"credential_scope"`
	}
	items := make([]summary, 0, 1+len(connections)+len(exits))
	if hasPrimary {
		items = append(items, summary{"aicost", "AICost", "aicost", models.AICostPrimaryScope})
	}
	for _, name := range []string{"text", "image", "video"} {
		if exit := exits[name]; exit.Client != nil && exit.Scope != "" {
			items = append(items, summary{"aicost-" + name, "AICost / " + name, "aicost", exit.Scope})
		}
	}
	for _, connection := range connections {
		items = append(items, summary{connection.ID, connection.Name, connection.Adapter, connection.Scope()})
	}
	group := router.Group("/api/v1/admin/upstream/channels")
	group.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	group.GET("", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"items": items}) })
}
