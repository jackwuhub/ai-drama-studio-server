package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

func RegisterPublicModelRoutes(user *gin.RouterGroup, store models.PublicStore) {
	registerPublicModelRoutes(user, store, nil)
}

func registerPublicModelRoutes(user *gin.RouterGroup, store models.PublicStore, metrics *PublicModelMetrics) {
	registerQuoteParametersRoute(user, store, nil)
	registerQuoteRoute(user, store, nil)
	registerPublicModelListRoute(user, store, metrics)
	registerPublicModelDetailRoute(user, store, metrics)
}

func registerQuoteParametersRoute(group *gin.RouterGroup, store models.PublicStore, keys *apikey.Service) {
	group.GET("/models/:id/quote-parameters", func(c *gin.Context) {
		if !allowQuoteModel(c, store, keys, c.Param("id")) {
			return
		}
		quote, err := store.QuoteOptions(c.Request.Context(), c.Param("id"))
		if err != nil {
			businessError(c, err)
			return
		}
		response := gin.H{"parameters": quote.AllowedParameters, "video_reference_image": quote.VideoReferenceImage}
		if quote.RequestSeconds {
			response["duration_policy"] = "request_seconds"
		}
		c.JSON(http.StatusOK, response)
	})
}

func allowQuoteModel(c *gin.Context, store models.PublicStore, keys *apikey.Service, model string) bool {
	userID, keyID := generationActor(c)
	if keyID == "" {
		return true
	}
	ctx := c.Request.Context()
	ids, err := keys.AllowedOfferings(ctx, userID, keyID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "MODEL_UNAVAILABLE", "模型目录暂不可用")
		return false
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	_, err = store.FindPublic(ctx, keyID, allowed, time.Now().UTC(), model)
	if errors.Is(err, models.ErrPublicModelNotFound) {
		authError(c, http.StatusNotFound, "NOT_FOUND", "模型不存在")
		return false
	}
	if err != nil {
		businessError(c, err)
		return false
	}
	return true
}

func registerQuoteRoute(group *gin.RouterGroup, store models.PublicStore, keys *apikey.Service) {
	group.POST("/quotes", func(c *gin.Context) {
		var input struct {
			ModelID    string          `json:"model_id"`
			Parameters json.RawMessage `json:"parameters"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 70<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || len(input.Parameters) == 0 || input.Parameters[0] != '{' {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "需要模型和报价参数")
			return
		}
		userID, keyID := generationActor(c)
		if userID == "" {
			authError(c, http.StatusUnauthorized, "UNAUTHORIZED", "请先登录")
			return
		}
		if !allowQuoteModel(c, store, keys, input.ModelID) {
			return
		}
		quote, err := store.CreateActorQuote(c.Request.Context(), userID, keyID, input.ModelID, input.Parameters)
		if errors.Is(err, models.ErrCatalogInput) {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "报价参数超出模型支持范围")
			return
		}
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusCreated, quote)
	})
}

func registerPublicModelListRoute(group *gin.RouterGroup, store models.PublicStore, metrics *PublicModelMetrics) {
	group.GET("/models", func(c *gin.Context) {
		if _, exists := c.GetQuery("capability"); exists && len(c.QueryArray("capability")) != 1 {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "无效模型分类")
			return
		}
		capability := c.Query("capability")
		switch capability {
		case "", "text", "image_generation", "image_edit", "video_generation":
			items, err := store.ListPublic(c.Request.Context(), "", nil, time.Now().UTC())
			if errors.Is(err, models.ErrReviewUnavailable) {
				c.JSON(http.StatusOK, gin.H{"items": []any{}})
				return
			}
			if err != nil {
				businessError(c, err)
				return
			}
			filtered := make([]modelWithMetrics, 0, len(items))
			for _, item := range items {
				if capability == "" || item.Capability == capability {
					filtered = append(filtered, metrics.project(item))
				}
			}
			c.JSON(http.StatusOK, gin.H{"items": filtered})
		default:
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "无效模型分类")
		}
	})
}

func registerPublicModelDetailRoute(user *gin.RouterGroup, store models.PublicStore, metrics *PublicModelMetrics) {
	user.GET("/models/:id", func(c *gin.Context) {
		item, err := store.DetailPublic(c.Request.Context(), c.Param("id"), time.Now().UTC())
		switch {
		case errors.Is(err, models.ErrPublicModelNotFound):
			authError(c, http.StatusNotFound, "NOT_FOUND", "模型不存在")
		case errors.Is(err, models.ErrReviewUnavailable):
			authError(c, http.StatusServiceUnavailable, "MODEL_UNAVAILABLE", "模型目录暂不可用")
		case err != nil:
			businessError(c, err)
		default:
			c.JSON(http.StatusOK, metrics.project(item))
		}
	})
}
