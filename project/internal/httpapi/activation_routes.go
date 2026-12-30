package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"ai-drama-studio-server/internal/activation"
	"github.com/gin-gonic/gin"
)

func RegisterActivationRoutes(user, admin *gin.RouterGroup, service *activation.Service) {
	if service == nil || !service.Available() {
		return
	}
	limiter := &activationRedeemLimiter{hits: make(map[string]redeemAttempts)}
	user.POST("/activation-codes/redeem", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		source, _, err := net.SplitHostPort(c.Request.RemoteAddr)
		if err != nil {
			source = c.Request.RemoteAddr
		}
		if !limiter.allow(time.Now(), UserID(c), source) {
			c.Header("Retry-After", "60")
			authError(c, http.StatusTooManyRequests, "RATE_LIMITED", "兑换请求过于频繁，请稍后重试")
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if !body(c, &req) {
			return
		}
		v, err := service.Redeem(c.Request.Context(), UserID(c), req.Code)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"id": v.ID, "code_id": v.CodeID, "code_prefix": v.CodePrefix, "duration": v.Duration, "queue_position": v.QueuePosition, "redeemed_at": v.RedeemedAt, "effective_at": v.EffectiveAt, "expires_at": v.ExpiresAt})
	})
	user.GET("/me/activation", func(c *gin.Context) {
		v, err := service.Membership(c.Request.Context(), UserID(c))
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"active": v.Active, "expires_at": v.ExpiresAt, "redeemed_count": v.RedeemedCount})
	})
	user.GET("/me/activation-codes", func(c *gin.Context) {
		limit, offset, ok := pagination(c)
		if !ok {
			return
		}
		if queryPresent(c, "cursor") {
			if queryPresent(c, "offset") || len(c.QueryArray("cursor")) != 1 {
				authError(c, 422, "INVALID_INPUT", "不能混用分页参数")
				return
			}
			page, err := service.UserHistoryCursor(c.Request.Context(), UserID(c), c.Query("cursor"), limit)
			if err != nil {
				businessError(c, err)
				return
			}
			c.JSON(200, page)
			return
		}
		items, err := service.UserHistory(c.Request.Context(), UserID(c), limit, offset)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": items})
	})
	admin.POST("/activation-codes", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		key := idempotency(c)
		if key == "" {
			return
		}
		var req struct {
			Duration activation.Duration `json:"duration"`
			Count    *int                `json:"count"`
		}
		if !body(c, &req) {
			return
		}
		if _, err := activation.End(time.Now(), req.Duration); err != nil {
			businessError(c, err)
			return
		}
		if req.Count != nil {
			codes, err := service.CreateBatch(c.Request.Context(), OperatorID(c), req.Duration, *req.Count, key)
			if err != nil {
				businessError(c, err)
				return
			}
			items := make([]gin.H, 0, len(codes))
			for _, code := range codes {
				items = append(items, gin.H{"id": code.ID, "code": code.Plaintext, "prefix": code.Prefix, "duration": code.Duration})
			}
			c.JSON(201, gin.H{"items": items})
			return
		}
		v, err := service.CreateWithKey(c.Request.Context(), OperatorID(c), req.Duration, key)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(201, gin.H{"id": v.ID, "code": v.Plaintext, "prefix": v.Prefix, "duration": v.Duration})
	})
	admin.GET("/activation-codes", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		limit, offset, ok := pagination(c)
		if !ok {
			return
		}
		if queryPresent(c, "cursor") {
			if queryPresent(c, "offset") || len(c.QueryArray("cursor")) != 1 {
				authError(c, 422, "INVALID_INPUT", "不能混用分页参数")
				return
			}
			list := service.OperatorCodesCursor
			if c.Query("masked") == "1" {
				list = service.OperatorCodesMaskedCursor
			}
			page, err := list(c.Request.Context(), OperatorID(c), c.Query("cursor"), limit)
			if err != nil {
				businessError(c, err)
				return
			}
			c.JSON(200, page)
			return
		}
		items, err := service.OperatorCodes(c.Request.Context(), OperatorID(c), limit, offset)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": items})
	})
	admin.GET("/activation-codes/export", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		// Bound the database snapshot, workbook construction and concurrent memory use.
		select {
		case <-activationExportSlot:
			defer func() { activationExportSlot <- struct{}{} }()
		default:
			authError(c, http.StatusTooManyRequests, "EXPORT_BUSY", "激活码正在导出，请稍后重试")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
		defer cancel()
		status := c.DefaultQuery("status", "all")
		payload, err := service.ExportOperatorCodesFiltered(ctx, OperatorID(c), status)
		if errors.Is(err, activation.ErrExportTooLarge) {
			authError(c, 422, "EXPORT_TOO_LARGE", "库存超出单份 Excel 的行数上限")
			return
		}
		if err != nil {
			businessError(c, err)
			return
		}
		c.Header("Content-Disposition", `attachment; filename="activation-codes.xlsx"`)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, activation.ExcelContentType, payload)
	})
	user.POST("/point-codes/redeem", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		source, _, err := net.SplitHostPort(c.Request.RemoteAddr)
		if err != nil {
			source = c.Request.RemoteAddr
		}
		if !limiter.allow(time.Now(), UserID(c), source) {
			c.Header("Retry-After", "60")
			authError(c, 429, "RATE_LIMITED", "兑换请求过于频繁，请稍后重试")
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if !body(c, &req) {
			return
		}
		points, err := service.RedeemPoints(c.Request.Context(), UserID(c), req.Code)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"points": points})
	})
	admin.POST("/point-codes", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		key := idempotency(c)
		if key == "" {
			return
		}
		var req struct {
			Points   string              `json:"points"`
			Duration activation.Duration `json:"duration"`
			Count    int                 `json:"count"`
		}
		if !body(c, &req) {
			return
		}
		codes, err := service.CreatePointCodes(c.Request.Context(), OperatorID(c), req.Points, req.Duration, req.Count, key)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(201, gin.H{"items": codes})
	})
	admin.GET("/point-codes", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		limit, _, ok := pagination(c)
		if !ok {
			return
		}
		page, err := service.PointCodesPage(c.Request.Context(), OperatorID(c), c.Query("cursor"), limit)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, page)
	})
	admin.GET("/point-codes/:id", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if !requiredID(c, c.Param("id")) {
			return
		}
		code, err := service.OperatorPointCode(c.Request.Context(), OperatorID(c), c.Param("id"))
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"code": code})
	})
	admin.GET("/point-codes/export", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		select {
		case <-activationExportSlot:
			defer func() { activationExportSlot <- struct{}{} }()
		default:
			authError(c, 429, "EXPORT_BUSY", "兑换码正在导出，请稍后重试")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
		defer cancel()
		payload, err := service.ExportPointCodes(ctx, OperatorID(c), c.DefaultQuery("status", "all"))
		if errors.Is(err, activation.ErrExportTooLarge) {
			authError(c, 422, "EXPORT_TOO_LARGE", "库存超出单份 Excel 的行数上限")
			return
		}
		if err != nil {
			businessError(c, err)
			return
		}
		c.Header("Content-Disposition", `attachment; filename="point-codes.xlsx"`)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(200, activation.ExcelContentType, payload)
	})
	admin.POST("/users/:id/activation-codes", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if !requiredID(c, c.Param("id")) {
			return
		}
		key := idempotency(c)
		if key == "" {
			return
		}
		var req struct {
			Duration activation.Duration `json:"duration"`
		}
		if !body(c, &req) {
			return
		}
		if _, err := activation.End(time.Now(), req.Duration); err != nil {
			businessError(c, err)
			return
		}
		code, redemption, err := service.CreateForUserWithKey(c.Request.Context(), OperatorID(c), c.Param("id"), req.Duration, key)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(201, gin.H{"code": gin.H{"id": code.ID, "code": code.Plaintext, "prefix": code.Prefix, "duration": code.Duration}, "redemption": gin.H{"id": redemption.ID, "code_id": redemption.CodeID, "code_prefix": redemption.CodePrefix, "duration": redemption.Duration, "user_id": redemption.UserID, "queue_position": redemption.QueuePosition, "redeemed_at": redemption.RedeemedAt, "effective_at": redemption.EffectiveAt, "expires_at": redemption.ExpiresAt}})
	})
	admin.GET("/users/:id/activation-codes", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		limit, offset, ok := pagination(c)
		if !ok {
			return
		}
		if queryPresent(c, "cursor") {
			if queryPresent(c, "offset") || len(c.QueryArray("cursor")) != 1 {
				authError(c, 422, "INVALID_INPUT", "不能混用分页参数")
				return
			}
			page, err := service.OperatorUserHistoryCursor(c.Request.Context(), OperatorID(c), c.Param("id"), c.Query("cursor"), limit)
			if err != nil {
				businessError(c, err)
				return
			}
			c.JSON(200, page)
			return
		}
		items, err := service.OperatorUserHistory(c.Request.Context(), OperatorID(c), c.Param("id"), limit, offset)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": items})
	})
}

