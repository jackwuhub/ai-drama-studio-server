package httpapi

import (
	"net/http"
	"time"

	"ai-drama-studio-server/internal/wallet"
	"github.com/gin-gonic/gin"
)

func RegisterWalletRoutes(user, admin *gin.RouterGroup, service wallet.Service) {
	if !service.Available() {
		return
	}
	user.GET("/wallet", func(c *gin.Context) {
		value, err := service.GetBalance(c.Request.Context(), UserID(c))
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"available_points": value.Available, "reserved_points": value.Reserved, "version": value.Version})
	})
	user.GET("/wallet/consumption", func(c *gin.Context) {
		limit, _, ok := pagination(c)
		if !ok {
			return
		}
		var dates wallet.ConsumptionDates
		for _, filter := range []struct {
			name string
			date **time.Time
		}{{"from", &dates.From}, {"to", &dates.To}} {
			if values, present := c.GetQueryArray(filter.name); present {
				if len(values) != 1 {
					businessError(c, wallet.ErrInput)
					return
				}
				value, err := time.Parse(time.RFC3339, values[0])
				if err != nil {
					businessError(c, wallet.ErrInput)
					return
				}
				*filter.date = &value
			}
		}
		page, err := service.ConsumptionHistory(c.Request.Context(), UserID(c), c.Query("type"), c.Query("cursor"), limit, dates)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusOK, page)
	})
	admin.POST("/recharges/:id/reverse", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		key := idempotency(c)
		if key == "" {
			return
		}
		var req struct {
			Reason string `json:"reason"`
		}
		if !body(c, &req) {
			return
		}
		result, err := service.ReverseRecharge(c.Request.Context(), wallet.ReverseRequest{
			OperatorID: OperatorID(c), RechargeID: c.Param("id"), Reason: req.Reason, IdempotencyKey: key,
		})
		if err != nil {
			businessError(c, err)
			return
		}
		if !result.Replayed {
			c.Set(operationResource, result.RechargeID)
		}
		c.JSON(http.StatusOK, result)
	})
}
