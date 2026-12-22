package wechat

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	merchantID    = "1900000100"
	appID         = "wxtest123456789012"
	publicID      = "PUB_KEY_ID_9876543210"
	tradeID       = "order|_123456"
	refundID      = "refund|_123456"
	txFixture     = `{"appid":"` + appID + `","mchid":"` + merchantID + `","out_trade_no":"` + tradeID + `","transaction_id":"200000001","trade_type":"NATIVE","trade_state":"SUCCESS","success_time":"2026-01-02T00:00:00Z","amount":{"total":1234,"currency":"CNY","payer_total":1200}}`
	refundFixture = `{"out_trade_no":"` + tradeID + `","out_refund_no":"` + refundID + `","transaction_id":"200000001","refund_id":"500000001","status":"PROCESSING","amount":{"total":1234,"refund":234,"currency":"CNY"}}`
)

var (
	testClock                = time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	loadKeys                 sync.Once
	merchantKey, providerKey *rsa.PrivateKey
	keyLoadError             error
)

func configFixture(t *testing.T) Config {
	t.Helper()
	loadKeys.Do(func() {
		merchantKey, keyLoadError = rsa.GenerateKey(rand.Reader, 2048)
		if keyLoadError == nil {
			providerKey, keyLoadError = rsa.GenerateKey(rand.Reader, 2048)
		}
	})
	if keyLoadError != nil {
		t.Fatal(keyLoadError)
	}
	merchantDER, err := x509.MarshalPKCS8PrivateKey(merchantKey)
	if err != nil {
		t.Fatal(err)
	}
	providerDER, err := x509.MarshalPKIXPublicKey(&providerKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return Config{
		AppID: appID, MerchantID: merchantID, MerchantSerial: "ABCDEF",
		MerchantPrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: merchantDER})),
		APIv3Key:              "01234567890123456789012345678901",
		PayNotifyURL:          "https://example.invalid/notify/pay", RefundNotifyURL: "https://example.invalid/notify/refund",
		PlatformKeys: map[string]string{publicID: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: providerDER}))},
	}
}

func testClient(t *testing.T, cfg Config) *Client {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return testClock }
	return c
}

func signedHeaders(t *testing.T, body []byte, when time.Time, serial string) http.Header {
	t.Helper()
	stamp := strconv.FormatInt(when.Unix(), 10)
	nonce := "synthetic-signing-nonce"
	hash := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s\n", stamp, nonce, body))
	sig, err := rsa.SignPKCS1v15(rand.Reader, providerKey, crypto.SHA256, hash[:])
	if err != nil {
		t.Error(err)
	}
	h := make(http.Header)
	h.Set("Wechatpay-Timestamp", stamp)
	h.Set("Wechatpay-Nonce", nonce)
	h.Set("Wechatpay-Signature", base64.StdEncoding.EncodeToString(sig))
	h.Set("Wechatpay-Serial", serial)
	h.Set("Wechatpay-Signature-Type", "WECHATPAY2-SHA256-RSA2048")
	return h
}

func verifyMerchantRequest(t *testing.T, r *http.Request, body []byte) string {
	t.Helper()
	scheme, attrs, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || scheme != "WECHATPAY2-SHA256-RSA2048" {
		t.Error("wrong authorization scheme")
	}
	params := make(map[string]string)
	for pair := range strings.SplitSeq(attrs, ",") {
		key, value, _ := strings.Cut(pair, "=")
		params[key] = strings.Trim(value, `"`)
	}
	if params["mchid"] != merchantID || params["serial_no"] != "ABCDEF" || params["timestamp"] != strconv.FormatInt(testClock.Unix(), 10) ||
		r.Header.Get("Wechatpay-Serial") != publicID || r.Header.Get("Accept") != "application/json" {
		t.Error("wrong merchant identity, timestamp, or provider serial")
	}
	sig, err := base64.StdEncoding.DecodeString(params["signature"])
	if err != nil {
		t.Error("merchant signature is not base64")
	}
	hash := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s\n%s\n%s\n", r.Method, r.RequestURI, params["timestamp"], params["nonce_str"], body))
	if rsa.VerifyPKCS1v15(&merchantKey.PublicKey, crypto.SHA256, hash[:], sig) != nil {
		t.Error("merchant signature did not match exact method, request URI and raw body")
	}
	return params["nonce_str"]
}

