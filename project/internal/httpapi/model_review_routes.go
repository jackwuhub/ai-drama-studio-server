package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

// RegisterModelReviewRoutes registers operator listing diagnostics and upstream test imports.
func RegisterModelReviewRoutes(router *gin.Engine, authentication *auth.Service, store models.ReviewPreflightStore) {
	registerModelReviewRoutes(router, authentication, store, false)
}

func registerModelReviewRoutes(router *gin.Engine, authentication *auth.Service, store models.ReviewPreflightStore, importsDisabled bool) {
	if router == nil || authentication == nil || !store.Available() {
		return
	}
	group := router.Group("/api/v1/admin/model-reviews")
	group.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	if importsDisabled {
		// These legacy review/pilot routes compare against a distributor import.
		// Configured diagnostics and model publication are separate endpoints.
		group.Use(rejectModelImport)
	}
	group.GET("/gaps", func(c *gin.Context) {
		limit, ok := modelReviewLimit(c)
		if !ok {
			return
		}
		items, err := store.ListGaps(c.Request.Context(), OperatorID(c), time.Now().UTC(), limit)
		if err != nil {
			modelReviewError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	group.GET("/pending-snapshots", func(c *gin.Context) {
		limit, ok := modelReviewLimit(c)
		if !ok {
			return
		}
		items, err := store.PendingSnapshots(c.Request.Context(), OperatorID(c), limit)
		if err != nil {
			modelReviewError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	preflight := func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		item, err := store.Preflight(c.Request.Context(), OperatorID(c), c.Param("id"), time.Now().UTC())
		if err != nil {
			modelReviewError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	}
	group.GET("/offerings/:id", preflight)
	group.GET("/offerings/:id/preflight", preflight)
	group.POST("/offerings/:id/tests", func(c *gin.Context) {
		var input models.ModelTestImport
		if !requiredID(c, c.Param("id")) || !decodeModelReview(c, &input) {
			return
		}
		evidence, err := store.ImportTest(c.Request.Context(), OperatorID(c), c.Param("id"), input)
		if err != nil {
			modelReviewError(c, err)
			return
		}
		c.JSON(http.StatusCreated, evidence)
	})
}

func decodeModelReview(c *gin.Context, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		modelReviewError(c, models.ErrCatalogInput)
		return false
	}
	return true
}

func modelReviewLimit(c *gin.Context) (int, bool) {
	raw := c.Query("limit")
	if raw == "" {
		return 20, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > 100 {
		authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "无效分页参数")
		return 0, false
	}
	return limit, true
}

func modelReviewError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, models.ErrCatalogForbidden):
		authError(c, 403, "FORBIDDEN", "无权操作模型实测")
	case errors.Is(err, models.ErrCatalogInput):
		authError(c, 422, "INVALID_INPUT", "模型实测参数无效")
	case errors.Is(err, models.ErrCatalogNotFound):
		authError(c, 404, "NOT_FOUND", "模型不存在")
	case errors.Is(err, models.ErrReviewConflict):
		authError(c, 409, "REVIEW_CONFLICT", "模型实测证据已变更或无效")
	case errors.Is(err, models.ErrReviewUnavailable):
		authError(c, 503, "REVIEW_UNAVAILABLE", "模型实测存储尚不可用")
	default:
		authError(c, 500, "INTERNAL_ERROR", "服务暂时不可用")
	}
}
