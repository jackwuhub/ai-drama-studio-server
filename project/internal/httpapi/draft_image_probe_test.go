package httpapi

import (
	"math/big"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

func TestDraftProbeRequiresOperatorAndExplicitEnablement(t *testing.T) {
	const offering = "00000000-0000-4000-8000-000000000001"
	const version = "00000000-0000-4000-8000-000000000002"
	for _, protected := range []bool{false, true} {
		router := gin.New()
		group := router.Group("/operator/reviews")
		if protected {
			group.Use(RequireOperator(&auth.Service{}))
		}
		registerDraftImageProbe(group, models.ReviewPreflightStore{}, nil)
		path := "/operator/reviews/offerings/" + offering + "/draft-probe"
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"price_version_id":"`+version+`","confirm":true}`))
		req.Header.Set("Idempotency-Key", "one-known-attempt-key")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if protected && rec.Code != 401 || !protected && (rec.Code != 503 || !strings.Contains(rec.Body.String(), "DRAFT_PROBE_DISABLED")) {
			t.Fatalf("protected=%t: status=%d body=%s", protected, rec.Code, rec.Body.String())
		}
	}
}

func TestDraftProbeEvidenceRequiresExactChargeAndNoRefund(t *testing.T) {
	expected := big.NewRat(7, 1000)
	baseline := aicosttest.UsageSummary{QuotaPerUSD: big.NewInt(500000), USD: expected, ConsumeUSD: expected, RefundUSD: big.NewRat(0, 1)}
	for _, tc := range []struct {
		name   string
		change func(*aicosttest.UsageSummary)
		ok     bool
	}{
		{"exact", func(*aicosttest.UsageSummary) {}, true},
		{"missing", func(u *aicosttest.UsageSummary) { u.USD = nil }, false},
		{"different group price", func(u *aicosttest.UsageSummary) { u.ConsumeUSD = big.NewRat(1, 5) }, false},
		{"unexpected refund", func(u *aicosttest.UsageSummary) { u.RefundUSD = big.NewRat(1, 1000) }, false},
		{"different quota", func(u *aicosttest.UsageSummary) { u.QuotaPerUSD = big.NewInt(1000000) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := baseline
			tc.change(&got)
			if matchesDraftProbeUsage(got, expected, 500000) != tc.ok {
				t.Fatal("wrong reconciliation verdict")
			}
		})
	}
}