func TestNativeAndRefundOperations(t *testing.T) {
	cfg := configFixture(t)
	seen := make(chan string, 6)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		select {
		case seen <- verifyMerchantRequest(t, r, body):
		default:
			t.Error("unexpected repeated request")
		}
		var fields struct {
			AppID      string `json:"appid"`
			MerchantID string `json:"mchid"`
			TradeNo    string `json:"out_trade_no"`
			RefundNo   string `json:"out_refund_no"`
			Notify     string `json:"notify_url"`
			Expiry     string `json:"time_expire"`
			Amount     Amount `json:"amount"`
		}
		if r.Method == http.MethodPost && (json.Unmarshal(body, &fields) != nil || r.Header.Get("Content-Type") != "application/json") {
			t.Error("invalid POST JSON")
		}
		var status = http.StatusOK
		var response string
		switch r.Method + " " + r.RequestURI {
		case "POST /v3/pay/transactions/native":
			if fields.AppID != appID || fields.MerchantID != merchantID || fields.TradeNo != tradeID || fields.Notify != cfg.PayNotifyURL ||
				fields.Expiry != testClock.Add(15*time.Minute).Format(time.RFC3339) || fields.Amount != (Amount{Total: 1234, Currency: "CNY"}) {
				t.Error("unexpected Native payload")
			}
			response = `{"code_url":"weixin://wxpay/bizpayurl/up?pr=synthetic&groupid=00"}`
		case "GET /v3/pay/transactions/out-trade-no/order%7C_123456?mchid=" + merchantID:
			response = txFixture
		case "GET /v3/pay/transactions/out-trade-no/unpaid123?mchid=" + merchantID:
			response = `{"appid":"` + appID + `","mchid":"` + merchantID + `","out_trade_no":"unpaid123","trade_state":"NOTPAY"}`
		case "POST /v3/pay/transactions/out-trade-no/order%7C_123456/close":
			if fields.MerchantID != merchantID {
				t.Error("unexpected close payload")
			}
			status = http.StatusNoContent
		case "POST /v3/refund/domestic/refunds":
			if fields.TradeNo != tradeID || fields.RefundNo != refundID || fields.Notify != cfg.RefundNotifyURL ||
				fields.Amount != (Amount{Total: 1234, Refund: 234, Currency: "CNY"}) {
				t.Error("unexpected refund payload")
			}
			response = refundFixture
		case "GET /v3/refund/domestic/refunds/refund%7C_123456":
			response = refundFixture
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.RequestURI)
		}
		for k, v := range signedHeaders(t, []byte(response), testClock, publicID) {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		if response != "" {
			_, _ = io.WriteString(w, response)
		}
	}))
	defer srv.Close()
	cfg.BaseURL, cfg.HTTPClient = srv.URL, srv.Client()
	c := testClient(t, cfg)
	ctx := context.Background()
	if got, err := c.CreateNative(ctx, NativeRequest{OutTradeNo: tradeID, Description: "合成商品", Total: 1234, ExpiresAt: testClock.Add(15 * time.Minute)}); err != nil || got.CodeURL == "" {
		t.Fatalf("Native create: %v %v", got, err)
	}
	if tx, err := c.QueryNative(ctx, tradeID); err != nil || tx.TransactionID != "200000001" || tx.Amount.Total != 1234 {
		t.Fatalf("Native query: %v %v", tx, err)
	}
	if tx, err := c.QueryNative(ctx, "unpaid123"); err != nil || tx.TradeState != "NOTPAY" {
		t.Fatalf("unpaid Native query: %v %v", tx, err)
	}
	if err := c.CloseNative(ctx, tradeID); err != nil {
		t.Fatal(err)
	}
	if refund, err := c.CreateRefund(ctx, RefundRequest{OutTradeNo: tradeID, OutRefundNo: refundID, Total: 1234, Refund: 234}); err != nil || refund.Status != "PROCESSING" || refund.MerchantID != merchantID {
		t.Fatalf("refund create: %v %v", refund, err)
	}
	if refund, err := c.QueryRefund(ctx, refundID); err != nil || refund.RefundID != "500000001" {
		t.Fatalf("refund query: %v %v", refund, err)
	}
	if len(seen) != 6 {
		t.Fatal("expected six requests")
	}
	close(seen)
	nonces := make(map[string]bool)
	for nonce := range seen {
		if len(nonce) != 32 || nonces[nonce] {
			t.Fatal("missing or reused request nonce")
		}
		nonces[nonce] = true
	}
}

func TestResponseAuthenticationAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name             string
		status           int
		body             string
		sign             bool
		wantCode         string
		wantSignatureErr bool
	}{
		{"unsigned success", 200, txFixture, false, "", true},
		{"signed order not found", 404, `{"code":"ORDER_NOT_EXIST","message":"do not expose"}`, true, "ORDER_NOT_EXIST", false},
		{"unsigned order not found", 404, `{"code":"ORDER_NOT_EXIST"}`, false, "", false},
		{"signed mismatched order", 200, strings.Replace(txFixture, tradeID, "other-order", 1), true, "", false},
		{"signed mismatched merchant", 200, strings.Replace(txFixture, merchantID, "123456", 1), true, "", false},
		{"signed oversized response", 200, strings.Repeat(" ", maxResponseBytes+1), true, "", false},
		{"redirect not followed", 307, "", false, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := configFixture(t)
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/unexpected" {
					t.Error("followed redirect")
					return
				}
				if tc.status == 307 {
					w.Header().Set("Location", "/unexpected")
				}
				if tc.sign {
					for k, v := range signedHeaders(t, []byte(tc.body), testClock, publicID) {
						w.Header()[k] = v
					}
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			cfg.BaseURL, cfg.HTTPClient = srv.URL, srv.Client()
			c := testClient(t, cfg)
			out, err := c.QueryNative(context.Background(), tradeID)
			if err == nil || out != (Transaction{}) || strings.Contains(err.Error(), "do not expose") {
				t.Fatalf("accepted invalid result or leaked body: %v %v", out, err)
			}
			if errors.Is(err, ErrSignature) != tc.wantSignatureErr {
				t.Fatalf("unexpected signature result: %v", err)
			}
			if tc.status >= 300 {
				var apiErr *APIError
				if !errors.As(err, &apiErr) || apiErr.Code != tc.wantCode || apiErr.StatusCode != tc.status {
					t.Fatalf("unexpected API error: %v", err)
				}
			}
		})
	}
}

func TestConfigTrust(t *testing.T) {
	cfg := configFixture(t)
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
	}{
		{"missing trust", func(c *Config) { c.PlatformKeys = nil }},
		{"bad secret length", func(c *Config) { c.APIv3Key = "secret" }},
		{"bad private PEM", func(c *Config) { c.MerchantPrivateKeyPEM = "secret" }},
		{"authorization injection", func(c *Config) { c.MerchantSerial = "x\r\n" }},
		{"arbitrary host", func(c *Config) { c.BaseURL = "https://example.invalid" }},
		{"cleartext loopback", func(c *Config) { c.BaseURL = "http://127.0.0.1:23456" }},
		{"url query", func(c *Config) { c.PayNotifyURL += "?debug=yes" }},
		{"untrusted preferred key", func(c *Config) { c.PlatformSerial = "PUB_KEY_ID_999" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := cfg
			tc.mutate(&bad)
			if _, err := New(bad); err == nil || strings.Contains(err.Error(), `"secret"`) {
				t.Fatalf("invalid configuration accepted or secret exposed: %v", err)
			}
		})
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(0xABCD), NotBefore: testClock.Add(-time.Hour), NotAfter: testClock.Add(10 * time.Minute), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &providerKey.PublicKey, providerKey)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	cfg.PlatformKeys["abcd"] = certPEM
	c := testClient(t, cfg)
	body := []byte(`{}`)
	for _, serial := range []string{"ABCD", publicID} {
		if err := c.verifySignature(signedHeaders(t, body, testClock, serial), body); err != nil {
			t.Fatalf("rotating platform key %q was not accepted: %v", serial, err)
		}
	}
	c.now = func() time.Time { return testClock.Add(11 * time.Minute) }
	if err := c.verifySignature(signedHeaders(t, body, c.now(), "ABCD"), body); !errors.Is(err, ErrSignature) {
		t.Fatalf("expired platform certificate accepted: %v", err)
	}
	cfg.PlatformKeys["DCBA"] = certPEM
	if _, err := New(cfg); err == nil {
		t.Fatal("certificate accepted under the wrong serial")
	}
}
