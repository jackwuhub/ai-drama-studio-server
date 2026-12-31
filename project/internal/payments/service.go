package payments

import (
	"context"
	"errors"
	"time"

	"ai-drama-studio-server/internal/payments/storage"
	"ai-drama-studio-server/internal/payments/wechat"
)

// Provider is intentionally narrow. The wallet never trusts browser payment
// assertions; only the authenticated gateway responses reach Apply methods.
type Provider interface {
	CreateNative(context.Context, wechat.NativeRequest) (wechat.NativeResponse, error)
	QueryNative(context.Context, string) (wechat.Transaction, error)
	CloseNative(context.Context, string) error
	CreateRefund(context.Context, wechat.RefundRequest) (wechat.Refund, error)
	QueryRefund(context.Context, string) (wechat.Refund, error)
	VerifyNotification(wechat.NotificationHeaders, []byte) (wechat.Notification, error)
}

var (
	ErrProvider = errors.New("payment provider unavailable")
	ErrReceipt  = errors.New("payment receipt does not match the original order")
)

type Service struct {
	OnPaid func(storage.Order)
	// Package/query administration uses the same repository as the orchestrator.
	Store             *storage.Repository
	provider          Provider
	appID, merchantID string
}

func New(store *storage.Repository, provider Provider, appID, merchantID string) *Service {
	return &Service{Store: store, provider: provider, appID: appID, merchantID: merchantID}
}

func (s *Service) CreateOrder(ctx context.Context, userID, packageID, key string) (storage.Order, error) {
	order, err := s.Store.CreateOrder(ctx, userID, packageID, key)
	if err != nil || order.Status != "pending" || order.CodeURL != "" {
		return order, err
	}
	if !order.ExpiresAt.After(time.Now()) {
		return order, ErrProvider // compensation owns closure, never open a second order here
	}
	return s.ensureNative(ctx, order)
}

func (s *Service) ensureNative(ctx context.Context, order storage.Order) (storage.Order, error) {
	// Recover the same merchant order first if a previous attempt was ambiguous.
	if !order.Created {
		txn, lookupErr := s.provider.QueryNative(ctx, order.MerchantOrderNo)
		if lookupErr == nil {
			confirmed, err := s.applyOrderEvidence(ctx, order, txn)
			if err != nil || confirmed.Status != "pending" || txn.TradeState != "NOTPAY" {
				return confirmed, err
			}
		} else if !providerNotFound(lookupErr, "ORDER_NOT_EXIST", "ORDERNOTEXIST") {
			return order, ErrProvider
		}
	}
	// Using the exact same out_trade_no means retries cannot create two charges.
	// Use a stable description and expiry each time, including pending reopens.
	resp, err := s.provider.CreateNative(ctx, wechat.NativeRequest{
		OutTradeNo: order.MerchantOrderNo, Description: "禹创工坊积分套餐", Total: order.PriceFen, ExpiresAt: order.ExpiresAt,
	})
	if err != nil {
		return order, ErrProvider
	}
	return s.Store.AttachCodeURL(ctx, order.UserID, order.ID, resp.CodeURL)
}

// An unsigned 404 is sufficient to try the SAME idempotent reference, never
// to grant money, close a local order, or release a refund reservation.
func providerNotFound(err error, codes ...string) bool {
	var remote *wechat.APIError
	return providerCode(err, codes...) || errors.As(err, &remote) && remote.IsUnsignedNotFound()
}

func providerCode(err error, codes ...string) bool {
	var remote *wechat.APIError
	if !errors.As(err, &remote) {
		return false
	}
	for _, code := range codes {
		if remote.Code == code {
			return true
		}
	}
	return false
}

func (s *Service) applyOrderEvidence(ctx context.Context, order storage.Order, txn wechat.Transaction) (storage.Order, error) {
	if txn.AppID != s.appID || txn.MerchantID != s.merchantID || txn.OutTradeNo != order.MerchantOrderNo ||
		(txn.TradeType != "" && txn.TradeType != "NATIVE") {
		return order, ErrReceipt
	}
	switch txn.TradeState {
	case "SUCCESS":
		if txn.TradeType != "NATIVE" || txn.Amount.Currency != "CNY" || txn.Amount.Total != order.PriceFen {
			return order, ErrReceipt
		}
		paid, err := s.Store.ApplyPayment(ctx, storage.VerifiedPayment{
			MerchantOrderNo: txn.OutTradeNo, TransactionID: txn.TransactionID, AmountFen: txn.Amount.Total,
			Currency: txn.Amount.Currency, PaidAt: txn.SuccessTime,
		})
		if err == nil && paid.PaidNow && s.OnPaid != nil {
			s.OnPaid(paid)
		}
		return paid, err
	case "CLOSED", "REVOKED":
		return s.Store.CloseOrder(ctx, order.MerchantOrderNo)
	case "NOTPAY", "USERPAYING", "PAYERROR", "REFUND":
		return order, nil
	default:
		return order, ErrReceipt
	}
}

