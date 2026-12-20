package httpapi

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

// Distinguish omitted selections from [] (explicit all) and reject null.
type keyModelSelection []string

func (s *keyModelSelection) UnmarshalJSON(data []byte) error {
	var ids []*string
	if err := json.Unmarshal(data, &ids); err != nil {
		return err
	}
	if ids == nil {
		return errors.New("allowed_offering_ids must be an array")
	}
	selection := make(keyModelSelection, 0, len(ids))
	for _, id := range ids {
		if id == nil {
			return errors.New("allowed_offering_ids must contain strings")
		}
		selection = append(selection, *id)
	}
	*s = selection
	return nil
}

// Only explicitly designated operators may disclose another user's credential.
// Audit the successful lookup before responding; never audit the secret itself.
func registerOperatorAPIKeyRoutes(admin *gin.RouterGroup, service *apikey.Service, auditing *auth.Service) {
	if service == nil {
		return
	}
	allowed := make(map[string]bool)
	for _, id := range strings.Split(os.Getenv("APP_KEY_RECOVERY_OPERATOR_IDS"), ",") {
		if id = strings.ToLower(strings.TrimSpace(id)); id != "" {
			allowed[id] = true
		}
	}
	admin.GET("/users/:id/api-keys", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if !requiredID(c, c.Param("id")) {
			return
		}
		now := time.Now().UTC()
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		keys, err := service.List(c.Request.Context(), c.Param("id"), start, start.AddDate(0, 1, 0))
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": keys, "can_reveal": allowed[strings.ToLower(OperatorID(c))]})
	})
	admin.GET("/users/:id/api-keys/:key_id/secret", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		p, ok := principal(c)
		if !ok || p.Domain != auth.Operator || !allowed[strings.ToLower(p.ID)] {
			authError(c, 403, "KEY_RECOVERY_NOT_ALLOWED", "当前运营账号未配置 Key 原文查看权限")
			return
		}
		if !requiredID(c, c.Param("id")) || !requiredID(c, c.Param("key_id")) {
			return
		}
		secret, err := service.Reveal(c.Request.Context(), c.Param("id"), c.Param("key_id"))
		if err != nil {
			businessError(c, err)
			return
		}
		if !auditing.Available() {
			authError(c, 503, "AUDIT_UNAVAILABLE", "审计服务不可用，暂不能查看原文")
			return
		}
		if err := auditing.RecordOperation(c.Request.Context(), p, "api_key.admin_revealed", "api_key", c.Param("key_id")); err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"secret": secret})
	})
}

func RegisterAPIKeyRoutes(user *gin.RouterGroup, service *apikey.Service, catalogs ...userModelNameCatalog) {
	if service == nil {
		return
	}
	catalog := activeUserModelCatalog(catalogs)
	user.POST("/api-keys", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		var req struct {
			Alias              string            `json:"alias"`
			AllowedOfferingIDs keyModelSelection `json:"allowed_offering_ids"`
			PointsLimit        string            `json:"points_limit"`
			ExpirationMode     string            `json:"expiration_mode"`
			ExpiresAt          *time.Time        `json:"expires_at"`
		}
		if !body(c, &req) {
			return
		}
		if (req.ExpirationMode != "permanent" && req.ExpirationMode != "at") || (req.ExpirationMode == "at" && req.ExpiresAt == nil) || (req.ExpirationMode == "permanent" && req.ExpiresAt != nil) {
			authError(c, 422, "INVALID_INPUT", "无效有效期")
			return
		}
		created, err := service.Create(c.Request.Context(), UserID(c), apikey.CreateInput{Alias: req.Alias, AllowedOfferingIDs: req.AllowedOfferingIDs, PointsLimit: req.PointsLimit, ExpiresAt: req.ExpiresAt})
		if err != nil {
			keyCreateError(c, err)
			return
		}
		c.Set(operationResource, created.ID)
		c.JSON(201, created)
	})
	user.GET("/api-keys", func(c *gin.Context) {
		now := time.Now().UTC()
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		items, err := service.List(c.Request.Context(), UserID(c), start, start.AddDate(0, 1, 0))
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": items})
	})
	for _, action := range []string{"pause", "resume"} {
		action := action
		user.POST("/api-keys/:id/"+action, func(c *gin.Context) {
			if !requiredID(c, c.Param("id")) {
				return
			}
			if err := service.SetStatus(c.Request.Context(), UserID(c), c.Param("id"), action); err != nil {
				businessError(c, err)
				return
			}
			c.Status(204)
		})
	}
	user.DELETE("/api-keys/:id", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		if err := service.Delete(c.Request.Context(), UserID(c), c.Param("id")); err != nil {
			businessError(c, err)
			return
		}
		c.Status(204)
	})
	user.GET("/api-keys/:id/usage", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		items, err := service.Usage(c.Request.Context(), UserID(c), c.Param("id"))
		if err == nil {
			err = projectUserModelRows(c.Request.Context(), catalog, items, func(row *apikey.ModelUsage) (*string, *string) {
				return &row.PublicModelID, nil
			})
		}
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": items})
	})
	user.GET("/api-keys/:id/secret", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if !requiredID(c, c.Param("id")) {
			return
		}
		secret, err := service.Reveal(c.Request.Context(), UserID(c), c.Param("id"))
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, gin.H{"secret": secret})
	})
	user.GET("/api-keys/:id/models", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		config, err := service.AllowedModels(c.Request.Context(), UserID(c), c.Param("id"))
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, config)
	})
	user.PATCH("/api-keys/:id/models", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		var req struct {
			IDs         keyModelSelection `json:"allowed_offering_ids"`
			PointsLimit *string           `json:"points_limit"`
		}
		if !body(c, &req) {
			return
		}
		if err := service.UpdateConfiguration(c.Request.Context(), UserID(c), c.Param("id"), req.IDs, req.PointsLimit); err != nil {
			if errors.Is(err, apikey.ErrInactive) {
				authError(c, 409, "KEY_INACTIVE", "该 API Key 不可修改")
				return
			}
			if errors.Is(err, apikey.ErrLimitBelowUsage) {
				authError(c, 422, "KEY_LIMIT_BELOW_USAGE", "积分限额不能低于已消耗和预占积分之和")
				return
			}
			keyCreateError(c, err)
			return
		}
		c.Status(204)
	})
	user.GET("/api-keys/:id/jobs", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		limit, _, ok := pagination(c)
		if !ok {
			return
		}
		page, err := service.JobSummaries(c.Request.Context(), UserID(c), c.Param("id"), c.Query("cursor"), limit)
		if err == nil {
			err = projectUserModelRows(c.Request.Context(), catalog, page.Items, func(row *apikey.JobSummary) (*string, *string) {
				return &row.PublicModelID, nil
			})
		}
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(200, page)
	})
}

func keyCreateError(c *gin.Context, err error) {
	var inputError apikey.CreateInputError
	switch {
	case errors.As(err, &inputError):
		authError(c, 422, "INVALID_INPUT", inputError.Error())
	case errors.Is(err, apikey.ErrOptionalLimitUnavailable):
		authError(c, 503, "KEY_LIMIT_UPGRADE_REQUIRED", "服务端尚未启用不限额创建；请升级服务端并应用数据库迁移 26，或暂时填写积分上限")
	default:
		businessError(c, err)
	}
}
