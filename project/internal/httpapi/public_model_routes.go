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
	registerPublicModelListRoute(user, store, metrics, true)
	registerPublicModelDetailRoute(user, store, metrics)
}

func registerQuoteParametersRoute(group *gin.RouterGroup, store models.PublicStore, keys *apikey.Service) {
	group.GET("/models/:id/quote-parameters", withPublicModelNames(store), func(c *gin.Context) {
		model, err := resolveAcceptedPublicModel(c, c.Param("id"))
		if err != nil {
			generationError(c, err)
			return
		}
		if !allowQuoteModel(c, store, keys, model) {
			return
		}
		quote, err := store.QuoteOptionsForAcceptedModel(c.Request.Context(), model)
		if err != nil {
			businessError(c, err)
			return
		}
		response := gin.H{"parameters": quote.AllowedParameters, "video_reference_image": quote.VideoReferenceImage}
		if len(quote.ParameterPairs) > 0 {
			response["parameter_pairs"] = quote.ParameterPairs
		}
		if quote.RequestSeconds {
			response["duration_policy"] = "request_seconds"
		}
		c.JSON(http.StatusOK, response)
	})
}

func allowQuoteModel(c *gin.Context, store models.PublicStore, keys *apikey.Service, model models.AcceptedModel) bool {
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
	if model.OfferingID == "" {
		_, err = store.FindPublic(ctx, keyID, allowed, time.Now().UTC(), model.LegacyID)
	} else {
		_, err = store.FindPublicByOffering(ctx, keyID, allowed, time.Now().UTC(), model.OfferingID)
	}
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
	group.POST("/quotes", withPublicModelNames(store), func(c *gin.Context) {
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
		model, err := resolveAcceptedPublicModel(c, input.ModelID)
		if err != nil {
			generationError(c, err)
			return
		}
		if !allowQuoteModel(c, store, keys, model) {
			return
		}
		publicModel, err := displayAcceptedModelName(c, input.ModelID, model)
		if err != nil {
			generationError(c, err)
			return
		}
		quote, err := store.CreateActorQuoteForAcceptedModel(c.Request.Context(), userID, keyID, model, input.Parameters)
		if errors.Is(err, models.ErrCatalogInput) {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "报价参数超出模型支持范围")
			return
		}
		if err != nil {
			businessError(c, err)
			return
		}
		quote.ModelID = publicModel
		c.JSON(http.StatusCreated, quote)
	})
}

func registerPublicModelListRoute(group *gin.RouterGroup, store models.PublicStore, metrics *PublicModelMetrics, publicNames ...bool) {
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
			usePublicNames := len(publicNames) > 0 && publicNames[0]
			var ids []string
			for _, item := range items {
				if capability == "" || item.Capability == capability {
					filtered = append(filtered, metrics.project(item))
					if usePublicNames {
						ids = append(ids, item.OfferingID)
					}
				}
			}
			if len(ids) != 0 {
				names, err := store.PublicCallNamesByOffering(c.Request.Context(), ids)
				if err != nil {
					generationError(c, err)
					return
				}
				visible := filtered[:0]
				for _, item := range filtered {
					item.ID = names[item.OfferingID]
					if item.ID != "" {
						item.Name = projectUserModelLabel(item.Name, item.ID)
						visible = append(visible, item)
					}
				}
				filtered = visible
			}
			c.JSON(http.StatusOK, gin.H{"items": filtered})
		default:
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "无效模型分类")
		}
	})
}

func registerPublicModelDetailRoute(user *gin.RouterGroup, store models.PublicStore, metrics *PublicModelMetrics) {
	user.GET("/models/:id", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		item, err := store.FindPublicByCallName(c.Request.Context(), "", nil, time.Now().UTC(), c.Param("id"))
		switch {
		case errors.Is(err, models.ErrPublicModelNotFound):
			authError(c, http.StatusNotFound, "NOT_FOUND", "模型不存在")
		case errors.Is(err, models.ErrReviewUnavailable):
			authError(c, http.StatusServiceUnavailable, "MODEL_UNAVAILABLE", "模型目录暂不可用")
		case errors.Is(err, models.ErrCatalogStorage):
			generationError(c, err)
		case err != nil:
			businessError(c, err)
		default:
			projected := metrics.project(item)
			name, err := store.PublicCallNameByOffering(c.Request.Context(), item.OfferingID)
			if err != nil {
				generationError(c, err)
				return
			}
			if name == "" {
				authError(c, http.StatusNotFound, "NOT_FOUND", "模型不存在")
				return
			}
			projected.ID = name
			projected.Name = projectUserModelLabel(projected.Name, projected.ID)
			c.JSON(http.StatusOK, projected)
		}
	})
}
