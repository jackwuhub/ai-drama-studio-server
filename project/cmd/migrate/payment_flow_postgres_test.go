package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/httpapi"
	"ai-drama-studio-server/internal/payments"
	"ai-drama-studio-server/internal/payments/storage"
	"ai-drama-studio-server/internal/payments/wechat"
	"github.com/jackc/pgx/v5/pgxpool"
)

// No network provider: signed transport verification is covered separately by
// the wechat adapter tests. This double supplies already verified receipts.
type paymentFlowProvider struct {
	created []wechat.NativeRequest
	txn     wechat.Transaction
	refund  wechat.Refund
}

func (p *paymentFlowProvider) CreateNative(_ context.Context, req wechat.NativeRequest) (wechat.NativeResponse, error) {
	p.created = append(p.created, req)
	return wechat.NativeResponse{CodeURL: "weixin://wxpay/bizpayurl?pr=fixture-only"}, nil
}
func (p *paymentFlowProvider) QueryNative(context.Context, string) (wechat.Transaction, error) {
	return p.txn, nil
}
func (*paymentFlowProvider) CloseNative(context.Context, string) error {
	return errors.New("unexpected close")
}
func (p *paymentFlowProvider) CreateRefund(_ context.Context, req wechat.RefundRequest) (wechat.Refund, error) {
	p.refund = wechat.Refund{MerchantID: "fixture-merchant", OutTradeNo: req.OutTradeNo, OutRefundNo: req.OutRefundNo,
		TransactionID: p.txn.TransactionID, RefundID: "fixture-refund-1", Status: "PROCESSING",
		Amount: wechat.Amount{Total: req.Total, Refund: req.Refund, Currency: "CNY"}}
	return p.refund, nil
}
func (p *paymentFlowProvider) QueryRefund(context.Context, string) (wechat.Refund, error) {
	return p.refund, nil
}
func (p *paymentFlowProvider) VerifyNotification(_ wechat.NotificationHeaders, body []byte) (wechat.Notification, error) {
	if string(body) != "fixture-paid" {
		return wechat.Notification{}, errors.New("unexpected receipt")
	}
	return wechat.Notification{Transaction: &p.txn}, nil
}

