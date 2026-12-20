package httpapi

import (
	"bytes"
	_ "embed"
	"net/http"
	"time"

	"ai-drama-studio-server/internal/modeltestfixture"
	"github.com/gin-gonic/gin"
)

const (
	ModelTestImageFixturePath = "/model-test-fixtures/image.png"
	ModelTestVideoFixturePath = "/model-test-fixtures/video.mp4"
)

//go:embed fixtures/image.png
var modelTestImageFixture []byte

var modelTestVideoFixture = modeltestfixture.Video()

// RegisterModelTestFixtureRoutes serves the two synthetic fixtures anonymously
// for provider-side fetches. No request path is ever resolved on disk.
func RegisterModelTestFixtureRoutes(router *gin.Engine) {
	registerModelTestFixture(router, ModelTestImageFixturePath, "image/png", modelTestImageFixture)
	registerModelTestFixture(router, ModelTestVideoFixturePath, "video/mp4", modelTestVideoFixture)
}

func registerModelTestFixture(router *gin.Engine, path, contentType string, content []byte) {
	handler := func(c *gin.Context) {
		c.Header("Content-Type", contentType)
		c.Header("Cache-Control", "public, max-age=3600")
		c.Header("X-Content-Type-Options", "nosniff")
		http.ServeContent(c.Writer, c.Request, "", time.Time{}, bytes.NewReader(content))
	}
	router.GET(path, handler)
	router.HEAD(path, handler)
}
