package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/skills"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/wallet"
	"github.com/gin-gonic/gin"
)

const generationKeyContext = "identity.generation-key"

type GenerationService interface {
	Submit(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error)
	Refresh(ctx context.Context, userID, keyID, jobID string) error
	Content(ctx context.Context, userID, keyID, jobID string) ([]byte, string, error)
}

func RegisterKeyGenerationRoutes(router *gin.Engine, service GenerationService, keys *apikey.Service, catalog models.PublicStore, reads *jobs.Service) {
	registerKeyGenerationRoutes(router, service, keys, catalog, reads)
}

func registerKeyGenerationRoutes(router *gin.Engine, service GenerationService, keys *apikey.Service, catalog models.PublicStore, reads *jobs.Service) *gin.RouterGroup {
	if keys == nil || service == nil {
		return nil
	}
	group := router.Group("/v1", requireGenerationKey(keys, ""), withPublicModelNames(catalog))
	RegisterGenerationRoutes(group, service)
	registerQuoteParametersRoute(group, catalog, keys)
	registerQuoteRoute(group, catalog, keys)
	if reads.Available() {
		group.GET("/generations/:id", func(c *gin.Context) {
			id := c.Param("id")
			if !requiredID(c, id) {
				return
			}
			c.Header("Cache-Control", "no-store")
			owner, key := generationActor(c)
			result, err := reads.KeyDetail(c.Request.Context(), owner, key, id)
			if err != nil {
				jobError(c, err)
				return
			}
			rows := []jobs.Generation{result}
			if err := projectOfferingHistory(c.Request.Context(), catalog, rows, generationModelFields); err != nil {
				generationError(c, err)
				return
			}
			c.JSON(http.StatusOK, rows[0])
		})
	}
	return group
}

func requireGenerationKey(keys *apikey.Service, alternateHeader string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		var secret string
		var ok bool
		if alternate := c.Request.Header.Values(alternateHeader); alternateHeader != "" && len(alternate) > 0 {
			secret = alternate[0]
			ok = len(alternate) == 1 && len(c.Request.Header.Values("Authorization")) == 0 && apikey.ValidSecret(secret)
			if !ok {
				authError(c, http.StatusUnauthorized, "UNAUTHORIZED", "平台 Key 无效")
			}
		} else {
			secret, ok = platformKeySecret(c)
		}
		if !ok {
			c.Abort()
			return
		}
		key, err := keys.Authenticate(c.Request.Context(), secret)
		if err != nil {
			if errors.Is(err, apikey.ErrNotFound) || errors.Is(err, apikey.ErrInactive) {
				authError(c, http.StatusUnauthorized, "UNAUTHORIZED", "平台 Key 无效")
			} else {
				generationError(c, generation.ErrServiceUnavailable)
			}
			c.Abort()
			return
		}
		c.Set(generationKeyContext, key)
	}
}

func generationActor(c *gin.Context) (userID, keyID string) {
	if key, ok := c.Get(generationKeyContext); ok {
		actor := key.(apikey.Key)
		return actor.UserID, actor.ID
	}
	return UserID(c), ""
}

