package httpapi

import (
	"errors"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/activation"
	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/invitation"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/gin-gonic/gin"
)

func businessError(c *gin.Context, err error) {
	var problem *pricing.ParameterError
	if errors.As(err, &problem) {
		generationError(c, err)
		return
	}
	switch {
	case errors.Is(err, invitation.ErrInvalidInput), errors.Is(err, invitation.ErrInvalidCursor), errors.Is(err, wallet.ErrInput), errors.Is(err, activation.ErrInvalid), errors.Is(err, apikey.ErrInvalid):
		authError(c, 422, "INVALID_INPUT", "输入不符合要求")
	case errors.Is(err, activation.ErrAlreadyCommitted):
		authError(c, 409, "ALREADY_COMMITTED", "请求可能已完成；请查询码库存或相关记录，不要更换幂等键重新提交")
	case errors.Is(err, activation.ErrIdempotencyConflict):
		authError(c, 409, "IDEMPOTENCY_CONFLICT", "同一幂等键的请求参数冲突")
	case errors.Is(err, activation.ErrCommitUnknown):
		authError(c, 503, "COMMIT_UNKNOWN", "提交结果未知；请查询记录，不要更换幂等键重新提交")
	case errors.Is(err, invitation.ErrInvalidCode), errors.Is(err, activation.ErrUnavailable):
		authError(c, 422, "INVALID_CODE", "兑换码无效、已过期或已使用")
	case errors.Is(err, wallet.ErrConflict), errors.Is(err, wallet.ErrAlreadyReversed), errors.Is(err, invitation.ErrAlreadyBound):
		authError(c, 409, "CONFLICT", "操作冲突")
	case errors.Is(err, apikey.ErrLimit):
		authError(c, 409, "LIMIT_REACHED", "额度已满")
	case errors.Is(err, apikey.ErrModel):
		authError(c, 422, "MODEL_UNAVAILABLE", "模型不可用")
	case errors.Is(err, models.ErrReviewUnavailable):
		authError(c, 422, "PRICE_UNAVAILABLE", "当前模型暂不可报价或调用，请查看已上架模型")
	case errors.Is(err, wallet.ErrNotFound), errors.Is(err, apikey.ErrNotFound), errors.Is(err, activation.ErrInactive):
		authError(c, 404, "NOT_FOUND", "资源不存在")
	default:
		authError(c, 500, "INTERNAL_ERROR", "服务暂时不可用")
	}
}
func pagination(c *gin.Context) (int, int, bool) {
	limit, offset := 20, 0
	if len(c.QueryArray("limit")) > 1 || len(c.QueryArray("offset")) > 1 || len(c.QueryArray("cursor")) > 1 {
		authError(c, 422, "INVALID_INPUT", "无效分页参数")
		return 0, 0, false
	}
	if raw := c.Query("limit"); raw != "" {
		v, e := strconv.Atoi(raw)
		if e != nil || v < 1 || v > 100 {
			authError(c, 422, "INVALID_INPUT", "无效分页参数")
			return 0, 0, false
		}
		limit = v
	}
	if raw := c.Query("offset"); raw != "" {
		v, e := strconv.Atoi(raw)
		if e != nil || v < 0 || v > 100000 {
			authError(c, 422, "INVALID_INPUT", "无效分页参数")
			return 0, 0, false
		}
		offset = v
	}
	if len(c.Query("cursor")) > 256 {
		authError(c, 422, "INVALID_INPUT", "无效分页参数")
		return 0, 0, false
	}
	return limit, offset, true
}
func idempotency(c *gin.Context) string {
	key := c.GetHeader("Idempotency-Key")
	if key == "" || len(key) > 128 || strings.TrimSpace(key) != key || strings.ContainsAny(key, "\r\n\x00") {
		authError(c, 422, "INVALID_INPUT", "需要有效幂等键")
		return ""
	}
	return key
}
func requiredID(c *gin.Context, id string) bool {
	if len(id) != 36 {
		authError(c, 422, "INVALID_INPUT", "无效资源标识")
		return false
	}
	for i, r := range id {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				authError(c, 422, "INVALID_INPUT", "无效资源标识")
				return false
			}
			continue
		}
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			authError(c, 422, "INVALID_INPUT", "无效资源标识")
			return false
		}
	}
	return true
}
