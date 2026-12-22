package wechat

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	tradePath   = "/v3/pay/transactions/out-trade-no/"
	refundPath  = "/v3/refund/domestic/refunds"
	currencyCNY = "CNY"
)

var (
	tradeNumberPattern  = regexp.MustCompile(`^[A-Za-z0-9_\-|*]{6,32}$`)
	refundNumberPattern = regexp.MustCompile(`^[A-Za-z0-9_\-|*@]{1,64}$`)
	providerIDPattern   = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)
	errTransaction      = errors.New("wechat pay: inconsistent transaction details")
	errRefund           = errors.New("wechat pay: inconsistent refund details")
)

// Amount contains order and (for refunds) refund amounts in integer fen, before discounts.
type Amount struct {
	Total    int64  `json:"total"`
	Refund   int64  `json:"refund,omitempty"`
	Currency string `json:"currency"`
}

type NativeRequest struct {
	OutTradeNo  string
	Description string
	Total       int64
	ExpiresAt   time.Time // optional; zero uses WeChat Pay's default
}

type NativeResponse struct {
	CodeURL string `json:"code_url"`
}

type Transaction struct {
	AppID         string    `json:"appid"`
	MerchantID    string    `json:"mchid"`
	OutTradeNo    string    `json:"out_trade_no"`
	TransactionID string    `json:"transaction_id"`
	TradeType     string    `json:"trade_type"`
	TradeState    string    `json:"trade_state"`
	Amount        Amount    `json:"amount"`
	SuccessTime   time.Time `json:"success_time"`
}

type RefundRequest struct {
	OutTradeNo  string
	OutRefundNo string
	Reason      string
	Total       int64
	Refund      int64
}

type Refund struct {
	MerchantID    string    `json:"mchid"`
	OutTradeNo    string    `json:"out_trade_no"`
	OutRefundNo   string    `json:"out_refund_no"`
	TransactionID string    `json:"transaction_id"`
	RefundID      string    `json:"refund_id"`
	Status        string    `json:"status"`
	Amount        Amount    `json:"amount"`
	SuccessTime   time.Time `json:"success_time"`
}

// CreateNative requests a QR payment URL. If the result is ambiguous, query the
// original OutTradeNo rather than creating an order under a new identifier.
func (c *Client) CreateNative(ctx context.Context, in NativeRequest) (NativeResponse, error) {
	var out NativeResponse
	if !tradeNumberPattern.MatchString(in.OutTradeNo) || in.Total <= 0 || !validAPIText(in.Description) ||
		strings.TrimSpace(in.Description) == "" || utf8.RuneCountInString(in.Description) > 127 {
		return out, errors.New("wechat pay: invalid Native order number, amount or description")
	}
	var expiration string
	if !in.ExpiresAt.IsZero() {
		if !in.ExpiresAt.Truncate(time.Second).After(c.now()) || in.ExpiresAt.UTC().Year() > 9999 {
			return out, errors.New("wechat pay: invalid order expiry")
		}
		expiration = in.ExpiresAt.UTC().Format(time.RFC3339)
	}
	payload := struct {
		AppID       string `json:"appid"`
		MerchantID  string `json:"mchid"`
		Description string `json:"description"`
		OutTradeNo  string `json:"out_trade_no"`
		ExpiresAt   string `json:"time_expire,omitempty"`
		NotifyURL   string `json:"notify_url"`
		Amount      Amount `json:"amount"`
	}{c.appID, c.merchantID, in.Description, in.OutTradeNo, expiration, c.payNotifyURL, Amount{Total: in.Total, Currency: currencyCNY}}
	if err := c.request(ctx, http.MethodPost, "/v3/pay/transactions/native", payload, &out, http.StatusOK); err != nil {
		return NativeResponse{}, err
	}
	u, err := url.Parse(out.CodeURL)
	if err != nil || u.Scheme != "weixin" || u.Host != "wxpay" || u.User != nil || u.Opaque != "" || u.Fragment != "" ||
		(u.Path != "/bizpayurl" && u.Path != "/bizpayurl/up") || u.Query().Get("pr") == "" {
		return NativeResponse{}, errors.New("wechat pay: invalid Native payment URL")
	}
	return out, nil
}

// QueryNative looks up a Native order by the original merchant order number.
func (c *Client) QueryNative(ctx context.Context, outTradeNo string) (Transaction, error) {
	var out Transaction
	if !tradeNumberPattern.MatchString(outTradeNo) {
		return out, errors.New("wechat pay: invalid order number")
	}
	path := tradePath + url.PathEscape(outTradeNo) + "?" + url.Values{"mchid": {c.merchantID}}.Encode()
	if err := c.request(ctx, http.MethodGet, path, nil, &out, http.StatusOK); err != nil {
		return Transaction{}, err
	}
	if out.OutTradeNo != outTradeNo || c.validateTransaction(out) != nil {
		return Transaction{}, errTransaction
	}
	return out, nil
}