func RegisterGenerationRoutes(user *gin.RouterGroup, service GenerationService) {
	if links, ok := service.(interface {
		MediaURL(context.Context, string, string, string) (string, error)
	}); ok {
		user.GET("/generations/:id/url", func(c *gin.Context) {
			id := c.Param("id")
			if !requiredID(c, id) {
				return
			}
			owner, key := generationActor(c)
			link, err := links.MediaURL(c.Request.Context(), owner, key, id)
			if err != nil {
				generationError(c, err)
				return
			}
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, gin.H{"url": link})
		})
	}
	if links, ok := service.(interface {
		ImageURL(context.Context, string, string, string) (string, error)
	}); ok {
		user.GET("/generations/:id/image-url", func(c *gin.Context) {
			id := c.Param("id")
			if !requiredID(c, id) {
				return
			}
			owner, key := generationActor(c)
			link, err := links.ImageURL(c.Request.Context(), owner, key, id)
			if err != nil {
				generationError(c, err)
				return
			}
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, gin.H{"url": link})
		})
	}
	if service == nil {
		return
	}
	user.POST("/generations", func(c *gin.Context) { submitGeneration(c, service) })
	user.POST("/generations/:id/refresh", func(c *gin.Context) {
		id := c.Param("id")
		if !requiredID(c, id) {
			return
		}
		userID, keyID := generationActor(c)
		if err := service.Refresh(c.Request.Context(), userID, keyID, id); err != nil {
			generationError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	user.GET("/generations/:id/content", func(c *gin.Context) {
		id := c.Param("id")
		if !requiredID(c, id) {
			return
		}
		userID, keyID := generationActor(c)
		content, contentType, err := service.Content(c.Request.Context(), userID, keyID, id)
		if err != nil {
			generationError(c, err)
			return
		}
		c.Header("Content-Type", contentType)
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		http.ServeContent(c.Writer, c.Request, "", time.Time{}, bytes.NewReader(content))
	})
}

func submitGeneration(c *gin.Context, service GenerationService) {
	userID, keyID := generationActor(c)
	submitGenerationFor(c, service, userID, keyID, false)
}

func submitGenerationFor(c *gin.Context, service GenerationService, userID, keyID string, operatorValidation bool) {
	key := idempotency(c)
	if key == "" {
		return
	}
	var input struct {
		ModelID    string          `json:"model_id"`
		Capability string          `json:"capability"`
		QuoteID    string          `json:"quote_id"`
		Body       json.RawMessage `json:"body"`
		Skill      json.RawMessage `json:"skill"`
		SkillID    string          `json:"validation_skill_id"`
	}
	body, err := limitGenerationBody(c)
	if err == nil {
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&input); err == nil {
			switch err = decoder.Decode(new(any)); err {
			case nil:
				err = generation.ErrStoreInput
			case io.EOF:
				err = nil
			}
		}
	}
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		authError(c, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", generationBodyTooLarge)
		return
	}
	if err != nil || input.ModelID == "" ||
		len(input.Body) == 0 || input.Body[0] != '{' {
		authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "需要模型、生成类型和请求参数")
		return
	}
	if len(input.Skill) != 0 {
		authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "Skill 调用请使用 POST /v1/chat/completions")
		return
	}
	var emit func([]byte) error
	switch input.Capability {
	case "text":
		var text struct {
			Stream bool `json:"stream"`
		}
		if input.QuoteID != "" || json.Unmarshal(input.Body, &text) != nil || !text.Stream {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "文字生成需要启用流式响应")
			return
		}
		emit = generationEmitter(c)
	case "image_generation", "image_edit", "video_generation":
		if !requiredID(c, input.QuoteID) {
			return
		}
	default:
		authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "无效生成类型")
		return
	}
	if !operatorValidation && input.SkillID != "" {
		generationError(c, generation.ErrStoreInput)
		return
	}
	model, err := resolveAcceptedPublicModel(c, input.ModelID)
	if err != nil {
		generationError(c, err)
		return
	}
	request := generation.SubmitRequest{
		UserID: userID, KeyID: keyID, ModelID: model.LegacyID, AcceptedModel: model, Capability: input.Capability,
		QuoteID: input.QuoteID, IdempotencyKey: key, Body: input.Body,
	}
	if input.SkillID != "" {
		if !requiredID(c, input.SkillID) {
			return
		}
		request.ValidationSkillID = input.SkillID
	}
	defer trackAIRequest(c, input.Capability)()
	result, err := service.Submit(c.Request.Context(), request, emit)
	writeGenerationResponse(c, result, err, emit)
}

func generationEmitter(c *gin.Context) func([]byte) error {
	return func(frame []byte) error {
		c.Header("Content-Type", "text/event-stream")
		c.Header("X-Accel-Buffering", "no")
		if _, err := c.Writer.Write(frame); err != nil {
			return err
		}
		c.Writer.Flush()
		return nil
	}
}

func writeGenerationResponse(c *gin.Context, result generation.SubmitResult, err error, emit func([]byte) error) {
	if err != nil {
		if !c.Writer.Written() {
			if result.JobID != "" {
				if result.UpstreamHTTPStatus != 0 && len(result.UpstreamErrorBody) > 0 {
					status, code, message, _ := publicUpstreamTextError(result.UpstreamHTTPStatus, result.UpstreamErrorBody)
					c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}, "job_id": result.JobID, "status": result.Status})
					return
				}
				status, code, message := generationErrorDetails(err)
				c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}, "job_id": result.JobID, "status": result.Status})
				return
			}
			generationError(c, err)
			return
		}
		_, code, message := generationErrorDetails(err)
		data, _ := json.Marshal(gin.H{"error": gin.H{"code": code, "message": message}, "job_id": result.JobID, "status": result.Status})
		if emit != nil {
			_ = emit(fmt.Appendf(nil, "event: error\ndata: %s\n\n", data))
		}
		return
	}
	if emit != nil {
		data, err := json.Marshal(result)
		if err != nil {
			if !c.Writer.Written() {
				generationError(c, err)
			}
			return
		}
		_ = emit(fmt.Appendf(nil, "event: result\ndata: %s\n\n", data))
		return
	}
	c.JSON(http.StatusOK, result)
}

