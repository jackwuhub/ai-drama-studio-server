package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/gin-gonic/gin"
)

func registerCatalogRoutes(router *gin.Engine, authentication *auth.Service, store models.CatalogStore, client upstream.Catalog, importsDisabled bool, templates *modeltemplate.Service) {
	if authentication == nil || !store.Available() {
		return
	}
	configuredExits := []string{}
	if client != nil {
		configuredExits = []string{"xiaoxiao"}
	}
	group := router.Group("/api/v1/admin/upstream/models")
	group.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	group.GET("/model-ids", func(c *gin.Context) {
		if !requireLegacyXiaoxiaoScope(c) {
			return
		}
		ids, err := store.ReadXiaoxiaoModelIDs(c.Request.Context())
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, ids)
	})
	imports := group.Group("")
	imports.Use(func(c *gin.Context) {
		if !requireLegacyXiaoxiaoScope(c) {
			c.Abort()
		}
	})
	if importsDisabled {
		imports.Use(rejectModelImport)
	}
	if templates != nil {
		group.POST("/configurations", func(c *gin.Context) {
			var input struct {
				ModelID                 string                 `json:"model_id"`
				ChannelScope            json.RawMessage        `json:"channel_scope,omitempty"`
				RequestProtocol         string                 `json:"request_protocol"`
				SnapshotID              string                 `json:"snapshot_id,omitempty"`
				MarkupPercent           *string                `json:"markup_percent,omitempty"`
				PriceMode               string                 `json:"price_mode,omitempty"`
				PricingRule             *pricing.Rule          `json:"pricing_rule,omitempty"`
				ExpectedRevision        *int64                 `json:"expected_revision,omitempty"`
				ExpectedToken           string                 `json:"expected_config_token,omitempty"`
				ExpectedCatalogSequence int64                  `json:"expected_catalog_sequence,omitempty"`
				RemovedProtocols        []string               `json:"removed_request_protocols,omitempty"`
				Template                modeltemplate.Template `json:"template"`
				PublicDescription       *string                `json:"public_description,omitempty"`
			}
			if !decodeTemplate(c, &input) {
				return
			}
			scope, ok := bodyOperatorConfigurationScope(c, input.ChannelScope)
			if !ok {
				return
			}
			if importsDisabled && !input.Template.PlatformOwned {
				rejectModelImport(c)
				return
			}
			if models.OperatorRequestCapability(input.RequestProtocol) == "" {
				authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "请选择有效的请求接口。")
				return
			}
			created, err := templates.CreateOperatorModel(c.Request.Context(), store, OperatorID(c), scope, modeltemplate.CreateOperatorModelInput{
				ModelID: input.ModelID, RequestProtocol: input.RequestProtocol, SnapshotID: input.SnapshotID, MarkupPercent: input.MarkupPercent,
				PriceMode: input.PriceMode, PricingRule: input.PricingRule,
				ExpectedRevision: input.ExpectedRevision, ExpectedToken: input.ExpectedToken,
				ExpectedCatalogSequence: input.ExpectedCatalogSequence,
				RemovedProtocols:        input.RemovedProtocols, Template: input.Template, PublicDescription: input.PublicDescription,
			})
			if err != nil {
				operatorConfigurationError(c, err)
				return
			}
			c.JSON(http.StatusCreated, created.View)
		})
	}
	group.GET("", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"items": []models.CatalogSummary{}, "configured_exits": configuredExits, "has_primary": false, "published_automatically": false, "imports_disabled": importsDisabled})
	})
	imports.GET("/changes", func(c *gin.Context) {
		changes, err := store.OperatorXiaoxiaoCatalogChanges(c.Request.Context(), OperatorID(c))
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, changes)
	})
	imports.POST("/changes/:id/acknowledge", func(c *gin.Context) {
		if err := store.AcknowledgeOperatorXiaoxiaoCatalogNotice(c.Request.Context(), OperatorID(c), c.Param("id")); err != nil {
			catalogError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.GET("/offerings", func(c *gin.Context) {
		scope, ok := queryOperatorConfigurationScope(c)
		if !ok {
			return
		}
		list := store.ListOperatorXiaoxiaoOfferings
		if scope == models.AICostCatalogScope {
			list = store.ListOperatorAICostOfferings
		}
		items, err := list(c.Request.Context(), OperatorID(c), time.Now())
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	group.PUT("/offerings/:id/public-description", func(c *gin.Context) {
		if scope, ok := queryOperatorConfigurationScope(c); !ok || scope != models.XiaoxiaoCatalogScope {
			if ok {
				catalogError(c, models.ErrCurrentConfigurationConflict)
			}
			return
		}
		var input struct {
			Description *string `json:"public_description"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || input.Description == nil || dec.Decode(new(any)) != io.EOF {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		description, err := store.SetOperatorXiaoxiaoOfferingPublicDescription(c.Request.Context(), OperatorID(c), c.Param("id"), *input.Description)
		if errors.Is(err, models.ErrCatalogInput) {
			authError(c, 422, "INVALID_INPUT", "公开说明最多 1000 字，不能包含链接、凭据或内部供应信息。")
			return
		}
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"public_description": description})
	})
	group.PATCH("/offerings/:id", func(c *gin.Context) {
		scope, ok := queryOperatorConfigurationScope(c)
		if !ok {
			return
		}
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || input.Enabled == nil || dec.Decode(new(any)) != io.EOF {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		setEnabled := store.SetOperatorXiaoxiaoOfferingEnabled
		if scope == models.AICostCatalogScope {
			setEnabled = store.SetOperatorAICostOfferingEnabled
		}
		if err := setEnabled(c.Request.Context(), OperatorID(c), c.Param("id"), *input.Enabled); err != nil {
			catalogError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.DELETE("/offerings/:id", func(c *gin.Context) {
		scope, ok := queryOperatorConfigurationScope(c)
		if !ok {
			return
		}
		remove := store.RemoveOperatorXiaoxiaoDraft
		if scope == models.AICostCatalogScope {
			remove = store.RemoveOperatorAICostDraft
		}
		if err := remove(c.Request.Context(), OperatorID(c), c.Param("id")); err != nil {
			catalogError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.GET("/visibility", func(c *gin.Context) {
		if !requireLegacyXiaoxiaoScope(c) || !requireXiaoxiaoCatalogClient(c, client) {
			return
		}
		// Visibility is credential-scoped discovery, not capability or pricing approval.
		ids, err := client.FetchModelIDs(c.Request.Context())
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"model_ids": ids, "source_scope": models.XiaoxiaoCatalogScope, "publishable": false})
	})
	group.POST("/sync", func(c *gin.Context) {
		if !requireLegacyXiaoxiaoScope(c) || !requireXiaoxiaoCatalogClient(c, client) {
			return
		}
		if c.Request.ContentLength > 0 {
			authError(c, 422, "INVALID_INPUT", "同步无需请求体")
			return
		}
		startedAt := time.Now()
		ids, err := client.FetchModelIDs(c.Request.Context())
		if err != nil {
			catalogError(c, err)
			return
		}
		catalog, err := client.FetchCatalog(c.Request.Context())
		if err != nil {
			catalogError(c, err)
			return
		}
		observed, err := store.ObserveXiaoxiaoUpstreamCatalog(c.Request.Context(), ids, catalog, startedAt)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"model_count": len(ids), "added_ids": observed.Added, "removed_ids": observed.Removed, "published_automatically": false})
	})
}

func bodyOperatorConfigurationScope(c *gin.Context, raw json.RawMessage) (string, bool) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || query.Has("channel_scope") {
		return unsupportedOperatorConfigurationScope(c)
	}
	if len(raw) == 0 {
		return models.XiaoxiaoCatalogScope, true
	}
	var scope string
	if json.Unmarshal(raw, &scope) == nil && supportedOperatorConfigurationScope(scope) {
		return scope, true
	}
	return unsupportedOperatorConfigurationScope(c)
}

func queryOperatorConfigurationScope(c *gin.Context) (string, bool) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return unsupportedOperatorConfigurationScope(c)
	}
	values, present := query["channel_scope"]
	if !present {
		return models.XiaoxiaoCatalogScope, true
	}
	if len(values) == 1 && supportedOperatorConfigurationScope(values[0]) {
		return values[0], true
	}
	return unsupportedOperatorConfigurationScope(c)
}

func requireLegacyXiaoxiaoScope(c *gin.Context) bool {
	scope, ok := queryOperatorConfigurationScope(c)
	if !ok {
		return false
	}
	if scope != models.XiaoxiaoCatalogScope {
		_, _ = unsupportedOperatorConfigurationScope(c)
		return false
	}
	return true
}

func supportedOperatorConfigurationScope(scope string) bool {
	return scope == models.XiaoxiaoCatalogScope || scope == models.AICostCatalogScope
}

func unsupportedOperatorConfigurationScope(c *gin.Context) (string, bool) {
	authError(c, http.StatusUnprocessableEntity, "MODEL_CHANNEL_UNSUPPORTED", "所选模型配置渠道无效。")
	return "", false
}

func requireXiaoxiaoCatalogClient(c *gin.Context, client upstream.Catalog) bool {
	if names, supplied := c.GetQueryArray("exit"); supplied && (len(names) != 1 || names[0] != "xiaoxiao") {
		catalogError(c, models.ErrCatalogInput)
		return false
	}
	if client == nil {
		catalogError(c, xiaoxiao.ErrCredential)
		return false
	}
	return true
}

func operatorConfigurationError(c *gin.Context, err error) {
	var problem *modeltemplate.Problem
	var blocker *models.ActivationBlocker
	switch {
	case errors.Is(err, models.ErrCurrentConfigurationConflict), errors.Is(err, modeltemplate.ErrConflict):
		authError(c, http.StatusConflict, "MODEL_CONFIGURATION_CONFLICT", "模型配置或上架状态已变化，请刷新后重试。")
	case errors.As(err, &problem), errors.Is(err, modeltemplate.ErrInvalid), errors.Is(err, modeltemplate.ErrNotFound),
		errors.Is(err, modeltemplate.ErrStorage), errors.As(err, &blocker), errors.Is(err, models.ErrActivationConfiguration):
		templateError(c, err)
	default:
		catalogError(c, err)
	}
}

func rejectModelImport(c *gin.Context) {
	authError(c, http.StatusServiceUnavailable, "MODEL_IMPORT_DISABLED", "渠道目录导入已停用，仍可管理已有模型。")
	c.Abort()
}

func catalogError(c *gin.Context, err error) {
	var blocker *models.ActivationBlocker
	switch {
	case errors.Is(err, models.ErrCatalogForbidden):
		authError(c, 403, "FORBIDDEN", "无权操作模型目录")
	case errors.Is(err, models.ErrCatalogInput):
		authError(c, 422, "INVALID_INPUT", "目录或定价参数无效")
	case errors.Is(err, models.ErrCatalogNotFound):
		authError(c, 404, "NOT_FOUND", "目录快照、型号或定价草稿不存在")
	case errors.Is(err, models.ErrCatalogSnapshotStale):
		authError(c, 409, "CATALOG_SNAPSHOT_STALE", "已有更新的目录，请刷新后查看")
	case errors.Is(err, models.ErrCatalogCoverageUnverified):
		authError(c, 409, "CATALOG_COVERAGE_UNVERIFIED", "上游目录覆盖范围无法确认，已保留上次有效目录。")
	case errors.Is(err, xiaoxiao.ErrCredential):
		authError(c, 503, "UPSTREAM_UNCONFIGURED", "尚未配置所选的上游目录凭据")
	case errors.Is(err, models.ErrOfferingUnavailable):
		authError(c, 409, "OFFERING_UNAVAILABLE", "无法上架：请确认模型未退役且已有生效的平台售价")
	case errors.Is(err, models.ErrActivationMigrationRequired):
		authError(c, 503, "MODEL_ACTIVATION_MIGRATION_REQUIRED", "当前数据库尚未安装直接上架所需的迁移，请联系部署人员")
	case errors.Is(err, models.ErrCurrentConfigurationConflict):
		authError(c, http.StatusConflict, "MODEL_CONFIGURATION_CONFLICT", "请在模型配置窗口统一保存配置、售价和说明。")
	case errors.Is(err, models.ErrModelDraftRemovalBlocked):
		authError(c, 409, "MODEL_DRAFT_REMOVAL_BLOCKED", "无法移除该模型，请刷新并确认模型已下架。")
	case errors.Is(err, models.ErrModelDraftRemovalMigration):
		authError(c, 503, "MODEL_DRAFT_REMOVAL_MIGRATION_REQUIRED", "当前数据库未安装草稿移除所需迁移。")
	case errors.As(err, &blocker):
		authError(c, 409, "MODEL_EXECUTION_UNAVAILABLE", blocker.Reason)
	case errors.Is(err, models.ErrActivationConfiguration):
		authError(c, 409, "MODEL_EXECUTION_UNAVAILABLE", "平台尚不支持该模型的调用协议或计费配置，不需要提交人工审核")
	case errors.Is(err, models.ErrPriceDraftConflict):
		authError(c, 409, "PRICE_DRAFT_CONFLICT", "模型状态、报价版本或价源不匹配，请刷新后重新打开售价。")
	case errors.Is(err, models.ErrPriceGroupConflict):
		authError(c, 409, "PRICE_GROUP_CONFLICT", "定价能力或计费分组与所选目录凭据或已绑定分组冲突")
	case errors.Is(err, models.ErrPriceBillingConflict):
		authError(c, 409, "PRICE_BILLING_CONFLICT", "此模型已锁定计费换算或实测依据，请核对后重新保存")
	case errors.Is(err, xiaoxiao.ErrStatus), errors.Is(err, xiaoxiao.ErrTransport), errors.Is(err, xiaoxiao.ErrResponse):
		authError(c, 502, "UPSTREAM_UNAVAILABLE", "上游目录暂不可用")
	default:
		authError(c, 500, "INTERNAL_ERROR", "服务暂时不可用")
	}
}
