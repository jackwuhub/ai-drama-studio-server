package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"github.com/gin-gonic/gin"
)

type modelValidationService interface {
	SubmitValidation(context.Context, generation.ValidationRequest, func([]byte) error) (generation.SubmitResult, bool, error)
}

type validationAuthentication interface {
	Authenticate(context.Context, auth.Domain, string) (auth.Principal, error)
}

func validationUser(c *gin.Context, authentication validationAuthentication) (string, bool) {
	tokens := c.Request.Header.Values("X-Validation-User-Session")
	if len(tokens) != 1 || tokens[0] == "" || len(tokens[0]) > 512 {
		authError(c, http.StatusForbidden, "VALIDATION_USER_REQUIRED", "请登录测试用户以确认计费身份")
		return "", false
	}
	user, err := authentication.Authenticate(c.Request.Context(), auth.User, tokens[0])
	if err != nil || user.ID == "" {
		authError(c, http.StatusForbidden, "VALIDATION_USER_REQUIRED", "测试用户会话失效，请重新登录")
		return "", false
	}
	return user.ID, true
}

func registerModelValidationRoute(admin *gin.RouterGroup, authentication *auth.Service, service GenerationService) {
	if service == nil {
		return
	}
	admin.POST("/model-validation/generations", func(c *gin.Context) {
		if userID, ok := validationUser(c, authentication); ok {
			submitGenerationFor(c, service, userID, "", true)
		}
	})
}

func registerOneClickModelValidationRoute(admin *gin.RouterGroup, authentication validationAuthentication, service modelValidationService) {
	admin.POST("/model-validation/one-click", func(c *gin.Context) {
		userID, ok := validationUser(c, authentication)
		if !ok {
			return
		}
		key := idempotency(c)
		if key == "" {
			return
		}
		var input struct {
			ModelID string `json:"model_id"`
			SkillID string `json:"validation_skill_id"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || input.ModelID == "" {
			generationError(c, generation.ErrStoreInput)
			return
		}
		if input.SkillID != "" && !requiredID(c, input.SkillID) {
			return
		}
		request := generation.ValidationRequest{UserID: userID, ModelID: input.ModelID, SkillID: input.SkillID, IdempotencyKey: key}
		emit := generationEmitter(c)
		result, streaming, err := service.SubmitValidation(c.Request.Context(), request, emit)
		if !streaming {
			emit = nil
		}
		writeGenerationResponse(c, result, err, emit)
	})
}
