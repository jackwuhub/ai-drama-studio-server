package httpapi

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

const principalKey = "identity.principal"

// UserID and OperatorID expose a verified session identity, never a client-supplied ID.
func UserID(c *gin.Context) string {
	if p, ok := principal(c); ok && p.Domain == auth.User {
		return p.ID
	}
	return ""
}
func OperatorID(c *gin.Context) string {
	if p, ok := principal(c); ok && p.Domain == auth.Operator {
		return p.ID
	}
	return ""
}
func principal(c *gin.Context) (auth.Principal, bool) {
	v, ok := c.Get(principalKey)
	if !ok {
		return auth.Principal{}, false
	}
	p, ok := v.(auth.Principal)
	return p, ok
}

func authError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}
func routeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		authError(c, 401, "UNAUTHORIZED", "身份验证失败")
	case errors.Is(err, auth.ErrInvalidInput), errors.Is(err, auth.ErrInvalidInvite):
		authError(c, 422, "INVALID_INPUT", "输入不符合要求")
	case errors.Is(err, auth.ErrConflict):
		authError(c, 409, "CONFLICT", "账号已存在")
	default:
		authError(c, 500, "INTERNAL_ERROR", "服务暂时不可用")
	}
}

func requireSession(s *auth.Service, domain auth.Domain) gin.HandlerFunc {
	return func(c *gin.Context) {
		value := c.GetHeader("Authorization")
		if !strings.HasPrefix(value, "Bearer ") || len(value) > 520 {
			c.Header("X-Drama-Session-Rejected", "1")
			authError(c, 401, "UNAUTHORIZED", "需要登录会话")
			c.Abort()
			return
		}
		p, err := s.Authenticate(c.Request.Context(), domain, strings.TrimPrefix(value, "Bearer "))
		if err != nil {
			c.Header("X-Drama-Session-Rejected", "1")
			authError(c, 401, "UNAUTHORIZED", "登录失效")
			c.Abort()
			return
		}
		c.Set(principalKey, p)
		c.Next()
	}
}
func RequireUser(s *auth.Service) gin.HandlerFunc     { return requireSession(s, auth.User) }
func RequireOperator(s *auth.Service) gin.HandlerFunc { return requireSession(s, auth.Operator) }

func RegisterAuthRoutes(router *gin.Engine, s *auth.Service) {
	if s == nil {
		s = &auth.Service{}
	}
	api := router.Group("/api/v1")
	api.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	limit := newAuthLimiter()
	api.POST("/auth/register", limit.middleware(), func(c *gin.Context) {
		var req struct {
			Account    string `json:"account"`
			Password   string `json:"password"`
			InviteCode string `json:"invite_code"`
		}
		if !body(c, &req) {
			return
		}
		i, err := s.Register(c.Request.Context(), req.Account, req.Password, req.InviteCode)
		if err != nil {
			routeError(c, err)
			return
		}
		c.Set(principalKey, auth.Principal{ID: i.ID, Domain: auth.User})
		c.Set(operationResource, i.ID)
		c.JSON(201, gin.H{"user": i})
	})
	login := func(domain auth.Domain, web bool) gin.HandlerFunc {
		return func(c *gin.Context) {
			var req struct {
				Account  string `json:"account"`
				Password string `json:"password"`
			}
			if !body(c, &req) {
				return
			}
			var tokens auth.Tokens
			var err error
			if web {
				if !s.Available() {
					authError(c, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "服务暂时不可用")
					return
				}
				tokens, err = s.LoginWeb(c.Request.Context(), domain, req.Account, req.Password)
			} else {
				tokens, err = s.Login(c.Request.Context(), domain, req.Account, req.Password)
			}
			if err != nil {
				routeError(c, err)
				return
			}
			identity := tokens.User
			if domain == auth.Operator {
				identity = tokens.Operator
			}
			if web {
				// Replacing a browser login must not leave the previous account's
				// access active in another tab of this browser.
				if cookie, err := c.Request.Cookie(browserCookieName(domain)); err == nil {
					if _, err := s.LogoutWeb(c.Request.Context(), domain, cookie.Value, ""); err != nil && !errors.Is(err, auth.ErrUnauthorized) {
						routeError(c, err)
						return
					}
				}
			}
			c.Set(principalKey, auth.Principal{ID: identity.ID, Domain: domain})
			c.Set(operationResource, identity.ID)
			if web {
				writeBrowserSession(c, domain, tokens)
				return
			}
			c.JSON(200, tokens)
		}
	}
	api.POST("/auth/login", limit.middleware(), login(auth.User, false))
	api.POST("/admin/auth/login", limit.middleware(), login(auth.Operator, false))
	refresh := func(domain auth.Domain) gin.HandlerFunc {
		return func(c *gin.Context) {
			var req struct {
				RefreshToken string `json:"refresh_token"`
			}
			if !body(c, &req) {
				return
			}
			tokens, err := s.Refresh(c.Request.Context(), domain, req.RefreshToken)
			if err != nil {
				routeError(c, err)
				return
			}
			c.JSON(200, tokens)
		}
	}
	api.POST("/auth/refresh", limit.middleware(), refresh(auth.User))
	api.POST("/admin/auth/refresh", limit.middleware(), refresh(auth.Operator))
	for _, domain := range []auth.Domain{auth.User, auth.Operator} {
		web := api.Group(browserAuthPath(domain), requireBrowserSessionOrigin, limit.middleware())
		web.POST("/login", login(domain, true))
		web.POST("/refresh", browserRefresh(s, domain))
		web.POST("/logout", browserLogout(s, domain))
	}
	user := api.Group("/")
	user.Use(RequireUser(s))
	user.GET("me", func(c *gin.Context) {
		p, _ := principal(c)
		i, err := s.Me(c.Request.Context(), p)
		if err != nil {
			routeError(c, err)
			return
		}
		c.JSON(200, i)
	})
	user.POST("auth/change-password", changePassword(s))
	user.POST("auth/logout", logout(s))
	admin := api.Group("/admin")
	admin.Use(RequireOperator(s))
	admin.GET("/me", func(c *gin.Context) {
		p, _ := principal(c)
		i, err := s.Me(c.Request.Context(), p)
		if err != nil {
			routeError(c, err)
			return
		}
		c.JSON(200, i)
	})
	admin.PATCH("/me", func(c *gin.Context) {
		var req struct {
			Account string `json:"account"`
		}
		if !body(c, &req) {
			return
		}
		p, _ := principal(c)
		if err := s.Rename(c.Request.Context(), p, req.Account); err != nil {
			routeError(c, err)
			return
		}
		i, err := s.Me(c.Request.Context(), p)
		if err != nil {
			routeError(c, err)
			return
		}
		c.JSON(200, i)
	})
	admin.POST("/me/change-password", changePassword(s))
	admin.POST("/auth/logout", logout(s))
	admin.GET("/operation-logs", operatorOperationList(s))
}