// CloseNative requests closure of an unpaid order; only signed 204 is success.
func (c *Client) CloseNative(ctx context.Context, outTradeNo string) error {
	if !tradeNumberPattern.MatchString(outTradeNo) {
		return errors.New("wechat pay: invalid order number")
	}
	payload := struct {
		MerchantID string `json:"mchid"`
	}{c.merchantID}
	return c.request(ctx, http.MethodPost, tradePath+url.PathEscape(outTradeNo)+"/close", payload, nil, http.StatusNoContent)
}

// CreateRefund submits a full or partial domestic refund. Its response may
// report PROCESSING; use QueryRefund or a verified notification to reconcile.
func (c *Client) CreateRefund(ctx context.Context, in RefundRequest) (Refund, error) {
	var out Refund
	if !tradeNumberPattern.MatchString(in.OutTradeNo) || !refundNumberPattern.MatchString(in.OutRefundNo) ||
		in.Refund <= 0 || in.Refund > in.Total || len(in.Reason) > 80 || !validAPIText(in.Reason) {
		return out, errors.New("wechat pay: invalid refund identifier, amount or reason")
	}
	payload := struct {
		OutTradeNo  string `json:"out_trade_no"`
		OutRefundNo string `json:"out_refund_no"`
		Reason      string `json:"reason,omitempty"`
		NotifyURL   string `json:"notify_url,omitempty"`
		Amount      Amount `json:"amount"`
	}{in.OutTradeNo, in.OutRefundNo, in.Reason, c.refundNotifyURL, Amount{Total: in.Total, Refund: in.Refund, Currency: currencyCNY}}
	if err := c.request(ctx, http.MethodPost, refundPath, payload, &out, http.StatusOK); err != nil {
		return Refund{}, err
	}
	if out.OutTradeNo != in.OutTradeNo || out.Amount.Refund != in.Refund || out.Amount.Total != in.Total {
		return Refund{}, errRefund
	}
	return c.validateRefundResponse(out, in.OutRefundNo)
}

// QueryRefund looks up the original refund number; do not change the identifier
// when resolving ambiguous CreateRefund results.
func (c *Client) QueryRefund(ctx context.Context, outRefundNo string) (Refund, error) {
	var out Refund
	if !refundNumberPattern.MatchString(outRefundNo) {
		return out, errors.New("wechat pay: invalid refund number")
	}
	if err := c.request(ctx, http.MethodGet, refundPath+"/"+url.PathEscape(outRefundNo), nil, &out, http.StatusOK); err != nil {
		return Refund{}, err
	}
	return c.validateRefundResponse(out, outRefundNo)
}

func (c *Client) validateTransaction(tx Transaction) error {
	if tx.AppID != c.appID || tx.MerchantID != c.merchantID || !tradeNumberPattern.MatchString(tx.OutTradeNo) ||
		(tx.TradeType != "" && tx.TradeType != "NATIVE") || tx.Amount.Total < 0 || tx.Amount.Refund != 0 ||
		(tx.Amount.Currency != "" && tx.Amount.Currency != currencyCNY) {
		return errTransaction
	}
	switch tx.TradeState {
	case "SUCCESS":
		if tx.TradeType != "NATIVE" || tx.Amount.Total <= 0 || tx.Amount.Currency != currencyCNY ||
			!providerIDPattern.MatchString(tx.TransactionID) || tx.SuccessTime.IsZero() {
			return errTransaction
		}
	case "NOTPAY", "CLOSED", "REFUND":
		// Query responses may omit details in these states. None authorizes credit.
	default:
		return errTransaction
	}
	return nil
}

func (c *Client) validateRefundResponse(out Refund, outRefundNo string) (Refund, error) {
	if out.OutRefundNo != outRefundNo {
		return Refund{}, errRefund
	}
	if out.MerchantID == "" {
		// Synchronous domestic responses are scoped to the requesting merchant and
		// do not specify mchid. This fallback is never applied to a notification.
		out.MerchantID = c.merchantID
	}
	if err := c.validateRefund(out); err != nil {
		return Refund{}, err
	}
	return out, nil
}

func (c *Client) validateRefund(out Refund) error {
	if out.MerchantID != c.merchantID || !tradeNumberPattern.MatchString(out.OutTradeNo) ||
		!refundNumberPattern.MatchString(out.OutRefundNo) || !providerIDPattern.MatchString(out.TransactionID) ||
		!providerIDPattern.MatchString(out.RefundID) || out.Amount.Currency != currencyCNY ||
		out.Amount.Refund <= 0 || out.Amount.Refund > out.Amount.Total {
		return errRefund
	}
	switch out.Status {
	case "SUCCESS":
		if out.SuccessTime.IsZero() {
			return errRefund
		}
	case "CLOSED", "PROCESSING", "ABNORMAL":
	default:
		return errRefund
	}
	return nil
}

func validAPIText(s string) bool {
	// API v3 accepts only the 1–3 byte UTF-8 subset (the Basic Multilingual Plane).
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return r > 0xFFFF }) < 0
}
