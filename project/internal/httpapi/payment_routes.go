package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/payments"
	"ai-drama-studio-server/internal/payments/storage"
	"ai-drama-studio-server/internal/payments/wechat"
	"github.com/gin-gonic/gin"
)

var paymentKey = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,128}$`)

func readPaymentKey(c *gin.Context) (string, bool) {
	values := c.Request.Header.Values("Idempotency-Key")
	if len(values) == 1 && paymentKey.MatchString(values[0]) {
		return values[0], true
	}
	paymentError(c, storage.ErrInvalid)
	return "", false
}

func paymentBody(c *gin.Context, into any) bool {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10))
	d.DisallowUnknownFields()
	if d.Decode(into) == nil && d.Decode(new(json.RawMessage)) == io.EOF {
		return true
	}
	paymentError(c, storage.ErrInvalid)
	return false
}

func paymentError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, storage.ErrInvalid):
		authError(c, http.StatusBadRequest, "INVALID_PAYMENT_INPUT", "支付参数无效")
	case errors.Is(err, storage.ErrNotFound):
		authError(c, http.StatusNotFound, "PAYMENT_NOT_FOUND", "套餐或订单不存在")
	case errors.Is(err, storage.ErrInsufficientPoints):
		authError(c, http.StatusConflict, "INSUFFICIENT_POINTS", "可用积分不足，不能申请退款")
	case errors.Is(err, storage.ErrConflict):
		authError(c, http.StatusConflict, "PAYMENT_CONFLICT", "订单状态或退款额度已变化，请刷新后重试")
	case errors.Is(err, payments.ErrProvider):
		authError(c, http.StatusServiceUnavailable, "PAYMENT_PROVIDER_UNAVAILABLE", "支付渠道结果待确认，请稍后查单")
	default:
		authError(c, http.StatusInternalServerError, "PAYMENT_UNAVAILABLE", "支付服务暂不可用")
	}
}

type adminPaymentOrder struct {
	storage.Order
	MerchantOrderNo string `json:"merchantOrderNo"`
}

func adminOrder(o storage.Order) adminPaymentOrder { return adminPaymentOrder{o, o.MerchantOrderNo} }

func registerPaymentRoutes(r *gin.Engine, authn *auth.Service, service *payments.Service, history *storage.Repository) {
	noCache := func(c *gin.Context) { c.Header("Cache-Control", "no-store") }
	if history == nil && service != nil {
		history = service.Store
	}
	r.GET("/api/v1/payments/status", noCache, func(c *gin.Context) {
		c.JSON(200, gin.H{"enabled": authn != nil && service != nil, "history_available": authn != nil && history != nil})
	})
	if authn == nil {
		return
	}
	admin := r.Group("/api/v1/admin", noCache, RequireOperator(authn))
	if history != nil {
		registerAdminPaymentHistory(admin, history)
	}
	if service == nil {
		return
	}
	store := service.Store
	r.POST("/api/v1/payments/wechat/notify", noCache, func(c *gin.Context) {
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, int64(wechat.MaxNotificationBytes)))
		if err != nil {
			c.JSON(400, gin.H{"code": "FAIL", "message": "invalid notification"})
			return
		}
		if err = service.Notify(c.Request.Context(), c.Request.Header, body); err != nil {
			status := http.StatusServiceUnavailable
			if errors.Is(err, payments.ErrReceipt) {
				status = http.StatusBadRequest
			}
			c.JSON(status, gin.H{"code": "FAIL", "message": "notification not accepted"})
			return
		}
		c.Status(http.StatusNoContent)
	})
	user := r.Group("/api/v1/me", noCache, RequireUser(authn))
	user.GET("/recharge-packages", func(c *gin.Context) {
		items, err := store.ListPackages(c.Request.Context(), true)
		if err != nil {
			paymentError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": items})
	})
	user.POST("/payment-orders", func(c *gin.Context) {
		var input struct {
			PackageID string `json:"packageId"`
		}
		key, ok := readPaymentKey(c)
		if !ok || !paymentBody(c, &input) {
			return
		}
		order, err := service.CreateOrder(c.Request.Context(), UserID(c), input.PackageID, key)
		if errors.Is(err, payments.ErrProvider) && order.ID != "" {
			c.JSON(202, order)
			return
		}
		if err != nil {
			paymentError(c, err)
			return
		}
		c.JSON(201, order)
	})
	user.GET("/payment-orders/:id", func(c *gin.Context) {
		order, err := store.GetOrder(c.Request.Context(), UserID(c), c.Param("id"))
		if err != nil {
			paymentError(c, err)
			return
		}
		c.JSON(200, order)
	})
	user.GET("/payment-orders", func(c *gin.Context) {
		limit, offset, ok := paymentPage(c)
		if !ok {
			return
		}
		items, err := store.ListOrders(c.Request.Context(), UserID(c), limit+1, offset)
		if err != nil {
			paymentError(c, err)
			return
		}
		sendPaymentPage(c, items, limit, offset)
	})
	admin.GET("/payment-packages", func(c *gin.Context) {
		items, err := store.ListPackages(c.Request.Context(), false)
		if err != nil {
			paymentError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": items})
	})
	save := func(c *gin.Context) {
		var input storage.PackageInput
		if !paymentBody(c, &input) {
			return
		}
		pkg, err := store.SavePackage(c.Request.Context(), c.Param("id"), input)
		if err != nil {
			paymentError(c, err)
			return
		}
		c.JSON(200, pkg)
	}
	admin.POST("/payment-packages", save)
	admin.PATCH("/payment-packages/:id", save)
	admin.DELETE("/payment-packages/:id", func(c *gin.Context) {
		if err := store.DeletePackage(c.Request.Context(), c.Param("id")); err != nil {
			paymentError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	admin.POST("/payment-orders/:id/refresh", func(c *gin.Context) {
		order, err := service.RefreshOrder(c.Request.Context(), c.Param("id"))
		if err != nil {
			paymentError(c, err)
			return
		}
		c.JSON(200, adminOrder(order))
	})
	admin.POST("/payment-orders/:id/refunds", func(c *gin.Context) {
		var input struct {
			AmountFen int64 `json:"amountFen"`
		}
		key, ok := readPaymentKey(c)
		if !ok || !paymentBody(c, &input) {
			return
		}
		refund, err := service.CreateRefund(c.Request.Context(), c.Param("id"), OperatorID(c), key, input.AmountFen)
		if errors.Is(err, payments.ErrProvider) && refund.ID != "" {
			c.JSON(202, refund)
			return
		}
		if err != nil {
			paymentError(c, err)
			return
		}
		c.JSON(201, refund)
	})
}

func registerAdminPaymentHistory(admin *gin.RouterGroup, history *storage.Repository) {
	admin.GET("/payment-orders", func(c *gin.Context) {
		limit, offset, ok := paymentPage(c)
		if !ok {
			return
		}
		filter, ok := paymentFilters(c)
		if !ok {
			return
		}
		orders, err := history.ListAdminOrders(c.Request.Context(), filter, limit+1, offset)
		if err != nil {
			paymentError(c, err)
			return
		}
		items := make([]adminPaymentOrder, 0, len(orders))
		for _, order := range orders {
			items = append(items, adminOrder(order))
		}
		sendPaymentPage(c, items, limit, offset)
	})
	admin.GET("/payment-orders/:id", func(c *gin.Context) {
		order, err := history.GetAdminOrder(c.Request.Context(), c.Param("id"))
		if err != nil {
			paymentError(c, err)
			return
		}
		c.JSON(200, adminOrder(order))
	})
}

func paymentPage(c *gin.Context) (int, int, bool) {
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "20"))
	offset, offsetErr := strconv.Atoi(c.DefaultQuery("cursor", "0"))
	if limitErr == nil && offsetErr == nil && limit >= 1 && limit <= 49 && offset >= 0 && offset <= 100000 {
		return limit, offset, true
	}
	paymentError(c, storage.ErrInvalid)
	return 0, 0, false
}

func sendPaymentPage[T any](c *gin.Context, items []T, limit, offset int) {
	if items == nil {
		items = []T{}
	}
	if len(items) > limit {
		c.JSON(200, gin.H{"items": items[:limit], "next_cursor": strconv.Itoa(offset + limit)})
		return
	}
	c.JSON(200, gin.H{"items": items})
}

func paymentFilters(c *gin.Context) (storage.AdminOrderFilter, bool) {
	f := storage.AdminOrderFilter{Username: c.Query("username"), OrderNo: c.Query("order_no"), Status: c.Query("status")}
	for key, dest := range map[string]**time.Time{"from": &f.From, "to": &f.To} {
		if raw := c.Query(key); raw != "" {
			value, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				paymentError(c, storage.ErrInvalid)
				return f, false
			}
			*dest = &value
		}
	}
	for key, dest := range map[string]**int64{"amount_min": &f.PointsMin, "amount_max": &f.PointsMax} {
		if raw := c.Query(key); raw != "" {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || value < 0 {
				paymentError(c, storage.ErrInvalid)
				return f, false
			}
			*dest = &value
		}
	}
	return f, true
}
