package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"ai-drama-studio-server/internal/pricing"
	"github.com/gin-gonic/gin"
)

func TestGenerationParameterErrorResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/v1/videos", func(c *gin.Context) {
		generationError(c, &pricing.ParameterError{Field: "count", Message: "需要 5–15 范围内的整数", Minimum: 5, Maximum: 15})
	})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("POST", "/v1/videos", nil))
	var body struct {
		Error struct {
			Code, Message string
			Details       pricing.ParameterError
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != 422 || body.Error.Code != "INVALID_INPUT" || body.Error.Details.Field != "seconds" || body.Error.Details.Minimum != 5 || body.Error.Details.Maximum != 15 || body.Error.Message == "" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
