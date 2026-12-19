package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

func TestOperatorKeySecretRequiresExplicitAuthorization(t *testing.T) {
	const allowed = "00000000-0000-0000-0000-000000000001"
	const other = "00000000-0000-0000-0000-000000000002"
	const path = "/users/" + other + "/api-keys/" + allowed + "/secret"
	for _, tc := range []struct {
		id     string
		domain auth.Domain
		want   int
	}{
		{other, auth.Operator, 403}, {allowed, auth.User, 403}, {allowed, auth.Operator, 404},
	} {
		t.Setenv("APP_KEY_RECOVERY_OPERATOR_IDS", allowed)
		r := gin.New()
		group := r.Group("", func(c *gin.Context) { c.Set(principalKey, auth.Principal{ID: tc.id, Domain: tc.domain}) })
		registerOperatorAPIKeyRoutes(group, &apikey.Service{}, &auth.Service{})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), `"secret"`) {
			t.Fatalf("disclosure gate: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestKeyCreateErrorsDistinguishInvalidFieldsFromMissingMigration(t *testing.T) {
	for _, tc := range []struct {
		err     error
		status  int
		code    string
		message string
	}{
		{apikey.CreateInputError("请选择 1 至 100 个可用模型"), 422, "INVALID_INPUT", "请选择 1 至 100 个可用模型"},
		{apikey.ErrOptionalLimitUnavailable, 503, "KEY_LIMIT_UPGRADE_REQUIRED", "数据库迁移 26"},
		{apikey.ErrModel, 422, "MODEL_UNAVAILABLE", "模型不可用"},
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		keyCreateError(c, tc.err)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) || !strings.Contains(rec.Body.String(), tc.message) {
			t.Errorf("keyCreateError(%v) = %d %s", tc.err, rec.Code, rec.Body.String())
		}
	}
}
