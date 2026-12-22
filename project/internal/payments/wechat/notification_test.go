package wechat

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

type testNotifyEnvelope struct {
	ID           string            `json:"id"`
	EventType    string            `json:"event_type"`
	ResourceType string            `json:"resource_type"`
	CreateTime   string            `json:"create_time"`
	Resource     map[string]string `json:"resource"`
}

func makeEnvelope(t *testing.T, key, event, resourceType, plaintext string) testNotifyEnvelope {
	t.Helper()
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	var entropy [6]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		t.Fatal(err)
	}
	nonce := hex.EncodeToString(entropy[:])
	aad := "test-AAD"
	ciphertext := aead.Seal(nil, []byte(nonce), []byte(plaintext), []byte(aad))
	return testNotifyEnvelope{
		ID: "event-123456", EventType: event, ResourceType: "encrypt-resource",
		// The event may be old even though the delivery has a fresh signature.
		CreateTime: testClock.Add(-6 * time.Hour).Format(time.RFC3339),
		Resource: map[string]string{
			"algorithm": "AEAD_AES_256_GCM", "original_type": resourceType, "nonce": nonce,
			"associated_data": aad, "ciphertext": base64.StdEncoding.EncodeToString(ciphertext),
		},
	}
}

func encodeEnvelope(t *testing.T, envelope testNotifyEnvelope) []byte {
	t.Helper()
	body, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(body, '\n') // final newline is part of the authenticated body
}

func TestVerifiedNotifications(t *testing.T) {
	cfg := configFixture(t)
	c := testClient(t, cfg)
	payBody := encodeEnvelope(t, makeEnvelope(t, cfg.APIv3Key, "TRANSACTION.SUCCESS", "transaction", txFixture))
	got, err := c.VerifyNotification(signedHeaders(t, payBody, testClock, publicID), payBody)
	if err != nil || got.ID != "event-123456" || got.EventType != "TRANSACTION.SUCCESS" || got.Refund != nil ||
		got.Transaction == nil || got.Transaction.Amount.Total != 1234 || got.Transaction.AppID != appID {
		t.Fatalf("invalid verified transaction result: %#v, %v", got, err)
	}
	for _, status := range []string{"SUCCESS", "CLOSED", "ABNORMAL"} {
		t.Run(status, func(t *testing.T) {
			plain := strings.Replace(refundFixture, `"status":"PROCESSING"`, `"mchid":"`+merchantID+`","refund_status":"`+status+`","success_time":"2026-01-02T00:00:00Z"`, 1)
			plain = strings.Replace(plain, `,"currency":"CNY"`, "", 1)
			body := encodeEnvelope(t, makeEnvelope(t, cfg.APIv3Key, "REFUND."+status, "refund", plain))
			got, err := c.VerifyNotification(signedHeaders(t, body, testClock, publicID), body)
			if err != nil || got.EventType != "REFUND."+status || got.Transaction != nil || got.Refund == nil ||
				got.Refund.Status != status || got.Refund.Amount != (Amount{Total: 1234, Refund: 234, Currency: "CNY"}) ||
				got.Refund.MerchantID != merchantID || got.Refund.OutRefundNo != refundID {
				t.Fatalf("invalid verified refund result: %#v, %v", got, err)
			}
		})
	}
}