func generationError(c *gin.Context, err error) {
	status, code, message := generationErrorDetails(err)
	authError(c, status, code, message)
}

func generationErrorDetails(err error) (int, string, string) {
	switch {
	case errors.Is(err, generation.ErrTemporaryHosting), errors.Is(err, tempassets.ErrUnavailable):
		return http.StatusServiceUnavailable, "INPUT_HOSTING_UNAVAILABLE", "模型需要临时素材 HTTPS 托管，请联系运营配置资源地址"
	case errors.Is(err, tempassets.ErrQuota):
		return http.StatusTooManyRequests, "INPUT_STORAGE_QUOTA", "临时素材空间已达限额，请稍后重试"
	case errors.Is(err, generation.ErrStoreInput), errors.Is(err, jobs.ErrInvalid), errors.Is(err, models.ErrCatalogInput),
		errors.Is(err, upstreammedia.ErrVideoInput), errors.Is(err, upstreammedia.ErrImageInput), errors.Is(err, textstream.ErrRequest):
		return http.StatusUnprocessableEntity, "INVALID_INPUT", "输入不符合要求"
	case errors.Is(err, generation.ErrValidationSkill):
		return http.StatusUnprocessableEntity, "VALIDATION_SKILL_UNAVAILABLE", "所选 Skill 未发布或不适用于当前模型能力"
	case errors.Is(err, skills.ErrWailsOptionUnavailable):
		return http.StatusUnprocessableEntity, "SKILL_OPTION_UNAVAILABLE", "所选 Skill 当前不可用，请刷新选项"
	case errors.Is(err, generation.ErrStoreConflict):
		return http.StatusConflict, "IDEMPOTENCY_CONFLICT", "幂等键或报价已用于其他请求"
	case errors.Is(err, jobs.ErrNotFound), errors.Is(err, models.ErrPublicModelNotFound):
		return http.StatusNotFound, "NOT_FOUND", "资源不存在"
	case errors.Is(err, apikey.ErrLimit):
		return http.StatusConflict, "LIMIT_REACHED", "API Key 剩余额度不足"
	case errors.Is(err, generation.ErrPriorUsagePending):
		return http.StatusConflict, "PRIOR_USAGE_PENDING", "该 API Key 有未完成或待核账的任务，请先查看任务状态；这不是额度用完"
	case errors.Is(err, wallet.ErrInsufficientPoints):
		return http.StatusPaymentRequired, "INSUFFICIENT_POINTS", "可用积分不足"
	case errors.Is(err, generation.ErrAdmission), errors.Is(err, generation.ErrQuoteUsageUnavailable),
		errors.Is(err, models.ErrReviewUnavailable), errors.Is(err, models.ErrPublicModelUnavailable), errors.Is(err, models.ErrActivationConfiguration):
		return http.StatusUnprocessableEntity, "GENERATION_UNAVAILABLE", "模型或报价暂不可用"
	case errors.Is(err, generation.ErrTransition):
		return http.StatusConflict, "CONFLICT", "任务状态不支持此操作"
	case errors.Is(err, generation.ErrReconciliation):
		return http.StatusBadGateway, "RECONCILIATION_REQUIRED", "生成结果待核对，请查询任务状态"
	case errors.Is(err, generation.ErrServiceUnavailable), errors.Is(err, upstreammedia.ErrCredential), errors.Is(err, textstream.ErrCredential), errors.Is(err, models.ErrCatalogStorage):
		return http.StatusServiceUnavailable, "GENERATION_UNAVAILABLE", "生成服务暂不可用"
	case errors.Is(err, generation.ErrEvidence), errors.Is(err, upstreammedia.ErrTransport), errors.Is(err, upstreammedia.ErrResponse),
		errors.Is(err, upstreammedia.ErrStatus), errors.Is(err, textstream.ErrTransport):
		return http.StatusBadGateway, "UPSTREAM_ERROR", "生成服务未能确认结果，请查询任务状态"
	default:
		return http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用"
	}
}
