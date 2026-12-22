package httpapi

import (
	"net/http/httptest"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/payments"
	"github.com/gin-gonic/gin"
)

func TestPaymentRoutesDisabledAndRequireCorrectAuthentication(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		r := gin.New()
		var service *payments.Service
		if enabled {
			service = payments.New(nil, nil, "", "")
		}
		registerPaymentRoutes(r, &auth.Service{}, service)
		for _, tt := range []struct{ method, path string }{
			{"GET", "/api/v1/me/recharge-packages"}, {"POST", "/api/v1/me/payment-orders"},
			{"GET", "/api/v1/admin/payment-packages"}, {"POST", "/api/v1/admin/payment-orders/untrusted/refunds"},
			{"DELETE", "/api/v1/admin/payment-packages/00000000-0000-0000-0000-000000000001"},
		} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
			want := 404
			if enabled {
				want = 401
			}
			if w.Code != want {
				t.Fatalf("%s %s enabled=%v: got %d want %d", tt.method, tt.path, enabled, w.Code, want)
			}
		}
	}
}
