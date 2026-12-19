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
		name, host, origin, site, header string
		ok                               bool
	}{
		{"production proxy", "app.example.test", "https://app.example.test", "same-origin", "1", true},
		{"loopback dev", "127.0.0.1:5173", "http://127.0.0.1:5173", "same-origin", "1", true},
		{"plain production", "app.example.test", "http://app.example.test", "same-origin", "1", false},
		{"cross origin", "app.example.test", "https://other.example.test", "same-site", "1", false},
		{"missing header", "app.example.test", "https://app.example.test", "same-origin", "", false},
		{"missing origin", "app.example.test", "", "same-origin", "1", false},
		{"non-default port", "app.example.test", "https://app.example.test:8443", "same-site", "1", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/browser/refresh", nil)
			r.Host = tt.host
			r.Header.Set("Origin", tt.origin)
			r.Header.Set("Sec-Fetch-Site", tt.site)
			r.Header.Set("X-Drama-Browser-Session", tt.header)
			if got := browserSessionOriginAllowed(r); got != tt.ok {
				t.Fatalf("allowed = %v, want %v", got, tt.ok)
			}
		})
	}
}

func TestBrowserSessionCookieIsPersistentScopedAndNotReturnedInJSON(t *testing.T) {
	for _, domain := range []auth.Domain{auth.User, auth.Operator} {
		t.Run(string(domain), func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://app.example.test"+browserAuthPath(domain)+"/login", nil)
			writeBrowserSession(c, domain, auth.Tokens{AccessToken: "access", RefreshToken: "not-in-json", BrowserSession: "family", ExpiresIn: 900})
			cookies := w.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatalf("cookies = %v", cookies)
			}
			k := cookies[0]
			if k.Name != browserCookieName(domain) || k.Path != "/api/v1"+browserAuthPath(domain)+"/" || k.Domain != "" || k.Value != "not-in-json" || !k.Secure || !k.HttpOnly || k.SameSite != http.SameSiteStrictMode || k.MaxAge != 2592000 || k.Expires.IsZero() {
				t.Fatalf("incorrect persistent cookie attributes: %+v", k)
			}
			if payload := w.Body.String(); strings.Contains(payload, "not-in-json") || strings.Contains(payload, "refresh_token") || !strings.Contains(payload, `"browser_session":"family"`) {
				t.Fatalf("invalid browser auth payload: %s", payload)
			}
		})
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
