package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"ai-drama-studio-server/internal/modeltemplate"
	"github.com/gin-gonic/gin"
)

type capabilityTemplateStore interface {
	Read(context.Context, string) (modeltemplate.Draft, error)
	Save(context.Context, string, int64, modeltemplate.Template) (modeltemplate.Draft, error)
}

func registerModelTemplateRoutes(admin *gin.RouterGroup, store capabilityTemplateStore) {
	if store == nil {
		return
	}
	group := admin.Group("/model-capability-templates")
	group.GET("/presets", func(c *gin.Context) {
		c.JSON(200, gin.H{"schema_version": modeltemplate.SchemaVersion, "items": modeltemplate.Presets()})
	})
	group.GET("/:model_id", func(c *gin.Context) {
		result, err := store.Read(c.Request.Context(), c.Param("model_id"))
		if err != nil {
			templateError(c, err)
			return
		}
		c.JSON(200, result)
	})
	group.PUT("/:model_id", func(c *gin.Context) {
		var input struct {
			Expected int64                  `json:"expected_version"`
			Template modeltemplate.Template `json:"template"`
		}
		if !decodeTemplate(c, &input) {
			return
		}
		if input.Template.ModelID != c.Param("model_id") {
			templateError(c, modeltemplate.ErrInvalid)
			return
		}
		d, err := store.Save(c.Request.Context(), OperatorID(c), input.Expected, input.Template)
		if err != nil {
			templateError(c, err)
			return
		}
		c.JSON(200, d)
	})
	// Validation only. This endpoint never creates an upstream paid request.
	group.POST("/:model_id/validate", func(c *gin.Context) {
		var input struct {
			Template modeltemplate.Template `json:"template"`
			Values   modeltemplate.Values   `json:"values"`
		}
		if !decodeTemplate(c, &input) {
			return
		}
		if input.Template.ModelID != c.Param("model_id") {
			templateError(c, modeltemplate.ErrInvalid)
			return
		}
		v, err := modeltemplate.Check(input.Template, input.Values)
		if err != nil {
			templateError(c, err)
			return
		}
		c.JSON(200, gin.H{"valid": true, "parameters": v.Parameters, "route": v.Route, "capabilities": input.Template.Public(), "paid_request_sent": false})
	})
}
func decodeTemplate(c *gin.Context, target any) bool {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		templateError(c, modeltemplate.ErrInvalid)
		return false
	}
	return true
}
func templateError(c *gin.Context, err error) {
	var p *modeltemplate.Problem
	switch {
	case errors.As(err, &p):
		c.JSON(422, gin.H{"error": gin.H{"code": "INVALID_CAPABILITY_TEMPLATE", "message": p.Message, "field": p.Field}})
	case errors.Is(err, modeltemplate.ErrInvalid):
		authError(c, 422, "INVALID_CAPABILITY_TEMPLATE", "模型能力模板无效")
	case errors.Is(err, modeltemplate.ErrConflict):
		authError(c, 409, "TEMPLATE_VERSION_CONFLICT", "模板已被修改，请重新加载后保存")
	case errors.Is(err, modeltemplate.ErrNotFound):
		authError(c, 404, "MODEL_NOT_FOUND", "模型尚未同步或不存在")
	default:
		authError(c, 503, "TEMPLATE_STORAGE_UNAVAILABLE", "能力模板存储不可用，请检查迁移33及数据库连接")
	}
}
