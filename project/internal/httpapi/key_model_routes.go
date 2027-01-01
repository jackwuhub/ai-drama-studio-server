package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

func platformKeySecret(c *gin.Context) (string, bool) {
	c.Header("Cache-Control", "no-store")
	secret, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok || !apikey.ValidSecret(secret) {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED", "平台 Key 无效")
		return "", false
	}
	return secret, true
}

// RegisterKeyModelRoutes exposes platform-enabled and Key-allowed models as
// OpenAI or Anthropic model objects, with additive platform capability fields.
func RegisterKeyModelRoutes(router *gin.Engine, keys *apikey.Service, catalog models.PublicStore) {
	if keys == nil || !catalog.Available() {
		return
	}
	registerProtocolModelRoutes(router, func(ctx context.Context, secret string) ([]apikey.ModelEntry, error) {
		return keys.ListModelsWithSecret(ctx, secret, catalog)
	}, func(ctx context.Context, secret, id string) (apikey.ModelEntry, error) {
		return keys.FindModelWithSecret(ctx, secret, id, catalog)
	})
}

func registerProtocolModelRoutes(router *gin.Engine, list func(context.Context, string) ([]apikey.ModelEntry, error), find func(context.Context, string, string) (apikey.ModelEntry, error)) {
	handler := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		apiKeys := c.Request.Header.Values("X-Api-Key")
		versions := c.Request.Header.Values("Anthropic-Version")
		authorizations := c.Request.Header.Values("Authorization")
		anthropic := len(apiKeys) != 0 || len(versions) != 0
		fail := func(status int, kind, message string) {
			detail := gin.H{"type": kind, "message": message}
			if anthropic {
				c.JSON(status, gin.H{"type": "error", "error": detail})
				return
			}
			detail["code"] = kind
			c.JSON(status, gin.H{"error": detail})
		}
		if len(apiKeys) > 1 || len(authorizations) > 1 || (len(apiKeys) > 0 && len(authorizations) > 0) {
			fail(401, "authentication_error", "平台 Key 无效")
			return
		}
		var secret string
		if len(apiKeys) == 1 {
			secret = apiKeys[0]
		} else if scheme, value, ok := strings.Cut(c.GetHeader("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
			secret = value
		}
		if !apikey.ValidSecret(secret) {
			fail(401, "authentication_error", "平台 Key 无效")
			return
		}
		if len(versions) != 0 && (len(versions) != 1 || versions[0] != "2023-06-01") {
			fail(400, "invalid_request_error", "不支持该 Anthropic API 版本")
			return
		}
		failLookup := func(err error) {
			if errors.Is(err, apikey.ErrNotFound) || errors.Is(err, apikey.ErrInactive) {
				fail(401, "authentication_error", "平台 Key 无效")
			} else if errors.Is(err, apikey.ErrPublicModelNotFound) {
				fail(404, "not_found_error", "模型不存在")
			} else {
				fail(503, "api_error", "模型目录暂不可用")
			}
		}
		if id := c.Param("id"); id != "" {
			item, err := find(c.Request.Context(), secret, id)
			if err != nil {
				failLookup(err)
				return
			}
			if anthropic {
				if !hasAnthropicRoute(item) {
					failLookup(apikey.ErrPublicModelNotFound)
					return
				}
				c.JSON(200, anthropicModel(item))
			} else {
				c.JSON(200, item)
			}
			return
		}
		items, err := list(c.Request.Context(), secret)
		if err != nil {
			failLookup(err)
			return
		}
		if anthropic {
			filtered := make([]apikey.ModelEntry, 0, len(items))
			for _, item := range items {
				if hasAnthropicRoute(item) {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}
		if !anthropic {
			if items == nil {
				items = []apikey.ModelEntry{}
			}
			c.JSON(200, gin.H{"object": "list", "data": items})
			return
		}
		page, more, ok := anthropicModelPage(c, items)
		if !ok {
			fail(400, "invalid_request_error", "无效分页参数")
			return
		}
		data := make([]gin.H, 0, len(page))
		var first, last any
		for _, item := range page {
			data = append(data, anthropicModel(item))
		}
		if len(page) > 0 {
			first, last = page[0].ID, page[len(page)-1].ID
		}
		c.JSON(200, gin.H{"data": data, "has_more": more, "first_id": first, "last_id": last})
	}
	router.GET("/v1/models", handler)
	router.GET("/v1/models/:id", handler)
}

func hasAnthropicRoute(item apikey.ModelEntry) bool {
	for _, route := range item.API {
		if route.Protocol == "anthropic_messages" {
			return true
		}
	}
	return false
}

func anthropicModel(item apikey.ModelEntry) gin.H {
	out := gin.H{"type": "model", "id": item.ID, "display_name": item.Name, "created_at": item.Published.UTC().Format(time.RFC3339),
		"capability": item.Capability, "modes": item.Modes, "api": item.API, "price": item.Price}
	if item.Description != "" {
		out["description"] = item.Description
	}
	if item.Icon != "" {
		out["icon"] = item.Icon
	}
	return out
}

func anthropicModelPage(c *gin.Context, items []apikey.ModelEntry) ([]apikey.ModelEntry, bool, bool) {
	query := c.Request.URL.Query()
	limit := 20
	for _, key := range []string{"limit", "before_id", "after_id"} {
		if len(query[key]) > 1 || (len(query[key]) == 1 && query.Get(key) == "") {
			return nil, false, false
		}
	}
	if text := query.Get("limit"); text != "" {
		value, err := strconv.Atoi(text)
		if err != nil || value < 1 || value > 1000 {
			return nil, false, false
		}
		limit = value
	}
	before, after := query.Get("before_id"), query.Get("after_id")
	if before != "" && after != "" {
		return nil, false, false
	}
	if cursor := before + after; cursor != "" {
		for i, item := range items {
			if item.ID != cursor {
				continue
			}
			if before != "" {
				return items[max(0, i-limit):i], i > limit, true
			}
			items = items[i+1:]
			return items[:min(len(items), limit)], len(items) > limit, true
		}
		return nil, false, false
	}
	return items[:min(len(items), limit)], len(items) > limit, true
}
