package httpapi

import (
	"net/http"
	"time"

	"ai-drama-studio-server/internal/invitation"
	"github.com/gin-gonic/gin"
)

func RegisterInvitationRoutes(user, admin *gin.RouterGroup, service *invitation.Service) {
	if service == nil || !service.Available() {
		return
	}
	user.POST("/invite-codes", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		var req struct {
			Note string `json:"note"`
		}
		if !body(c, &req) {
			return
		}
		value, err := service.CreateCode(c.Request.Context(), UserID(c), req.Note)
		if err != nil {
			businessError(c, err)
			return
		}
		c.Set(operationResource, value.ID)
		c.JSON(http.StatusCreated, value)
	})
	user.GET("/invite-codes", func(c *gin.Context) {
		limit, _, ok := pagination(c)
		if !ok {
			return
		}
		value, err := service.ListCodes(c.Request.Context(), UserID(c), c.Query("cursor"), limit)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusOK, value)
	})
	user.GET("/referrals", func(c *gin.Context) {
		limit, _, ok := pagination(c)
		if !ok {
			return
		}
		value, err := service.ListReferrals(c.Request.Context(), UserID(c), c.Query("cursor"), limit)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusOK, value)
	})
	admin.GET("/referrals", func(c *gin.Context) {
		limit, _, ok := pagination(c)
		if !ok {
			return
		}
		from, to, ok := parseReferralDates(c)
		if !ok {
			return
		}
		value, err := service.ListAdminReferrals(c.Request.Context(), c.Query("upstream_username"), c.Query("cursor"), limit, from, to)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusOK, value)
	})
}

func parseReferralDates(c *gin.Context) (from, to *time.Time, ok bool) {
	for _, field := range []struct {
		raw string
		dst **time.Time
	}{{c.Query("from"), &from}, {c.Query("to"), &to}} {
		if field.raw == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, field.raw)
		if err != nil {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "无效时间范围")
			return nil, nil, false
		}
		*field.dst = &parsed
	}
	return from, to, true
}
