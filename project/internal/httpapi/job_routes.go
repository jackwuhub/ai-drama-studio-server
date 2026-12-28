package httpapi

import (
	"errors"
	"time"

	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
)

// RegisterJobRoutes mounts session-only projections. The caller must pass
// groups already protected with RequireUser and RequireOperator respectively.
// Platform API Key task reads require an independently reviewed whitelist
// middleware and are intentionally not registered here.
func RegisterJobRoutes(user, admin *gin.RouterGroup, service *jobs.Service, catalogs ...offeringNameCatalog) {
	if service == nil || !service.Available() {
		return
	}
	catalog := firstOfferingNameCatalog(catalogs)
	registerUserOverviewRoute(user, service.UserOverview)
	user.GET("/generations", func(c *gin.Context) {
		cursor, limit, ok := jobPage(c)
		if !ok {
			return
		}
		available := c.Query("download_available")
		summary := c.Query("include_summary")
		if (available != "" && available != "true" && available != "false") || (summary != "" && summary != "true" && summary != "false") || len(c.QueryArray("api_key_id")) > 1 || len(c.QueryArray("include_summary")) > 1 {
			jobError(c, jobs.ErrInvalid)
			return
		}
		f := jobs.UserFilter{Type: c.Query("type"), Status: c.Query("status"), DownloadAvailable: available == "true", APIKeyID: c.Query("api_key_id"), IncludeSummary: summary == "true"}
		v, err := service.UserList(c.Request.Context(), UserID(c), f, cursor, limit)
		if err == nil {
			err = projectOfferingHistory(c.Request.Context(), catalog, v.Items, generationModelFields)
		}
		if err != nil {
			jobError(c, err)
			return
		}
		c.JSON(200, v)
	})
	user.GET("/generations/:id", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		v, err := service.UserDetail(c.Request.Context(), UserID(c), c.Param("id"))
		if err != nil {
			jobError(c, err)
			return
		}
		items := []jobs.Generation{v}
		if err := projectOfferingHistory(c.Request.Context(), catalog, items, generationModelFields); err != nil {
			jobError(c, err)
			return
		}
		c.JSON(200, items[0])
	})
	admin.GET("/generations", func(c *gin.Context) {
		cursor, limit, ok := jobPage(c)
		if !ok {
			return
		}
		review := c.Query("needs_review")
		if len(c.QueryArray("task_id")) > 1 || len(c.QueryArray("model_id")) > 1 || len(c.QueryArray("offering_id")) > 1 || len(c.QueryArray("settlement_status")) > 1 ||
			len(c.QueryArray("needs_review")) > 1 || (review != "" && review != "true" && review != "false") {
			jobError(c, jobs.ErrInvalid)
			return
		}
		f := jobs.AdminFilter{TaskID: c.Query("task_id"), Username: c.Query("username"), Type: c.Query("type"), Status: c.Query("status"), ModelID: c.Query("model_id"), OfferingID: c.Query("offering_id"),
			SettlementStatus: c.Query("settlement_status"), NeedsReview: review == "true"}
		for _, p := range []struct {
			raw string
			dst **time.Time
		}{{c.Query("from"), &f.From}, {c.Query("to"), &f.To}} {
			if p.raw == "" {
				continue
			}
			t, err := time.Parse(time.RFC3339, p.raw)
			if err != nil {
				jobError(c, jobs.ErrInvalid)
				return
			}
			*p.dst = &t
		}
		v, err := service.AdminList(c.Request.Context(), f, cursor, limit)
		if err != nil {
			jobError(c, err)
			return
		}
		c.JSON(200, v)
	})
	admin.GET("/generations/:id", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		v, err := service.AdminGenerationDetail(c.Request.Context(), c.Param("id"))
		if err != nil {
			jobError(c, err)
			return
		}
		c.JSON(200, v)
	})
}

func generationModelFields(row *jobs.Generation) (string, *string, *string) {
	return row.OfferingID, &row.ModelID, &row.Model
}

func jobPage(c *gin.Context) (string, int, bool) {
	limit, _, ok := pagination(c)
	if !ok {
		return "", 0, false
	}
	cursor := c.Query("cursor")
	return cursor, limit, true
}

func jobError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, jobs.ErrInvalid):
		authError(c, 422, "INVALID_INPUT", "查询条件无效")
	case errors.Is(err, jobs.ErrNotFound):
		authError(c, 404, "NOT_FOUND", "资源不存在")
	default:
		authError(c, 500, "INTERNAL_ERROR", "服务暂时不可用")
	}
}
