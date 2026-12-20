package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

func TestBrowserSessionOriginRequiresSameOriginAndCustomHeader(t *testing.T) {
	for _, tt := range []struct {
		name, target, origin, site, header string
		ok                                 bool
	}{
		{"TLS proxy", "http://app.example.test", "https://app.example.test", "same-origin", "1", true},
		{"direct TLS", "https://app.example.test", "https://app.example.test", "same-origin", "1", true},
		{"loopback dev", "http://127.0.0.1:5173", "http://127.0.0.1:5173", "same-origin", "1", true},
		{"public HTTP preview", "http://app.example.test", "http://app.example.test", "same-origin", "1", true},
		{"HTTP origin over TLS", "https://app.example.test", "http://app.example.test", "same-origin", "1", false},
		{"forwarded host is not origin", "http://app.example.test", "https://other.example.test", "same-origin", "1", false},
		{"cross origin fetch site", "http://app.example.test", "http://app.example.test", "same-site", "1", false},
		{"missing header", "http://app.example.test", "http://app.example.test", "same-origin", "", false},
		{"incorrect header", "http://app.example.test", "http://app.example.test", "same-origin", "2", false},
		{"missing origin", "http://app.example.test", "", "same-origin", "1", false},
		{"non-default port", "http://app.example.test", "http://app.example.test:8443", "same-origin", "1", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tt.target+"/api/v1/auth/browser/refresh", nil)
			r.Header.Set("Origin", tt.origin)
			r.Header.Set("Sec-Fetch-Site", tt.site)
			r.Header.Set("X-Drama-Browser-Session", tt.header)
			r.Header.Set("X-Forwarded-Host", "other.example.test")
			r.Header.Set("X-Forwarded-Proto", "http")
			if got := browserSessionOriginAllowed(r); got != tt.ok {
				t.Fatalf("allowed = %v, want %v", got, tt.ok)
			}
		})
	}
}

func TestBrowserSessionCookieIsPersistentScopedAndNotReturnedInJSON(t *testing.T) {
	for _, scope := range []struct {
		domain     auth.Domain
		name, path string
	}{
		{auth.User, "drama_user_refresh", "/api/v1/auth/browser/"},
		{auth.Operator, "drama_operator_refresh", "/api/v1/admin/auth/browser/"},
	} {
		for _, transport := range []struct {
			name, target, origin, forwardedProto string
			secure                               bool
		}{
			{"public HTTP preview", "http://app.example.test", "http://app.example.test", "https", false},
			{"direct TLS cookie writer without Origin", "https://app.example.test", "", "http", true},
			{"TLS proxy", "http://app.example.test", "https://app.example.test", "http", true},
		} {
			t.Run(string(scope.domain)+"/"+transport.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, transport.target+scope.path+"login", nil)
				c.Request.Header.Set("Origin", transport.origin)
				c.Request.Header.Set("X-Forwarded-Proto", transport.forwardedProto)
				writeBrowserSession(c, scope.domain, auth.Tokens{AccessToken: "access", RefreshToken: "not-in-json", BrowserSession: "family", ExpiresIn: 900})
				cookies := w.Result().Cookies()
				if len(cookies) != 1 {
					t.Fatalf("cookies = %v", cookies)
				}
				k := cookies[0]
				if k.Name != scope.name || k.Path != scope.path || k.Domain != "" || k.Value != "not-in-json" || k.Secure != transport.secure || !k.HttpOnly || k.SameSite != http.SameSiteStrictMode || k.MaxAge != 2592000 || k.Expires.IsZero() {
					t.Fatalf("incorrect persistent cookie attributes (want Secure=%v): %+v", transport.secure, k)
				}
				if payload := w.Body.String(); strings.Contains(payload, "not-in-json") || strings.Contains(payload, "refresh_token") || !strings.Contains(payload, `"browser_session":"family"`) {
					t.Fatalf("invalid browser auth payload: %s", payload)
				}
			})
		}
	}
}

func TestBrowserLogoutClearsCookieAndRejectsCrossOrigin(t *testing.T) {
	router := gin.New()
	RegisterAuthRoutes(router, nil)
	for _, origin := range []string{"https://app.example.test", "https://other.example.test"} {
		req := httptest.NewRequest(http.MethodPost, "https://app.example.test/api/v1/auth/browser/logout", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("X-Drama-Browser-Session", "1")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		cookies := w.Result().Cookies()
		if strings.Contains(origin, "other") {
			if w.Code != http.StatusForbidden || len(cookies) != 0 {
				t.Fatalf("cross origin: %d, %v", w.Code, cookies)
			}
		} else if w.Code != http.StatusNoContent || len(cookies) != 1 || cookies[0].MaxAge >= 0 || cookies[0].Path != "/api/v1/auth/browser/" {
			t.Fatalf("logout did not clear cookie: %d, %v", w.Code, cookies)
		}
	}
}
