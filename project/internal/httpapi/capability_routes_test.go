package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCapabilityCatalogIsStaticAndExposesNoPrivateModelData(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterCapabilityRoutes(router)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/capabilities", nil))
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("capability route: %d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Items []struct{ ID, InputType, Description string } `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || len(payload.Items) != 4 {
		t.Fatalf("capability schema: %+v %v", payload, err)
	}
	for _, forbidden := range []string{"markdown", "skill", "price", "credential", "upstream_model_id", "model_id", "offering_id"} {
		if strings.Contains(strings.ToLower(rec.Body.String()), forbidden) {
			t.Fatalf("private/review data leaked into capability catalog: %s", forbidden)
		}
	}
}
