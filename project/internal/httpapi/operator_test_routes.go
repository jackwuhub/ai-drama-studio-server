package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/operatortest"
	"github.com/gin-gonic/gin"
)

func registerOperatorTestRoutes(admin *gin.RouterGroup, service *operatortest.Service) {
	if service == nil {
		// A missing feature route misleadingly looks like an unknown model.
		unavailable := func(c *gin.Context) {
			authError(c, http.StatusServiceUnavailable, "MODEL_TEST_STORAGE_UNAVAILABLE", "模型测试服务未配置，请配置 APP_OPERATOR_TEST_DIR 后重启 API")
		}
		admin.GET("/model-tests/options", unavailable)
		admin.POST("/model-tests", unavailable)
		admin.GET("/model-tests", unavailable)
		admin.GET("/model-tests/:id", unavailable)
		admin.GET("/model-tests/:id/content", unavailable)
		return
	}
	admin.GET("/model-tests/options", func(c *gin.Context) {
		modes, err := service.Runner.OperatorProbeModes(c.Request.Context(), c.Query("model_id"))
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"modes": modes})
	})
	admin.POST("/model-tests", func(c *gin.Context) {
		key := idempotency(c)
		if key == "" {
			return
		}
		var in struct {
			Model string `json:"model_id"`
			Mode  string `json:"mode"`
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2048))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || in.Model == "" || len(in.Model) > 160 {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "需要平台模型 ID 和受支持的测试模式")
			return
		}
		result, err := service.Start(c.Request.Context(), OperatorID(c), key, in.Model, in.Mode)
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, result)
	})
	admin.GET("/model-tests", func(c *gin.Context) {
		values := c.QueryArray("attempt_key")
		if len(values) != 1 || values[0] == "" || len(values[0]) > 128 {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "测试编号无效")
			return
		}
		result, err := service.Lookup(OperatorID(c), values[0])
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	admin.GET("/model-tests/:id", func(c *gin.Context) {
		result, err := service.Status(OperatorID(c), c.Param("id"))
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	admin.GET("/model-tests/:id/content", func(c *gin.Context) {
		data, mime, err := service.Content(OperatorID(c), c.Param("id"))
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.Header("Content-Type", mime)
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		http.ServeContent(c.Writer, c.Request, "", time.Time{}, bytes.NewReader(data))
	})
}

func operatorTestError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, operatortest.ErrNotFound):
		authError(c, 404, "NOT_FOUND", "测试记录或结果不存在")
	case errors.Is(err, operatortest.ErrConflict):
		authError(c, 409, "IDEMPOTENCY_CONFLICT", "测试请求编号已用于其他请求")
	case errors.Is(err, operatortest.ErrBusy):
		authError(c, 429, "MODEL_TEST_BUSY", "当前有测试正在执行，请稍后再试")
	case errors.Is(err, generation.ErrOperatorProbeMode):
		authError(c, 422, "MODEL_TEST_MODE_UNAVAILABLE", "该模型当前配置不支持此测试模式")
	case errors.Is(err, operatortest.ErrStorage):
		authError(c, 503, "MODEL_TEST_STORAGE_UNAVAILABLE", "运营测试记录暂不可用")
	default:
		generationError(c, err)
	}
}
