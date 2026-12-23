package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/upstream"
	"github.com/gin-gonic/gin"
)

type CatalogExit struct {
	Client upstream.Catalog
	Scope  string
}

var errUpstreamModelInvisible = errors.New("upstream model is not visible to the selected credential")

// RegisterCatalogRoutes exposes catalog discovery and draft pricing to operators.
func RegisterCatalogRoutes(router *gin.Engine, authentication *auth.Service, primary *aicost.Client, store models.CatalogStore, exits map[string]CatalogExit) {
	registerCatalogRoutes(router, authentication, primary, store, exits, false, false, nil, nil, false, false)
}

func registerCatalogRoutes(router *gin.Engine, authentication *auth.Service, primary *aicost.Client, store models.CatalogStore, exits map[string]CatalogExit, upscaleHostingReady, importsDisabled bool, templates *modeltemplate.Service, logger *slog.Logger, autoReprice, actualBillingReady bool) {
	if authentication == nil || !store.Available() {
		return
	}
	configuredExits := make([]string, 0, len(exits))
	for name := range exits {
		configuredExits = append(configuredExits, name)
	}
	sort.Strings(configuredExits)
	verifyVisibility := func(ctx context.Context, scope, model string) error {
		var client upstream.Catalog
		if scope == models.AICostPrimaryScope && primary != nil {
			client = primary
		} else {
			for _, exit := range exits {
				if exit.Scope == scope {
					client = exit.Client
					break
				}
			}
		}
		if client == nil {
			return aicost.ErrCredential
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
	store = store.WithAICostVisibility(verifyVisibility)
	publish := store.WithAICostVisibility(func(ctx context.Context, scope, model string) error {
		if models.VideoUpscaleResolution(model) != "" && !upscaleHostingReady {
			return &models.ActivationBlocker{Reason: "视频超分需要可供上游访问的临时 HTTPS 素材托管，请完成配置后再上架。"}
		}
		return verifyVisibility(ctx, scope, model)
	})
	selectClient := func(c *gin.Context) (CatalogExit, bool) {
		exit := CatalogExit{Scope: models.AICostPrimaryScope}
		if primary != nil {
			exit.Client = primary
		}
		if names, supplied := c.GetQueryArray("exit"); supplied {
			if len(names) != 1 || names[0] == "" || len(names[0]) > 48 {
				catalogError(c, models.ErrCatalogInput)
				return CatalogExit{}, false
			}
			if _, ok := exits[names[0]]; !ok && names[0] != "text" && names[0] != "image" && names[0] != "video" {
				catalogError(c, models.ErrCatalogInput)
				return CatalogExit{}, false
			}
			exit = exits[names[0]]
		}
		if exit.Client == nil || exit.Scope == "" {
			authError(c, http.StatusServiceUnavailable, "UPSTREAM_UNCONFIGURED", "尚未配置所选的上游目录凭据")
			return CatalogExit{}, false
		}
		return exit, true
	}
	group := router.Group("/api/v1/admin/upstream/models")
	group.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	imports := group.Group("")
	if importsDisabled {
		imports.Use(rejectModelImport)
	}
	if templates != nil {
		imports.POST("/configurations", func(c *gin.Context) {
			exit, ok := selectClient(c)
			if !ok {
				return
			}
			var input struct {
				ModelID           string                 `json:"model_id"`
				RequestProtocol   string                 `json:"request_protocol"`
				SnapshotID        string                 `json:"snapshot_id,omitempty"`
				MarkupPercent     *string                `json:"markup_percent,omitempty"`
				ExpectedRevision  *int64                 `json:"expected_revision,omitempty"`
				ExpectedToken     string                 `json:"expected_config_token,omitempty"`
				RemovedProtocols  []string               `json:"removed_request_protocols,omitempty"`
				Template          modeltemplate.Template `json:"template"`
				PublicDescription *string                `json:"public_description,omitempty"`
			}
			if !decodeTemplate(c, &input) {
				return
			}
			if models.OperatorRequestCapability(input.RequestProtocol) == "" {
				authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "请选择有效的请求接口。")
				return
			}
			created, err := templates.CreateOperatorModel(c.Request.Context(), store, OperatorID(c), exit.Scope, modeltemplate.CreateOperatorModelInput{
				ModelID: input.ModelID, RequestProtocol: input.RequestProtocol, SnapshotID: input.SnapshotID, MarkupPercent: input.MarkupPercent,
				ExpectedRevision: input.ExpectedRevision, ExpectedToken: input.ExpectedToken, RemovedProtocols: input.RemovedProtocols,
				Template: input.Template, PublicDescription: input.PublicDescription,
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
			c.JSON(http.StatusOK, gin.H{"items": []models.CatalogSummary{}, "configured_exits": configuredExits, "has_primary": primary != nil, "published_automatically": false, "imports_disabled": true})
			return
		}
		items, err := store.ListOperatorSummaries(c.Request.Context(), OperatorID(c), 100)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "configured_exits": configuredExits, "has_primary": primary != nil, "published_automatically": false})
	})
	imports.GET("/changes", func(c *gin.Context) {
		changes, err := store.OperatorCatalogChanges(c.Request.Context(), OperatorID(c))
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, changes)
	})
	imports.POST("/changes/:id/acknowledge", func(c *gin.Context) {
		if err := store.AcknowledgeOperatorCatalogChange(c.Request.Context(), OperatorID(c), c.Param("id")); err != nil {
			catalogError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	imports.GET("/snapshots/:snapshot_id", func(c *gin.Context) {
		items, err := store.OperatorModelGroups(c.Request.Context(), OperatorID(c), c.Param("snapshot_id"))
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, items)
	})
	imports.GET("/snapshots/:snapshot_id/request-associations", func(c *gin.Context) {
		payload, err := store.OperatorPayload(c.Request.Context(), OperatorID(c), c.Param("snapshot_id"))
		if err != nil {
			catalogError(c, err)
			return
		}
		snapshot, err := models.ImportAICostSnapshot(payload, models.AICostPrimaryScope, time.Now())
		if err != nil {
			catalogError(c, models.ErrCatalogStorage)
			return
		}
		c.JSON(http.StatusOK, snapshot.RequestAssociations)
	})
	group.GET("/price-drafts/:public_model_id", func(c *gin.Context) {
		draft, err := store.OperatorPriceDraft(c.Request.Context(), OperatorID(c), c.Param("public_model_id"))
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, draft)
	})
	group.GET("/markup", func(c *gin.Context) {
		value, err := store.OperatorMarkup(c.Request.Context(), OperatorID(c))
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, value)
	})
	group.PUT("/markup", func(c *gin.Context) {
		var input struct {
			Percent string `json:"markup_percent"`
		}
		if !body(c, &input) {
			return
		}
		value, err := store.SaveOperatorMarkup(c.Request.Context(), OperatorID(c), input.Percent)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, value)
	})
	group.PUT("/price-drafts/:public_model_id", func(c *gin.Context) {
		var input struct {
			models.PriceDraftInput
			ExpectedVersion *int `json:"expected_version"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
		dec.DisallowUnknownFields()
		err := dec.Decode(&input)
		if err == nil {
			err = dec.Decode(new(json.RawMessage))
			if err == nil {
				err = models.ErrCatalogInput
			} else if errors.Is(err, io.EOF) {
				err = nil
			}
		}
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			authError(c, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "定价请求体过大")
			return
		}
		if err != nil || input.ExpectedVersion == nil {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		input.PriceDraftInput.ExpectedVersion = *input.ExpectedVersion
		if billing := input.PriceDraftInput.AICostBilling; billing != nil && billing.PointsPerUSD != models.AICostPointsPerYuan {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		if importsDisabled && !input.PriceDraftInput.ReusePriceSource {
			rejectModelImport(c)
			return
		}
		draft, err := store.SaveOperatorPriceDraft(c.Request.Context(), OperatorID(c), c.Param("public_model_id"), input.PriceDraftInput)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, draft)
	})
	imports.POST("/offerings", func(c *gin.Context) {
		exit, ok := selectClient(c)
		if !ok {
			return
		}
		var input models.PriceDraftInput
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.ExpectedVersion != 0 {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		if input.AICostBilling != nil && input.AICostBilling.PointsPerUSD != models.AICostPointsPerYuan {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		publicID := models.ChannelModelID(exit.Scope, input.ModelID)
		if exit.Scope != models.AICostPrimaryScope {
			if exit.Scope != "channel:"+c.Query("exit") || models.VideoUpscaleResolution(input.ModelID) != "" {
				catalogError(c, models.ErrCatalogInput)
				return
			}
		}
		draft, err := store.SaveOperatorPriceDraftForScope(c.Request.Context(), OperatorID(c), publicID, exit.Scope, input)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusCreated, draft)
	})
	imports.POST("/offerings/operator-declared", func(c *gin.Context) {
		exit, ok := selectClient(c)
		if !ok {
			return
		}
		if exit.Scope != models.AICostPrimaryScope && exit.Scope != "channel:"+c.Query("exit") {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		var input models.ManualAICostModel
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
			catalogError(c, models.ErrCatalogInput)
			return
		}
		draft, err := store.SaveManualAICostModel(c.Request.Context(), OperatorID(c), exit.Scope, input)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusCreated, draft)
	})
	group.GET("/offerings", func(c *gin.Context) {
		items, err := store.ListOperatorOfferings(c.Request.Context(), OperatorID(c), time.Now())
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
		description, err := store.SetOperatorOfferingPublicDescription(c.Request.Context(), OperatorID(c), c.Param("id"), *input.Description)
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
		if err := publish.SetOperatorOfferingEnabled(c.Request.Context(), OperatorID(c), c.Param("id"), *input.Enabled); err != nil {
			catalogError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.DELETE("/offerings/:id", func(c *gin.Context) {
		if err := store.RemoveOperatorDraft(c.Request.Context(), OperatorID(c), c.Param("id")); err != nil {
			catalogError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.GET("/visibility", func(c *gin.Context) {
		exit, ok := selectClient(c)
		if !ok {
			return
		}
		// Visibility is credential-scoped discovery, not capability or pricing approval.
		ids, err := exit.Client.FetchModelIDs(c.Request.Context())
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"model_ids": ids, "source_scope": exit.Scope, "publishable": false})
	})
	imports.POST("/sync", func(c *gin.Context) {
		exit, ok := selectClient(c)
		if !ok {
			return
		}
		// The scope comes from the configured credential selected above.
		if c.Request.ContentLength > 0 {
			authError(c, 422, "INVALID_INPUT", "同步无需请求体")
			return
		}
		work, cancel := context.WithTimeout(c.Request.Context(), catalogSyncTimeout)
		defer cancel()
		id, snapshot, err := refreshAICostCatalog(work, exit.Client, store, exit.Scope)
		quoteOnly := autoReprice && errors.Is(err, models.ErrCatalogCoverageUnverified)
		if err != nil && !quoteOnly {
			catalogError(c, err)
			return
		}
		if autoReprice {
			if quoteOnly {
				receipt, receiptErr := store.SaveCoverageQuoteReceipt(work, snapshot)
				if receiptErr != nil {
					catalogError(c, err)
					return
				}
				id = receipt
			}
			clients := aicostCatalogClients(primary, exits)
			delete(clients, exit.Scope) // Keep the exact receipt returned to the caller.
			observed := refreshObservedCatalogs(work, logger, store, clients, true)
			cancel()
			observed = append(observed, models.CatalogRepriceSnapshot{Snapshot: snapshot, ReceiptID: id, QuoteOnly: quoteOnly})
			publish, stop := context.WithTimeout(c.Request.Context(), time.Minute)
			defer stop()
			applyObservedCatalogPrices(publish, logger, store, OperatorID(c), observed, actualBillingReady && len(observed) == len(clients)+1)
		}
		if quoteOnly {
			catalogError(c, err) // Discovery still rejects this snapshot.
			return
		}
		// This flag refers to publishing new offerings, not updating saved prices.
		c.JSON(http.StatusCreated, gin.H{"snapshot_id": id, "catalog_version": snapshot.CatalogVersion, "model_count": len(snapshot.Models), "association_summary": snapshot.RequestAssociations.Summary, "association_parser_version": models.RequestAssociationVersion, "published_automatically": false})
	})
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
	case errors.Is(err, aicost.ErrCredential):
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
	case errors.Is(err, aicost.ErrStatus), errors.Is(err, aicost.ErrTransport), errors.Is(err, aicost.ErrResponse):
		authError(c, 502, "UPSTREAM_UNAVAILABLE", "上游目录暂不可用")
	default:
		authError(c, 500, "INTERNAL_ERROR", "服务暂时不可用")
	}
}
