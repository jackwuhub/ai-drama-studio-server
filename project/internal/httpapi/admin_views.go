package httpapi

import (
	"errors"
	"strconv"
	"time"

	"ai-drama-studio-server/internal/adminview"
	"ai-drama-studio-server/internal/wallet"
	"github.com/gin-gonic/gin"
)

// RegisterAdminViewRoutes must receive a group already protected by
// RequireOperator. It must never be mounted on a public or user group.
func RegisterAdminViewRoutes(admin *gin.RouterGroup, views *adminview.Service, credits wallet.Service) {
	if views == nil {
		return
	}
	admin.GET("/users", func(c *gin.Context) {
		cursor, limit, ok := adminPage(c)
		if !ok {
			return
		}
		v, err := views.Users(c.Request.Context(), c.Query("search"), cursor, limit)
		if err != nil {
			adminViewError(c, err)
			return
		}
		c.JSON(200, v)
	})
	admin.GET("/users/:id", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		v, err := views.User(c.Request.Context(), c.Param("id"))
		if err != nil {
			adminViewError(c, err)
			return
		}
		c.JSON(200, v)
	})
	admin.GET("/recharge-summary", func(c *gin.Context) {
		f := adminview.RechargeSummaryFilter{Username: c.Query("username"), Source: c.Query("source"),
			Status: c.Query("status"), OrderNo: c.Query("order_no")}
		for key, dest := range map[string]**time.Time{"from": &f.From, "to": &f.To} {
			if raw := c.Query(key); raw != "" {
				value, err := time.Parse(time.RFC3339, raw)
				if err != nil {
					adminViewError(c, adminview.ErrInvalid)
					return
				}
				*dest = &value
			}
		}
		result, err := views.RechargeSummary(c.Request.Context(), f)
		if err != nil {
			adminViewError(c, err)
			return
		}
		c.JSON(200, result)
	})
	admin.GET("/recharges", func(c *gin.Context) {
		cursor, limit, ok := adminPage(c)
		if !ok {
			return
		}
		var f adminview.RechargeFilter
		f.Username, f.Source = c.Query("username"), c.Query("source")
		f.OrderNo, f.Status = c.Query("order_no"), c.Query("status")
		f.AmountMin, f.AmountMax = c.Query("amount_min"), c.Query("amount_max")
		for _, field := range []struct {
			raw  string
			dest **time.Time
		}{
			{c.Query("from"), &f.From}, {c.Query("to"), &f.To},
		} {
			if field.raw == "" {
				continue
			}
			t, err := time.Parse(time.RFC3339, field.raw)
			if err != nil {
				adminViewError(c, adminview.ErrInvalid)
				return
			}
			*field.dest = &t
		}
		v, err := views.Recharges(c.Request.Context(), f, cursor, limit)
		if err != nil {
			adminViewError(c, err)
			return
		}
		c.JSON(200, v)
	})
	if credits.Available() {
		admin.POST("/users/:id/recharge", func(c *gin.Context) {
			if !requiredID(c, c.Param("id")) {
				return
			}
			key := idempotency(c)
			if key == "" {
				return
			}
			var req struct {
				Username          string `json:"username"`
				Points            string `json:"points"`
				Reason            string `json:"reason"`
				ExternalReference string `json:"external_reference"`
			}
			if !body(c, &req) {
				return
			}
			// Exact normalized account must match the selected detail resource.
			// Wallet.Recharge rechecks active user in its own locked transaction.
			if err := views.ConfirmUser(c.Request.Context(), c.Param("id"), req.Username); err != nil {
				adminViewError(c, err)
				return
			}
			v, err := credits.Recharge(c.Request.Context(), wallet.RechargeRequest{
				OperatorID: OperatorID(c), UserID: c.Param("id"), ConfirmedUsername: req.Username, Points: req.Points,
				Reason: req.Reason, ExternalReference: req.ExternalReference, IdempotencyKey: key,
			})
			if err != nil {
				businessError(c, err)
				return
			}
			c.JSON(200, gin.H{"id": v.ID, "user_id": v.UserID, "points": v.Points,
				"available_after": v.AvailableAfter, "replayed": v.Replayed})
		})
	}
}

func adminPage(c *gin.Context) (string, int, bool) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 100 {
			adminViewError(c, adminview.ErrInvalid)
			return "", 0, false
		}
		limit = v
	}
	cursor := c.Query("cursor")
	if len(cursor) > 6 {
		adminViewError(c, adminview.ErrInvalid)
		return "", 0, false
	}
	return cursor, limit, true
}

func adminViewError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, adminview.ErrInvalid):
		authError(c, 422, "INVALID_INPUT", "查询条件无效")
	case errors.Is(err, adminview.ErrNotFound):
		authError(c, 404, "NOT_FOUND", "用户不存在或账号未匹配")
	default:
		authError(c, 500, "INTERNAL_ERROR", "服务暂时不可用")
	}
}
