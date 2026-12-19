package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sort"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

type CatalogExit struct {
	Client *aicost.Client
	Scope  string
}

var errUpstreamModelInvisible = errors.New("upstream model is not visible to the selected credential")

// RegisterCatalogRoutes exposes catalog discovery and draft pricing to operators.
func RegisterCatalogRoutes(router *gin.Engine, authentication *auth.Service, primary *aicost.Client, store models.CatalogStore, exits map[string]CatalogExit) {
	if authentication == nil || !store.Available() {
		return
	}
	configuredExits := make([]string, 0, len(exits))
	for name := range exits {
		configuredExits = append(configuredExits, name)
	}
	sort.Strings(configuredExits)
	store = store.WithAICostVisibility(func(ctx context.Context, scope, model string) error {
		client := primary
		if scope != models.AICostPrimaryScope {
			client = nil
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
	})
	selectClient := func(c *gin.Context) (CatalogExit, bool) {
		exit := CatalogExit{Client: primary, Scope: models.AICostPrimaryScope}
		if names, supplied := c.GetQueryArray("exit"); supplied {
			if len(names) != 1 || (names[0] != "text" && names[0] != "image" && names[0] != "video") {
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
	group.GET("", func(c *gin.Context) {
		items, err := store.ListOperatorSummaries(c.Request.Context(), OperatorID(c), 100)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "configured_exits": configuredExits, "has_primary": primary != nil, "published_automatically": false})
	})
	group.GET("/changes", func(c *gin.Context) {
		changes, err := store.OperatorCatalogChanges(c.Request.Context(), OperatorID(c))
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, changes)
	})
	group.POST("/changes/:id/acknowledge", func(c *gin.Context) {
		if err := store.AcknowledgeOperatorCatalogChange(c.Request.Context(), OperatorID(c), c.Param("id")); err != nil {
			catalogError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	group.GET("/snapshots/:snapshot_id", func(c *gin.Context) {
		items, err := store.OperatorModelGroups(c.Request.Context(), OperatorID(c), c.Param("snapshot_id"))
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, items)
	})
	group.GET("/snapshots/:snapshot_id/request-associations", func(c *gin.Context) {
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
		draft, err := store.SaveOperatorPriceDraft(c.Request.Context(), OperatorID(c), c.Param("public_model_id"), input.PriceDraftInput)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.Set(operationResource, draft.OfferingID)
		c.JSON(http.StatusOK, draft)
	})
	group.GET("/offerings", func(c *gin.Context) {
		items, err := store.ListOperatorOfferings(c.Request.Context(), OperatorID(c), time.Now())
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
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
		if err := store.SetOperatorOfferingEnabled(c.Request.Context(), OperatorID(c), c.Param("id"), *input.Enabled); err != nil {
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
	group.POST("/sync", func(c *gin.Context) {
		exit, ok := selectClient(c)
		if !ok {
			return
		}
		// The scope comes from the configured credential selected above.
		if c.Request.ContentLength > 0 {
			authError(c, 422, "INVALID_INPUT", "同步无需请求体")
			return
		}
		id, snapshot, err := refreshAICostCatalog(c.Request.Context(), exit.Client, store, exit.Scope)
		if err != nil {
			catalogError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"snapshot_id": id, "catalog_version": snapshot.CatalogVersion, "model_count": len(snapshot.Models), "association_summary": snapshot.RequestAssociations.Summary, "association_parser_version": models.RequestAssociationVersion, "published_automatically": false})
	})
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
	case errors.Is(err, errUpstreamModelInvisible):
		authError(c, 409, "UPSTREAM_MODEL_NOT_VISIBLE", "该上游凭据的模型列表中没有此型号")
	case errors.Is(err, aicost.ErrCredential):
		authError(c, 503, "UPSTREAM_UNCONFIGURED", "尚未配置所选的上游目录凭据")
	case errors.Is(err, models.ErrOfferingUnavailable):
		authError(c, 409, "OFFERING_UNAVAILABLE", "无法上架：请确认模型未退役且已有生效的平台售价")
	case errors.Is(err, models.ErrActivationMigrationRequired):
		authError(c, 503, "MODEL_ACTIVATION_MIGRATION_REQUIRED", "当前数据库尚未安装直接上架所需的迁移，请联系部署人员")
	case errors.As(err, &blocker):
		authError(c, 409, "MODEL_EXECUTION_UNAVAILABLE", blocker.Reason)
	case errors.Is(err, models.ErrActivationConfiguration):
		authError(c, 409, "MODEL_EXECUTION_UNAVAILABLE", "平台尚不支持该模型的调用协议或计费配置，不需要提交人工审核")
	case errors.Is(err, models.ErrPriceDraftConflict):
		authError(c, 409, "PRICE_DRAFT_CONFLICT", "请在草稿或已下架状态修改价格，并确认价格版本未变更")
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
