package httpapi

import (
	"context"

	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
)

func registerUserOverviewRoute(user *gin.RouterGroup, overview func(context.Context, string, int, string) (jobs.Overview, error)) {
	user.GET("/me/overview", func(c *gin.Context) {
		var days int
		switch c.Query("days") {
		case "7":
			days = 7
		case "30":
			days = 30
		default:
			jobError(c, jobs.ErrInvalid)
			return
		}
		v, err := overview(c.Request.Context(), UserID(c), days, c.Query("timezone"))
		if err != nil {
			jobError(c, err)
			return
		}
		c.JSON(200, v)
	})
}
