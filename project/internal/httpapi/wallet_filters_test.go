package httpapi

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestWalletConsumptionFilterQuery(t *testing.T) {
	const key = "00000000-0000-4000-8000-000000000001"
	const offering = "00000000-0000-4000-8000-000000000002"
	ctx := func(query string) (*gin.Context, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/wallet/consumption"+query, nil)
		return c, w
	}
	c, _ := ctx("?type=image&api_key_id=" + key + "&offering_id=" + offering + "&from=2026-01-02T00:00:00Z&to=2026-01-03T00:00:00Z")
	filter, ok := walletConsumptionFilter(c)
	if !ok || filter.Category != "image" || filter.APIKeyID != key || filter.OfferingID != offering ||
		filter.From == nil || !filter.From.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)) ||
		filter.To == nil || !filter.To.Equal(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("filter = %+v, valid = %v", filter, ok)
	}
	for _, query := range []string{"", "?api_key_id=" + key, "?offering_id=" + offering} {
		c, _ := ctx(query)
		if _, ok := walletConsumptionFilter(c); !ok {
			t.Errorf("optional query rejected: %q", query)
		}
	}
	for _, query := range []string{
		"?api_key_id=", "?offering_id=", "?api_key_id=secret-like-value", "?offering_id=public-model-name",
		"?api_key_id=" + key + "&api_key_id=" + key,
		"?offering_id=" + offering + "&offering_id=" + offering,
		"?from=wrong-date", "?to=2026-01-03T00:00:00Z&to=2026-01-03T00:00:00Z",
	} {
		c, w := ctx(query)
		if _, ok := walletConsumptionFilter(c); ok || w.Code != 422 {
			t.Errorf("query %q: valid = %v, status = %d", query, ok, w.Code)
		}
	}
}
