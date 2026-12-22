package payments

import (
	"errors"
	"testing"

	"ai-drama-studio-server/internal/payments/storage"
	"ai-drama-studio-server/internal/payments/wechat"
)

func TestPaymentEvidenceMismatchDoesNotTouchStorage(t *testing.T) {
	s := New(nil, nil, "appid", "merchant")
	o := storage.Order{MerchantOrderNo: "order", PriceFen: 100}
	good := wechat.Transaction{AppID: "appid", MerchantID: "merchant", OutTradeNo: "order", TradeType: "NATIVE", TradeState: "SUCCESS", Amount: wechat.Amount{Currency: "CNY", Total: 100}}
	for _, alter := range []func(*wechat.Transaction){
		func(t *wechat.Transaction) { t.AppID = "other" }, func(t *wechat.Transaction) { t.MerchantID = "other" },
		func(t *wechat.Transaction) { t.OutTradeNo = "other" }, func(t *wechat.Transaction) { t.TradeType = "JSAPI" },
		func(t *wechat.Transaction) { t.Amount.Total = 101 }, func(t *wechat.Transaction) { t.Amount.Currency = "USD" },
	} {
		changed := good
		alter(&changed)
		if _, err := s.applyOrderEvidence(t.Context(), o, changed); !errors.Is(err, ErrReceipt) {
			t.Fatalf("payment mismatch: %v", err)
		}
	}
}

func TestUnsigned404CanOnlyTriggerSameReferenceRetry(t *testing.T) {
	er := &wechat.APIError{StatusCode: 404}
	if !providerNotFound(er, "ORDER_NOT_EXIST") || providerCode(er, "ORDER_NOT_EXIST") {
		t.Fatal("unsigned provider error acted as authoritative evidence")
	}
}