func TestPaymentFlowThroughHTTPPostgres(t *testing.T) {
	socket := os.Getenv("PAYMENT_FLOW_TEST_SOCKET_DIR")
	if socket == "" {
		t.Skip("set PAYMENT_FLOW_TEST_SOCKET_DIR to a fresh disposable Unix socket")
	}
	if !strings.HasPrefix(filepath.Clean(socket), "/tmp/drama-payflow.") || filepath.Dir(filepath.Clean(socket)) != "/tmp" {
		t.Fatal("requires a private /tmp/drama-payflow.* Unix socket")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("postgresql://isolated@localhost:59665/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks = socket, nil
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var disposable bool
	if err := pool.QueryRow(ctx, `SELECT inet_server_addr() IS NULL AND to_regclass('public.schema_migrations') IS NULL`).Scan(&disposable); err != nil || !disposable {
		t.Fatalf("requires an empty Unix-socket database: %v", err)
	}
	if err := migrate(ctx, pool, filepath.Join("..", "..", "migrations")); err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(pool, strings.Repeat("test-secret-", 4))
	if err != nil {
		t.Fatal(err)
	}
	const password = "test-password"
	buyer, err := a.Register(ctx, "PayBuyer", password, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.BootstrapOperator(ctx, "PayOperator", password); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Register(ctx, "PayOther", password, ""); err != nil {
		t.Fatal(err)
	}
	login := func(domain auth.Domain, account string) string {
		t.Helper()
		out, err := a.Login(ctx, domain, account, password)
		if err != nil {
			t.Fatal(err)
		}
		return out.AccessToken
	}
	userToken, opsToken := login(auth.User, "PayBuyer"), login(auth.Operator, "PayOperator")
	provider := &paymentFlowProvider{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := payments.New(storage.New(pool), provider, "fixture-app", "fixture-merchant")
	handler := httpapi.NewBusinessRouter(logger, pool.Ping, a, httpapi.BusinessServices{Payments: service})
	call := func(method, path, token, key, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var pkg storage.Package
	call(http.MethodPost, "/api/v1/admin/payment-packages", opsToken, "", `{"name":"Fixture pack","points":100,"basePriceFen":1000,"markupBps":1000,"enabled":true,"sort":1}`, 200, &pkg)
	var order, retry storage.Order
	call(http.MethodPost, "/api/v1/me/payment-orders", userToken, "purchase-1", `{"packageId":"`+pkg.ID+`"}`, 201, &order)
	call(http.MethodPost, "/api/v1/me/payment-orders", userToken, "purchase-reopened", `{"packageId":"`+pkg.ID+`"}`, 201, &retry)
	if order.ID != retry.ID || order.PriceFen != 1100 || order.ServiceFeeFen != 100 || order.CodeURL == "" || len(provider.created) != 1 {
		t.Fatalf("checkout did not recover the original payable order: %+v %+v", order, retry)
	}
	call(http.MethodGet, "/api/v1/me/payment-orders/"+order.ID, login(auth.User, "PayOther"), "", "", 404, nil)
	call(http.MethodPost, "/api/v1/admin/payment-orders/"+order.ID+"/refunds", userToken, "no-privilege", `{"amountFen":1}`, 401, nil)
	provider.txn = wechat.Transaction{AppID: "fixture-app", MerchantID: "fixture-merchant", OutTradeNo: provider.created[0].OutTradeNo,
		TransactionID: "fixture-transaction-1", TradeType: "NATIVE", TradeState: "SUCCESS", Amount: wechat.Amount{Currency: "CNY", Total: 1100}, SuccessTime: order.CreatedAt}
	for range 2 {
		call(http.MethodPost, "/api/v1/payments/wechat/notify", "", "", "fixture-paid", 204, nil)
	}
	call(http.MethodGet, "/api/v1/me/payment-orders/"+order.ID, userToken, "", "", 200, &order)
	if order.Status != "paid" || order.RefundableFen != 1100 {
		t.Fatalf("credit not visible: %+v", order)
	}
	// Historical operator reads remain available when the payment provider is disabled.
	liveHandler := handler
	handler = httpapi.NewBusinessRouter(logger, pool.Ping, a, httpapi.BusinessServices{PaymentHistory: storage.New(pool)})
	var paymentStatus struct {
		Enabled          bool `json:"enabled"`
		HistoryAvailable bool `json:"history_available"`
	}
	call(http.MethodGet, "/api/v1/payments/status", "", "", "", 200, &paymentStatus)
	if paymentStatus.Enabled || !paymentStatus.HistoryAvailable {
		t.Fatalf("unexpected disabled-provider status: %+v", paymentStatus)
	}
	var history struct {
		Items []storage.Order `json:"items"`
	}
	call(http.MethodGet, "/api/v1/admin/payment-orders?username=PayBuyer&status=paid", opsToken, "", "", 200, &history)
	if len(history.Items) != 1 || history.Items[0].ID != order.ID {
		t.Fatalf("missing historical order: %+v", history)
	}
	call(http.MethodGet, "/api/v1/admin/payment-orders/"+order.ID, opsToken, "", "", 200, nil)
	call(http.MethodGet, "/api/v1/admin/payment-orders", userToken, "", "", 401, nil)
	call(http.MethodPost, "/api/v1/admin/payment-orders/"+order.ID+"/refunds", opsToken, "disabled-refund", `{"amountFen":1}`, 404, nil)
	call(http.MethodPost, "/api/v1/me/payment-orders", userToken, "disabled-purchase", `{}`, 404, nil)
	handler = liveHandler
	base := "/api/v1/admin/payment-orders/" + order.ID
	var refund storage.Refund
	call(http.MethodPost, base+"/refunds", opsToken, "refund-1", `{"amountFen":275}`, 201, &refund)
	if refund.Status != "pending" || refund.Points != "25.000000" {
		t.Fatalf("refund not reserved: %+v", refund)
	}
	call(http.MethodPost, base+"/refunds", opsToken, "refund-oversized", `{"amountFen":826}`, 409, nil)
	provider.refund.Status = "SUCCESS"
	call(http.MethodPost, base+"/refresh", opsToken, "", "", 200, &order)
	if order.Status != "partially_refunded" || order.RefundedFen != 275 || order.PendingRefundFen != 0 {
		t.Fatalf("refund not settled: %+v", order)
	}
	var replay storage.Refund
	call(http.MethodPost, base+"/refunds", opsToken, "refund-1", `{"amountFen":275}`, 201, &replay)
	if replay.ID != refund.ID || replay.Status != "succeeded" {
		t.Fatalf("refund replay changed result: %+v", replay)
	}
	var available, reserved string
	var credits, captures int
	if err := pool.QueryRow(ctx, `SELECT available_points::text,reserved_points::text,
		(SELECT count(*) FROM wallet_ledger WHERE user_id=$1 AND entry_type='payment_recharge'),
		(SELECT count(*) FROM wallet_ledger WHERE user_id=$1 AND entry_type='payment_refund_capture') FROM wallets WHERE user_id=$1`, buyer.ID).
		Scan(&available, &reserved, &credits, &captures); err != nil {
		t.Fatal(err)
	}
	if available != "75.000000" || reserved != "0.000000" || credits != 1 || captures != 1 {
		t.Fatalf("wallet/ledger drift: %s %s %d %d", available, reserved, credits, captures)
	}

	// A second order never receives a notification. A verified lookup must
	// apply the same credit once, even when followed by a delayed callback.
	var missed storage.Order
	call(http.MethodPost, "/api/v1/me/payment-orders", userToken, "purchase-2", `{"packageId":"`+pkg.ID+`"}`, 201, &missed)
	if missed.ID == order.ID || len(provider.created) != 2 {
		t.Fatal("completed order incorrectly reused for a new purchase")
	}
	provider.txn.OutTradeNo = provider.created[1].OutTradeNo
	provider.txn.TransactionID = "fixture-transaction-2"
	provider.txn.SuccessTime = missed.CreatedAt
	if _, err := pool.Exec(ctx, `UPDATE public.payment_orders SET next_check_at=clock_timestamp() WHERE id=$1`, missed.ID); err != nil {
		t.Fatal(err)
	}
	workerCtx, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); service.RunReconciliation(workerCtx, logger) }()
	defer func() { stopWorker(); <-workerDone }()
	deadline := time.Now().Add(20 * time.Second)
	for missed.Status != "paid" && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		call(http.MethodGet, "/api/v1/me/payment-orders/"+missed.ID, userToken, "", "", 200, &missed)
	}
	stopWorker()
	<-workerDone
	if missed.Status != "paid" {
		t.Fatal("background worker did not credit the missed notification")
	}
	call(http.MethodPost, "/api/v1/payments/wechat/notify", "", "", "fixture-paid", 204, nil)
	if err := pool.QueryRow(ctx, `SELECT available_points::text,
		(SELECT count(*) FROM wallet_ledger WHERE user_id=$1 AND entry_type='payment_recharge')
		FROM wallets WHERE user_id=$1`, buyer.ID).Scan(&available, &credits); err != nil {
		t.Fatal(err)
	}
	if missed.Status != "paid" || available != "175.000000" || credits != 2 {
		t.Fatalf("lookup and late callback did not reconcile once: %s %s %d", missed.Status, available, credits)
	}
}
