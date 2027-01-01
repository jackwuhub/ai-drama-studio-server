package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/wallet"
	"github.com/gin-gonic/gin"
	"strings"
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
}

// The session endpoint remains available for recovering historical media.
func registerSessionMediaURL(user *gin.RouterGroup, service GenerationService) {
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
	model, err := resolveAcceptedPublicModel(c, input.ModelID)
	if err != nil {
		generationError(c, err)
		return
	}
	request := generation.SubmitRequest{
		UserID: userID, KeyID: keyID, ModelID: model.LegacyID, AcceptedModel: model, Capability: input.Capability,
		QuoteID: input.QuoteID, IdempotencyKey: key, Body: input.Body,
	}
	defer trackAIRequest(c, input.Capability)()
	result, err := service.Submit(c.Request.Context(), request, emit)
	if input.Capability == "video_generation" {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(input.Body, &fields)
		if fields["duration"] != nil {
			err = videoParameterField(err, "duration")
		} else if fields["seconds"] != nil {
			err = videoParameterField(err, "seconds")
		}
	}
	writeGenerationResponse(c, result, err, emit)
}

func videoParameterField(err error, field string) error {
	var problem *pricing.ParameterError
	if !errors.As(err, &problem) {
		return err
	}
	copy := *problem
	if copy.Field == "count" {
		copy.Field = field
	}
	copy.Fields = append([]string(nil), problem.Fields...)
	for i, name := range copy.Fields {
		if name == "count" {
			copy.Fields[i] = field
		}
	}
	return &copy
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
	recordVideoRejection(c, err)
	var problem *pricing.ParameterError
	if errors.As(err, &problem) {
		detail := *problem
		if detail.Field == "count" && strings.HasSuffix(c.FullPath(), "/videos") {
			detail.Field = "seconds"
		}
		if strings.HasSuffix(c.FullPath(), "/videos") {
			detail.Fields = append([]string(nil), problem.Fields...)
			for i, field := range detail.Fields {
				if field == "count" {
					detail.Fields[i] = "seconds"
				}
			}
		}
		c.Set("generation_error_code", "INVALID_INPUT")
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": gin.H{"code": "INVALID_INPUT", "message": detail.Error(), "details": detail}})
		return
	}
	status, code, message := generationErrorDetails(err)
	authError(c, status, code, message)
}

func generationErrorDetails(err error) (int, string, string) {
	var problem *pricing.ParameterError
	if errors.As(err, &problem) {
		return http.StatusUnprocessableEntity, "INVALID_INPUT", problem.Error()
	}
	switch {
	case errors.Is(err, generation.ErrTemporaryHosting), errors.Is(err, tempassets.ErrUnavailable):
		return http.StatusServiceUnavailable, "INPUT_HOSTING_UNAVAILABLE", "模型需要临时素材 HTTPS 托管，请联系运营配置资源地址"
	case errors.Is(err, tempassets.ErrQuota):
		return http.StatusTooManyRequests, "INPUT_STORAGE_QUOTA", "临时素材空间已达限额，请稍后重试"
	case errors.Is(err, generation.ErrStoreInput), errors.Is(err, jobs.ErrInvalid), errors.Is(err, models.ErrCatalogInput),
		errors.Is(err, upstreammedia.ErrVideoInput), errors.Is(err, upstreammedia.ErrImageInput), errors.Is(err, textstream.ErrRequest):
		return http.StatusUnprocessableEntity, "INVALID_INPUT", "输入不符合要求"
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
	case errors.Is(err, generation.ErrXiaoxiaoBillingTermsUnavailable):
		return http.StatusServiceUnavailable, "MODEL_BILLING_UNAVAILABLE", "模型暂不可用，请联系运营确认计费配置"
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
