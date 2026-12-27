package httpapi

import (
	"context"
	"net/http"
	"time"

	"ai-drama-studio-server/internal/aicostcatalog"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

const aicostScope = models.AICostCatalogScope

type aicostSnapshotReader interface {
	Latest(context.Context) (aicostcatalog.Snapshot, error)
}

func registerChannelRoutes(router *gin.Engine, authentication *auth.Service, xiaoxiaoConfigured bool, aicost aicostSnapshotReader) {
	if authentication == nil {
		return
	}
	group := router.Group("/api/v1/admin/upstream/channels")
	group.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	registerChannelEndpoints(group, xiaoxiaoConfigured, aicost)
}

// Only operator-facing presentation fields are returned. Connection also
// contains a credential reference, so it must not be serialized directly.
func registerChannelEndpoints(group *gin.RouterGroup, xiaoxiaoConfigured bool, aicost aicostSnapshotReader) {
	type summary struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Adapter    string `json:"adapter"`
		Scope      string `json:"credential_scope"`
		Configured bool   `json:"configured"`
	}
	items := []summary{{"xiaoxiao", "笑笑", "xiaoxiao", models.XiaoxiaoCatalogScope, xiaoxiaoConfigured}}
	if aicost != nil {
		items = append(items, summary{"aicost", "AICost", "aicost", aicostScope, true})
	}
	group.GET("", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"items": items}) })
	group.GET("/aicost/candidates", aicostCandidates(aicost))
}

func aicostCandidates(source aicostSnapshotReader) gin.HandlerFunc {
	return func(c *gin.Context) {
		if source == nil {
			authError(c, http.StatusServiceUnavailable, "AICOST_NOT_CONFIGURED", "尚未配置 AICost 目录凭据。")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		snapshot, err := source.Latest(ctx)
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "AICOST_CATALOG_UNAVAILABLE", "暂时无法读取 AICost 候选，请稍后重试。")
			return
		}
		out := gin.H{"source_scope": aicostScope, "publishable": false,
			"candidates": []aicostcatalog.Candidate{}, "snapshot_status": "pending"}
		if !snapshot.ObservedAt.IsZero() {
			out["snapshot_status"] = "ready"
			out["observed_at"] = snapshot.ObservedAt.UTC()
			if snapshot.Candidates != nil {
				out["candidates"] = snapshot.Candidates
			}
		}
		c.JSON(http.StatusOK, out)
	}
}