func body(c *gin.Context, dst any) bool {
	if c.Request.ContentLength > 4096 {
		authError(c, 413, "PAYLOAD_TOO_LARGE", "请求过大")
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if err := c.ShouldBindJSON(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			authError(c, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求过大")
			return false
		}
		authError(c, 400, "BAD_REQUEST", "无效 JSON 请求")
		return false
	}
	return true
}
func changePassword(s *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
		}
		if !body(c, &req) {
			return
		}
		p, _ := principal(c)
		if err := s.ChangePassword(c.Request.Context(), p, req.CurrentPassword, req.NewPassword); err != nil {
			routeError(c, err)
			return
		}
		c.Status(204)
	}
}
func logout(s *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			RefreshToken string `json:"refresh_token"`
		}
		if !body(c, &req) {
			return
		}
		p, _ := principal(c)
		if err := s.Logout(c.Request.Context(), p, req.RefreshToken); err != nil {
			routeError(c, err)
			return
		}
		c.Status(204)
	}
}

// Conservative process-local burst limiter; production multi-replica deployments must
// additionally enforce a shared or edge limit. Do not trust proxy-supplied XFF here.
type authLimiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newAuthLimiter() *authLimiter { return &authLimiter{hits: make(map[string][]time.Time)} }
func (l *authLimiter) middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Never derive a security limit from untrusted forwarded headers.
		ip, _, err := net.SplitHostPort(c.Request.RemoteAddr)
		if err != nil {
			ip = c.Request.RemoteAddr
		}
		// Native and browser login must share the credential-guessing budget.
		key := ip + ":" + strings.Replace(c.FullPath(), "/auth/browser/login", "/auth/login", 1)
		now := time.Now()
		l.mu.Lock()
		if len(l.hits) > 10000 {
			for k, v := range l.hits {
				if len(v) == 0 || now.Sub(v[len(v)-1]) > time.Minute {
					delete(l.hits, k)
				}
			}
			// Bound memory under a flood of unique source addresses.
			if len(l.hits) > 10000 {
				l.hits = make(map[string][]time.Time)
			}
		}
		prior := l.hits[key]
		fresh := prior[:0]
		for _, t := range prior {
			if now.Sub(t) < time.Minute {
				fresh = append(fresh, t)
			}
		}
		if len(fresh) >= 10 {
			l.hits[key] = fresh
			l.mu.Unlock()
			authError(c, 429, "RATE_LIMITED", "请求过于频繁")
			c.Abort()
			return
		}
		l.hits[key] = append(fresh, now)
		l.mu.Unlock()
		c.Next()
	}
}
