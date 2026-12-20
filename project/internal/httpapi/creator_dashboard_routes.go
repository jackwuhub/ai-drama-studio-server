package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/creatorinsights"
	"ai-drama-studio-server/internal/creatorstats"
	"github.com/gin-gonic/gin"
)

type creatorDashboardChart interface {
	Read(context.Context, string, creatorstats.Query) (creatorstats.Report, error)
}

type creatorDashboardDetails interface {
	Details(context.Context, string, creatorinsights.DetailQuery) (creatorinsights.DetailPage, error)
	Alerts(context.Context, string) (creatorinsights.AlertList, error)
}

// RegisterCreatorDashboardRoutes mounts private dashboard reads behind the
// ordinary-user session guard. Platform API Keys and operator sessions are
// not accepted, even though owners can filter their history by key ID.
func RegisterCreatorDashboardRoutes(router *gin.Engine, authentication *auth.Service, chart *creatorstats.Service, detail *creatorinsights.Service, catalogs ...userModelNameCatalog) {
	if authentication == nil || chart == nil || detail == nil {
		return
	}
	g := router.Group("/api/v1/me/usage-dashboard")
	g.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireUser(authentication))
	if catalog := activeUserModelCatalog(catalogs); catalog != nil {
		chart = chart.WithPublicModelNames(func(ctx context.Context, ids []string) (map[string]string, error) {
			names, err := catalog.PublicCallNames(ctx, ids)
			if err != nil {
				return nil, err
			}
			public := make(map[string]string, len(ids))
			for _, id := range ids {
				public[id] = projectUserModelID(id, names)
			}
			return public, nil
		})
	}
	registerCreatorDashboardRoutes(g, chart, detail, catalogs...)
}

func registerCreatorDashboardRoutes(g *gin.RouterGroup, chart creatorDashboardChart, detail creatorDashboardDetails, catalogs ...userModelNameCatalog) {
	catalog := activeUserModelCatalog(catalogs)
	g.GET("", func(c *gin.Context) {
		q, ok := dashboardQuery(c, "window", "key_id")
		if !ok {
			return
		}
		v, err := chart.Read(c.Request.Context(), UserID(c), creatorstats.Query{Window: q.Get("window"), KeyID: q.Get("key_id")})
		if err != nil {
			dashboardError(c, err)
			return
		}
		c.JSON(http.StatusOK, v)
	})
	g.GET("/details", func(c *gin.Context) {
		q, ok := dashboardQuery(c, "kind", "start", "end", "model_id", "key_id", "limit", "cursor")
		if !ok {
			return
		}
		start, startErr := time.Parse(time.RFC3339Nano, q.Get("start"))
		end, endErr := time.Parse(time.RFC3339Nano, q.Get("end"))
		limit := 20
		var limitErr error
		if q.Has("limit") {
			limit, limitErr = strconv.Atoi(q.Get("limit"))
		}
		if startErr != nil || endErr != nil || limitErr != nil || limit < 1 || limit > 100 {
			dashboardError(c, creatorinsights.ErrInvalid)
			return
		}
		query := creatorinsights.DetailQuery{
			Kind: q.Get("kind"), Start: start, End: end, ModelID: q.Get("model_id"), KeyID: q.Get("key_id"),
			Limit: limit, Cursor: q.Get("cursor"),
		}
		ctx := c.Request.Context()
		if catalog != nil && query.ModelID != "" {
			if !query.Valid() {
				dashboardError(c, creatorinsights.ErrInvalid)
				return
			}
			id, err := catalog.ResolveCallName(ctx, query.ModelID)
			if err != nil {
				dashboardError(c, err)
				return
			}
			if id != "" {
				query.ModelID = id
			}
		}
		v, err := detail.Details(ctx, UserID(c), query)
		if err == nil {
			err = projectUserModelRows(ctx, catalog, v.Items, func(row *creatorinsights.Detail) (*string, *string) {
				return &row.ModelID, &row.Model
			})
		}
		if err != nil {
			dashboardError(c, err)
			return
		}
		c.JSON(http.StatusOK, v)
	})
	g.GET("/alerts", func(c *gin.Context) {
		if _, ok := dashboardQuery(c); !ok {
			return
		}
		v, err := detail.Alerts(c.Request.Context(), UserID(c))
		if err != nil {
			dashboardError(c, err)
			return
		}
		c.JSON(http.StatusOK, v)
	})
}

func dashboardQuery(c *gin.Context, allowed ...string) (url.Values, bool) {
	if len(c.Request.URL.RawQuery) > 4096 {
		dashboardError(c, creatorinsights.ErrInvalid)
		return nil, false
	}
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	for k, values := range q {
		known := false
		for _, a := range allowed {
			if k == a {
				known = true
				break
			}
		}
		if !known || len(values) != 1 {
			err = creatorinsights.ErrInvalid
			break
		}
	}
	if err != nil {
		dashboardError(c, creatorinsights.ErrInvalid)
		return nil, false
	}
	return q, true
}

func dashboardError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, creatorstats.ErrInvalid), errors.Is(err, creatorinsights.ErrInvalid):
		authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "查询条件无效")
	case errors.Is(err, creatorstats.ErrKeyNotFound), errors.Is(err, creatorinsights.ErrKeyNotFound):
		authError(c, http.StatusNotFound, "NOT_FOUND", "资源不存在")
	default:
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用")
	}
}