func queryPresent(c *gin.Context, key string) bool { _, ok := c.GetQuery(key); return ok }

var activationExportSlot = func() chan struct{} {
	ch := make(chan struct{}, 1)
	ch <- struct{}{}
	return ch
}()

type redeemAttempts struct {
	expires time.Time
	count   int
}

// Process-local defense in depth. In multi-replica production, apply an edge
// limit across replicas. Never derive the address from untrusted headers.
type activationRedeemLimiter struct {
	mu          sync.Mutex
	hits        map[string]redeemAttempts
	nextCleanup time.Time
}

func (l *activationRedeemLimiter) allow(now time.Time, user, source string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.nextCleanup) {
		for key, attempt := range l.hits {
			if !now.Before(attempt.expires) {
				delete(l.hits, key)
			}
		}
		l.nextCleanup = now.Add(time.Minute)
	}
	keys := [2]string{"user:" + user, "source:" + source}
	limits := [2]int{5, 30}
	var current [2]redeemAttempts
	for i, key := range keys {
		current[i] = l.hits[key]
		if !now.Before(current[i].expires) {
			current[i] = redeemAttempts{expires: now.Add(time.Minute)}
		}
		if current[i].count >= limits[i] {
			return false
		}
	}
	if len(l.hits) > 20_000-len(keys) {
		return false
	}
	for i, key := range keys {
		current[i].count++
		l.hits[key] = current[i]
	}
	return true
}
