package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/gin-gonic/gin"
)

var errUpstreamModelInvisible = errors.New("upstream model is not visible to the selected credential")

func registerCatalogRoutes(router *gin.Engine, authentication *auth.Service, store models.CatalogStore, client upstream.Catalog, importsDisabled bool, templates *modeltemplate.Service) {
	if authentication == nil || !store.Available() {
		return
	}
	configuredExits := []string{}
	if client != nil {
		configuredExits = []string{"xiaoxiao"}
	}
	verifyVisibility := func(ctx context.Context, scope, model string) error {
		if scope != models.XiaoxiaoCatalogScope || client == nil {
			return xiaoxiao.ErrCredential
		}
		ids, err := client.FetchModelIDs(ctx)
		if err != nil {
			return err
		}
		if !slices.Contains(ids, model) {
			return errUpstreamModelInvisible
		}
		return nil
	}
	store = store.WithUpstreamVisibility(verifyVisibility)
	group := router.Group("/api/v1/admin/upstream/models")
	group.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	group.GET("/:offering_id/price-follow", func(c *gin.Context) {
		policy, err := store.XiaoxiaoPricePolicy(c.Request.Context(), OperatorID(c), c.Param("offering_id"))
		if err != nil {
			operatorConfigurationError(c, err)
			return
		}
		c.JSON(http.StatusOK, policy)
	})
	group.PUT("/:offering_id/price-follow", func(c *gin.Context) {
		var input models.XiaoxiaoPricePolicyInput
		if !decodeTemplate(c, &input) {
			return
		}
		policy, err := store.SetXiaoxiaoPricePolicy(c.Request.Context(), OperatorID(c), c.Param("offering_id"), input)
		if err != nil {
			operatorConfigurationError(c, err)
			return
		}
		c.JSON(http.StatusOK, policy)
	})
	imports := group.Group("")
	if importsDisabled {
		imports.Use(rejectModelImport)
	}
	if templates != nil {
		imports.POST("/configurations", func(c *gin.Context) {
			var input struct {
				ModelID                 string                 `json:"model_id"`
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
			if models.OperatorRequestCapability(input.RequestProtocol) == "" {
				authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "请选择有效的请求接口。")
				return
			}
			created, err := templates.CreateOperatorModel(c.Request.Context(), store, OperatorID(c), models.XiaoxiaoCatalogScope, modeltemplate.CreateOperatorModelInput{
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
		if importsDisabled {
			c.JSON(http.StatusOK, gin.H{"items": []models.CatalogSummary{}, "configured_exits": configuredExits, "has_primary": false, "published_automatically": false, "imports_disabled": true})
			return
		}
		items, err := store.ListOperatorXiaoxiaoSummaries(c.Request.Context(), OperatorID(c), 100)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "configured_exits": configuredExits, "has_primary": false, "published_automatically": false})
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
	imports.GET("/snapshots/:snapshot_id", func(c *gin.Context) {
		items, err := store.OperatorXiaoxiaoModelGroups(c.Request.Context(), OperatorID(c), c.Param("snapshot_id"))
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, items)
	})
	imports.GET("/snapshots/:snapshot_id/price-evidence", func(c *gin.Context) {
		items, sequence, err := store.XiaoxiaoCatalogPriceEvidenceWithSequence(c.Request.Context(), OperatorID(c), c.Param("snapshot_id"))
		if err != nil {
			operatorConfigurationError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "catalog_sequence": sequence})
	})
	group.GET("/offerings", func(c *gin.Context) {
		items, err := store.ListOperatorXiaoxiaoOfferings(c.Request.Context(), OperatorID(c), time.Now())
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	group.PUT("/offerings/:id/public-description", func(c *gin.Context) {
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
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
		if err := c.ShouldBindJSON(&input); err != nil || input.Enabled == nil {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		if err := store.SetOperatorXiaoxiaoOfferingEnabled(c.Request.Context(), OperatorID(c), c.Param("id"), *input.Enabled); err != nil {
			catalogError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.DELETE("/offerings/:id", func(c *gin.Context) {
		if err := store.RemoveOperatorXiaoxiaoDraft(c.Request.Context(), OperatorID(c), c.Param("id")); err != nil {
			catalogError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.GET("/visibility", func(c *gin.Context) {
		if !requireXiaoxiaoCatalogClient(c, client) {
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
	imports.POST("/sync", func(c *gin.Context) {
		if !requireXiaoxiaoCatalogClient(c, client) {
			return
		}
		if c.Request.ContentLength > 0 {
			authError(c, 422, "INVALID_INPUT", "同步无需请求体")
			return
		}
		id, snapshot, err := refreshXiaoxiaoCatalog(c.Request.Context(), client, store)
		if err != nil {
			catalogError(c, err)
			return
		}
		// Catalog import never lists a model. An enrolled offering's sale rate
		// may still change independently as a result of this price check.
		c.JSON(http.StatusCreated, gin.H{"snapshot_id": id, "catalog_version": snapshot.CatalogVersion, "model_count": len(snapshot.Models), "association_summary": snapshot.RequestAssociations.Summary, "association_parser_version": models.RequestAssociationVersion, "published_automatically": false, "price_follow_checked": true})
	})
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
	case errors.Is(err, errUpstreamModelInvisible):
		authError(c, 409, "UPSTREAM_MODEL_NOT_VISIBLE", "该上游凭据的模型列表中没有此型号")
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