func (s *Service) refreshOrder(ctx context.Context, order storage.Order) (storage.Order, error) {
	txn, err := s.provider.QueryNative(ctx, order.MerchantOrderNo)
	if err != nil {
		if order.Status == "pending" && !time.Now().Before(order.ExpiresAt) && providerCode(err, "ORDER_NOT_EXIST", "ORDERNOTEXIST") {
			// The original immutable remote expiry has already passed, so a tardy
			// order creation cannot leave a still-payable second order.
			return s.Store.CloseOrder(ctx, order.MerchantOrderNo)
		}
		return order, ErrProvider
	}
	verified, err := s.applyOrderEvidence(ctx, order, txn)
	if err != nil || verified.Status != "pending" || txn.TradeState != "NOTPAY" || time.Now().Before(order.ExpiresAt) {
		return verified, err
	}
	if err := s.provider.CloseNative(ctx, order.MerchantOrderNo); err != nil {
		return verified, ErrProvider
	}
	return s.Store.CloseOrder(ctx, order.MerchantOrderNo)
}

func (s *Service) RefreshOrder(ctx context.Context, id string) (storage.Order, error) {
	order, err := s.Store.GetAdminOrder(ctx, id)
	if err != nil {
		return order, err
	}
	if order.Status == "pending" {
		return s.refreshOrder(ctx, order)
	}
	var refreshErr error
	for _, refund := range order.Refunds {
		if refund.Status != "pending" {
			continue
		}
		if _, err := s.refreshRefund(ctx, refund); err != nil {
			refreshErr = err
		}
	}
	if refreshErr != nil {
		return order, refreshErr
	}
	return s.Store.GetAdminOrder(ctx, id)
}

func (s *Service) CreateRefund(ctx context.Context, id, operatorID, key string, amountFen int64) (storage.Refund, error) {
	refund, err := s.Store.CreateRefund(ctx, id, operatorID, key, amountFen)
	if err != nil || refund.Status != "pending" {
		return refund, err
	}
	return s.refreshRefund(ctx, refund)
}

func (s *Service) refreshRefund(ctx context.Context, refund storage.Refund) (storage.Refund, error) {
	var remote wechat.Refund
	var err error
	if !refund.Created {
		remote, err = s.provider.QueryRefund(ctx, refund.MerchantRefundNo)
	}
	if refund.Created || providerNotFound(err, "RESOURCE_NOT_EXISTS", "REFUND_NOT_EXIST") {
		// Retry the same refund number only after a verified not-found; a network
		// timeout or unclear rejection leaves the reservation and amount intact.
		remote, err = s.provider.CreateRefund(ctx, wechat.RefundRequest{
			OutTradeNo: refund.MerchantOrderNo, OutRefundNo: refund.MerchantRefundNo,
			Total: refund.TotalFen, Refund: refund.AmountFen, Reason: "积分套餐退款",
		})
	}
	if err != nil {
		return refund, ErrProvider
	}
	return s.applyRefundEvidence(ctx, refund, remote)
}

func (s *Service) applyRefundEvidence(ctx context.Context, refund storage.Refund, remote wechat.Refund) (storage.Refund, error) {
	if remote.MerchantID != s.merchantID || remote.OutTradeNo != refund.MerchantOrderNo || remote.OutRefundNo != refund.MerchantRefundNo ||
		remote.TransactionID != refund.TransactionID || remote.Amount.Total != refund.TotalFen || remote.Amount.Refund != refund.AmountFen || remote.Amount.Currency != "CNY" {
		return refund, ErrReceipt
	}
	status := "pending"
	switch remote.Status {
	case "SUCCESS":
		status = "succeeded"
	case "CLOSED":
		status = "failed"
	case "PROCESSING", "ABNORMAL": // Not safe to release held points or merchant amount.
	default:
		return refund, ErrReceipt
	}
	return s.Store.ApplyRefund(ctx, storage.VerifiedRefund{
		MerchantOrderNo: remote.OutTradeNo, MerchantRefundNo: remote.OutRefundNo,
		ProviderRefundID: remote.RefundID, TransactionID: remote.TransactionID,
		Currency: remote.Amount.Currency, AmountFen: remote.Amount.Refund, TotalFen: remote.Amount.Total, Status: status,
	})
}

func (s *Service) Notify(ctx context.Context, headers wechat.NotificationHeaders, body []byte) error {
	notice, err := s.provider.VerifyNotification(headers, body)
	if err != nil {
		return ErrReceipt
	}
	if notice.Transaction != nil && notice.Refund == nil && notice.Transaction.TradeState == "SUCCESS" {
		order, err := s.Store.GetOrderByMerchantNo(ctx, notice.Transaction.OutTradeNo)
		if err != nil {
			return err
		}
		_, err = s.applyOrderEvidence(ctx, order, *notice.Transaction)
		return err
	}
	if notice.Refund != nil && notice.Transaction == nil {
		refund, err := s.Store.GetRefundByMerchantNo(ctx, notice.Refund.OutRefundNo)
		if err != nil {
			return err
		}
		_, err = s.applyRefundEvidence(ctx, refund, *notice.Refund)
		return err
	}
	return ErrReceipt
}