func TestNotificationRejectsUntrustedInput(t *testing.T) {
	cfg := configFixture(t)
	c := testClient(t, cfg)
	for _, tc := range []struct {
		name        string
		bodyEdit    func([]byte) []byte
		headersEdit func(http.Header)
		timeOffset  time.Duration
	}{
		{name: "missing headers", headersEdit: func(h http.Header) { clear(h) }},
		{name: "unknown serial", headersEdit: func(h http.Header) { h.Set("Wechatpay-Serial", "PUB_KEY_ID_42") }},
		{name: "wrong signature type", headersEdit: func(h http.Header) { h.Set("Wechatpay-Signature-Type", "unknown") }},
		{name: "duplicate timestamp", headersEdit: func(h http.Header) { h.Add("Wechatpay-Timestamp", h.Get("Wechatpay-Timestamp")) }},
		{name: "wrong signature", headersEdit: func(h http.Header) { h.Set("Wechatpay-Signature", "invalid") }},
		{name: "signature probe", headersEdit: func(h http.Header) { h.Set("Wechatpay-Signature", "WECHATPAY/SIGNTEST/"+h.Get("Wechatpay-Signature")) }},
		{name: "reformatted raw body", bodyEdit: bytes.TrimSpace},
		{name: "stale signed timestamp", timeOffset: -301 * time.Second},
		{name: "future signed timestamp", timeOffset: 301 * time.Second},
		{name: "oversized body", bodyEdit: func([]byte) []byte { return make([]byte, MaxNotificationBytes+1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := encodeEnvelope(t, makeEnvelope(t, cfg.APIv3Key, "TRANSACTION.SUCCESS", "transaction", txFixture))
			header := signedHeaders(t, body, testClock.Add(tc.timeOffset), publicID)
			if tc.bodyEdit != nil {
				body = tc.bodyEdit(body)
			}
			if tc.headersEdit != nil {
				tc.headersEdit(header)
			}
			if got, err := c.VerifyNotification(header, body); err == nil || got != (Notification{}) {
				t.Fatalf("invalid notification accepted: %#v, %v", got, err)
			}
		})
	}
}

func TestNotificationRejectsConflictingSignedData(t *testing.T) {
	cfg := configFixture(t)
	c := testClient(t, cfg)
	for _, tc := range []struct {
		name    string
		event   string
		kind    string
		payload string
		mutate  func(*testNotifyEnvelope)
	}{
		{"merchant mismatch", "TRANSACTION.SUCCESS", "transaction", strings.Replace(txFixture, merchantID, "77777", 1), nil},
		{"appid mismatch", "TRANSACTION.SUCCESS", "transaction", strings.Replace(txFixture, appID, "wxother", 1), nil},
		{"non-Native payment", "TRANSACTION.SUCCESS", "transaction", strings.Replace(txFixture, "NATIVE", "JSAPI", 1), nil},
		{"no transaction id", "TRANSACTION.SUCCESS", "transaction", strings.Replace(txFixture, "200000001", "", 1), nil},
		{"nonmatching state", "TRANSACTION.SUCCESS", "transaction", strings.Replace(txFixture, "SUCCESS", "NOTPAY", 1), nil},
		{"non-CNY payment", "TRANSACTION.SUCCESS", "transaction", strings.Replace(txFixture, "CNY", "USD", 1), nil},
		{"missing amount", "TRANSACTION.SUCCESS", "transaction", strings.Replace(txFixture, `"total":1234,`, "", 1), nil},
		{"bad algorithm", "TRANSACTION.SUCCESS", "transaction", txFixture, func(env *testNotifyEnvelope) { env.Resource["algorithm"] = "other" }},
		{"bad GCM nonce length", "TRANSACTION.SUCCESS", "transaction", txFixture, func(env *testNotifyEnvelope) { env.Resource["nonce"] = "short" }},
		{"bad associated data", "TRANSACTION.SUCCESS", "transaction", txFixture, func(env *testNotifyEnvelope) { env.Resource["associated_data"] += "x" }},
		{"bad ciphertext", "TRANSACTION.SUCCESS", "transaction", txFixture, func(env *testNotifyEnvelope) { env.Resource["ciphertext"] = "????" }},
		{"unsupported event", "TRANSACTION.UNKNOWN", "transaction", txFixture, nil},
		{"wrong resource type", "TRANSACTION.SUCCESS", "refund", txFixture, nil},
		{"missing refund merchant", "REFUND.CLOSED", "refund", strings.Replace(refundFixture, `"status":"PROCESSING"`, `"refund_status":"CLOSED"`, 1), nil},
		{"refund status mismatch", "REFUND.CLOSED", "refund", strings.Replace(refundFixture, `"status":"PROCESSING"`, `"mchid":"`+merchantID+`","refund_status":"ABNORMAL"`, 1), nil},
		{"refund over total", "REFUND.CLOSED", "refund", strings.ReplaceAll(strings.Replace(refundFixture, `"status":"PROCESSING"`, `"mchid":"`+merchantID+`","refund_status":"CLOSED"`, 1), `"refund":234`, `"refund":2345`), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := makeEnvelope(t, cfg.APIv3Key, tc.event, tc.kind, tc.payload)
			if tc.mutate != nil {
				tc.mutate(&env)
			}
			body := encodeEnvelope(t, env)
			if got, err := c.VerifyNotification(signedHeaders(t, body, testClock, publicID), body); err == nil || got != (Notification{}) {
				t.Fatalf("conflicting notification accepted: %#v, %v", got, err)
			}
		})
	}
}
