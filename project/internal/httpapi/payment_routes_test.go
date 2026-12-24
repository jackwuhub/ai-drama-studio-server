package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/payments"
	"ai-drama-studio-server/internal/payments/storage"
	"github.com/gin-gonic/gin"
)

func TestPaymentRoutesDisabledAndRequireCorrectAuthentication(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		r := gin.New()
		var service *payments.Service
		if enabled {
			service = payments.New(nil, nil, "", "")
		}
		registerPaymentRoutes(r, &auth.Service{}, service, nil)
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

func TestPaymentHistoryWithoutProvider(t *testing.T) {
	r := gin.New()
	registerPaymentRoutes(r, &auth.Service{}, nil, storage.New(nil))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/payments/status", nil))
	var status struct {
		Enabled          bool `json:"enabled"`
		HistoryAvailable bool `json:"history_available"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || status.Enabled || !status.HistoryAvailable {
		t.Fatalf("unexpected status: %s (%v)", w.Body, err)
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/api/v1/admin/payment-orders", 401},
		{"GET", "/api/v1/admin/payment-orders/id", 401},
		{"POST", "/api/v1/admin/payment-orders/id/refunds", 404},
		{"POST", "/api/v1/me/payment-orders", 404},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.want {
			t.Errorf("%s %s: got %d want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}
