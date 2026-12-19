package httpapi

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

func browserAuthPath(domain auth.Domain) string {
	if domain == auth.Operator {
		return "/admin/auth/browser"
	}
	return "/auth/browser"
}

// Cookies may be sent by the browser automatically, unlike the native client.
// Require an exact same origin and a non-simple header on every cookie action.
// Production reverse proxies must preserve the original Host.
func requireBrowserSessionOrigin(c *gin.Context) {
	if !browserSessionOriginAllowed(c.Request) {
		authError(c, http.StatusForbidden, "BROWSER_ORIGIN_REQUIRED", "浏览器会话仅支持 HTTPS 同源访问")
		c.Abort()
		return
	}
	c.Next()
}

func browserSessionOriginAllowed(r *http.Request) bool {
	if r.Header.Get("X-Drama-Browser-Session") != "1" {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || origin.Host == "" || !strings.EqualFold(origin.Host, r.Host) {
		return false
	}
	return origin.Scheme == "https" || (origin.Scheme == "http" && !browserCookieSecure(r))
}

func browserCookieSecure(r *http.Request) bool {
	if r.TLS != nil || strings.HasPrefix(r.Header.Get("Origin"), "https://") {
		return true
	}
	// No forwarded headers can downgrade a production cookie. Plain HTTP is
	// accepted only for loopback Vite or API development.
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	if strings.EqualFold(host, "localhost") {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip == nil || !ip.IsLoopback()
}

func browserCookieName(domain auth.Domain) string {
	if domain == auth.Operator {
		return "drama_operator_refresh"
	}
	return "drama_user_refresh"
}

func writeBrowserCookie(c *gin.Context, domain auth.Domain, token string) {
	cookie := &http.Cookie{Name: browserCookieName(domain), Value: token, Path: "/api/v1" + browserAuthPath(domain) + "/",
		HttpOnly: true, Secure: browserCookieSecure(c.Request), SameSite: http.SameSiteStrictMode}
	if token == "" {
		cookie.MaxAge, cookie.Expires = -1, time.Unix(1, 0).UTC()
	} else {
		cookie.MaxAge, cookie.Expires = int(auth.RefreshIdleWindow.Seconds()), time.Now().Add(auth.RefreshIdleWindow).UTC()
	}
	http.SetCookie(c.Writer, cookie)
}

func writeBrowserSession(c *gin.Context, domain auth.Domain, tokens auth.Tokens) {
	writeBrowserCookie(c, domain, tokens.RefreshToken)
	c.JSON(http.StatusOK, gin.H{"access_token": tokens.AccessToken, "expires_in": tokens.ExpiresIn,
		"browser_session": tokens.BrowserSession})
}

func browserRefresh(s *auth.Service, domain auth.Domain) gin.HandlerFunc {
	return func(c *gin.Context) {
		cookie, err := c.Request.Cookie(browserCookieName(domain))
		if err != nil {
			routeError(c, auth.ErrUnauthorized)
			return
		}
		if !s.Available() {
			authError(c, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "服务暂时不可用")
			return
		}
		tokens, err := s.RefreshWeb(c.Request.Context(), domain, cookie.Value, c.GetHeader("X-Drama-Session-Id"))
		if err != nil {
			switch {
			case errors.Is(err, auth.ErrUnauthorized):
				writeBrowserCookie(c, domain, "")
			case errors.Is(err, auth.ErrSessionChanged):
				authError(c, http.StatusConflict, "BROWSER_SESSION_CHANGED", "此浏览器已切换登录会话，请重新打开页面")
				return
			}
			routeError(c, err)
			return
		}
		writeBrowserSession(c, domain, tokens)
	}
}

func browserLogout(s *auth.Service, domain auth.Domain) gin.HandlerFunc {
	return func(c *gin.Context) {
		if cookie, err := c.Request.Cookie(browserCookieName(domain)); err == nil {
			if !s.Available() {
				authError(c, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "服务暂时不可用")
				return
			}
			p, err := s.LogoutWeb(c.Request.Context(), domain, cookie.Value, c.GetHeader("X-Drama-Session-Id"))
			switch {
			case err == nil:
				c.Set(principalKey, p)
			case errors.Is(err, auth.ErrSessionChanged):
				authError(c, http.StatusConflict, "BROWSER_SESSION_CHANGED", "此浏览器已切换登录会话")
				return
			case !errors.Is(err, auth.ErrUnauthorized):
				routeError(c, err)
				return
			}
		}
		writeBrowserCookie(c, domain, "")
		c.Status(http.StatusNoContent)
	}
}
