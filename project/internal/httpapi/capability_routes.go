package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// This is a static description of supported API capability kinds, NOT an
// assertion that any specific model has been reviewed or is available. The
// reviewed model catalog remains the sole source of callable offerings.
var publicCapabilities = []gin.H{
	{"id": "text", "input_type": "text", "description": "文字生成；具体模型以平台上架目录为准"},
	{"id": "image_generation", "input_type": "text", "description": "文生图；具体模型以平台上架目录为准"},
	{"id": "image_edit", "input_type": "image", "description": "参考图编辑；具体模型以平台上架目录为准"},
	{"id": "video_generation", "input_type": "text_or_image", "description": "视频生成；具体模型以平台上架目录为准"},
}

func RegisterCapabilityRoutes(router *gin.Engine) {
	router.GET("/api/v1/capabilities", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"items": publicCapabilities})
	})
}
