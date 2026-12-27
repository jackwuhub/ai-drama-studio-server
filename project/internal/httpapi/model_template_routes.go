package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"github.com/gin-gonic/gin"
)

type capabilityTemplateStore interface {
	Read(context.Context, string) (modeltemplate.Draft, error)
	Save(context.Context, string, int64, modeltemplate.Template) (modeltemplate.Draft, error)
}

type capabilityCatalogReader interface {
	OperatorPayload(context.Context, string, string) (json.RawMessage, error)
}

func registerModelTemplateRoutes(admin *gin.RouterGroup, store capabilityTemplateStore, catalog capabilityCatalogReader) {
	if store == nil {
		return
	}
	if configurations, ok := store.(*modeltemplate.Service); ok {
		current := admin.Group("/model-configurations")
		current.GET("/:model_id", func(c *gin.Context) {
			scope, ok := queryOperatorConfigurationScope(c)
			if !ok {
				return
			}
			result, err := configurations.ReadOperatorModelForScope(c.Request.Context(), c.Param("model_id"), scope)
			if err != nil {
				operatorConfigurationError(c, err)
				return
			}
			c.JSON(http.StatusOK, result)
		})
		current.PUT("/:model_id", func(c *gin.Context) {
			scope, ok := queryOperatorConfigurationScope(c)
			if !ok {
				return
			}
			var input modeltemplate.UpdateOperatorModelInput
			if !decodeTemplate(c, &input) {
				return
			}
			result, err := configurations.UpdateOperatorModelForScope(c.Request.Context(), OperatorID(c), c.Param("model_id"), scope, input)
			if err != nil {
				operatorConfigurationError(c, err)
				return
			}
			c.JSON(http.StatusOK, result)
		})
	}
	group := admin.Group("/model-capability-templates")
	group.Use(func(c *gin.Context) {
		if !requireLegacyXiaoxiaoScope(c) {
			c.Abort()
		}
	})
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
	group.GET("/:model_id/suggestion", func(c *gin.Context) {
		ids := c.QueryArray("snapshot_id")
		if len(ids) != 1 || ids[0] == "" {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		if catalog == nil {
			authError(c, http.StatusServiceUnavailable, "MODEL_IMPORT_DISABLED", "目录默认配置建议不可用，可继续手工编辑。")
			return
		}
		payload, err := catalog.OperatorPayload(c.Request.Context(), OperatorID(c), ids[0])
		if errors.Is(err, models.ErrCatalogStorage) {
			authError(c, 503, "CATALOG_STORAGE_UNAVAILABLE", "模型目录暂不可用")
			return
		}
		if err != nil {
			catalogError(c, err)
			return
		}
		suggestion, err := modeltemplate.SuggestFromCatalog(ids[0], c.Param("model_id"), payload)
		if err != nil {
			templateError(c, err)
			return
		}
		c.JSON(http.StatusOK, suggestion)
	})
	group.PUT("/:model_id", func(c *gin.Context) {
		var input struct {
			Expected          int64                  `json:"expected_version"`
			ExpectedStatus    string                 `json:"expected_status"`
			Template          modeltemplate.Template `json:"template"`
			PublicDescription *string                `json:"public_description"`
		}
		if !decodeTemplate(c, &input) {
			return
		}
		if input.Template.ModelID != c.Param("model_id") {
			templateError(c, modeltemplate.ErrInvalid)
			return
		}
		var d modeltemplate.Draft
		var err error
		if input.PublicDescription != nil {
			if editor, ok := store.(interface {
				SaveWithDescription(context.Context, string, int64, string, modeltemplate.Template, *string) (modeltemplate.Draft, error)
			}); ok {
				d, err = editor.SaveWithDescription(c.Request.Context(), OperatorID(c), input.Expected, input.ExpectedStatus, input.Template, input.PublicDescription)
			} else {
				err = modeltemplate.ErrInvalid
			}
		} else if publisher, ok := store.(interface {
			SaveWithStatus(context.Context, string, int64, string, modeltemplate.Template) (modeltemplate.Draft, error)
		}); ok {
			d, err = publisher.SaveWithStatus(c.Request.Context(), OperatorID(c), input.Expected, input.ExpectedStatus, input.Template)
		} else if input.ExpectedStatus != "" {
			err = modeltemplate.ErrInvalid
		} else {
			d, err = store.Save(c.Request.Context(), OperatorID(c), input.Expected, input.Template)
		}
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
		draft, err := store.Read(c.Request.Context(), c.Param("model_id"))
		if err != nil {
			templateError(c, err)
			return
		}
		if err := modeltemplate.ValidateModelType(input.Template, draft.ModelType); err != nil {
			templateError(c, err)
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
	var blocker *models.ActivationBlocker
	switch {
	case errors.As(err, &p):
		c.JSON(422, gin.H{"error": gin.H{"code": "INVALID_CAPABILITY_TEMPLATE", "message": p.Message, "field": p.Field}})
	case errors.Is(err, modeltemplate.ErrInvalid):
		authError(c, 422, "INVALID_CAPABILITY_TEMPLATE", "模型能力模板无效")
	case errors.Is(err, modeltemplate.ErrConflict):
		authError(c, 409, "TEMPLATE_VERSION_CONFLICT", "模板版本或上架状态已变化，请重新加载后保存")
	case errors.As(err, &blocker):
		authError(c, 422, "INVALID_CAPABILITY_TEMPLATE", blocker.Reason)
	case errors.Is(err, models.ErrActivationConfiguration):
		authError(c, 422, "INVALID_CAPABILITY_TEMPLATE", "此配置无法转换成平台调用合同，原上架版本未改变")
	case errors.Is(err, modeltemplate.ErrNotFound):
		authError(c, 404, "MODEL_NOT_FOUND", "模型尚未同步或不存在")
	default:
		authError(c, 503, "TEMPLATE_STORAGE_UNAVAILABLE", "能力模板存储不可用，请检查迁移33及数据库连接")
	}
}
