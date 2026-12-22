package wechat

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// MaxNotificationBytes is the maximum raw notification body to accept. Apply
// this limit when reading the HTTP request, before calling VerifyNotification.
const MaxNotificationBytes = 1 << 21

var (
	errNotification       = errors.New("wechat pay: invalid or unsupported notification")
	notificationIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,36}$`)
)

// Notification is a verified direct merchant event. The caller must match it
// against its stored order/refund identities and amounts, and apply it with
// durable idempotency; verification does not make delivery exactly once.
type Notification struct {
	ID          string
	EventType   string
	Transaction *Transaction
	Refund      *Refund
}

type NotificationHeaders = http.Header

// VerifyNotification authenticates the exact raw HTTP body before decrypting it.
func (c *Client) VerifyNotification(header NotificationHeaders, body []byte) (Notification, error) {
	if len(body) == 0 || len(body) > MaxNotificationBytes {
		return Notification{}, errNotification
	}
	if err := c.verifySignature(header, body); err != nil {
		return Notification{}, err
	}
	var envelope struct {
		ID           string    `json:"id"`
		EventType    string    `json:"event_type"`
		CreateTime   time.Time `json:"create_time"`
		ResourceType string    `json:"resource_type"`
		Resource     struct {
			Algorithm      string `json:"algorithm"`
			OriginalType   string `json:"original_type"`
			Nonce          string `json:"nonce"`
			Ciphertext     string `json:"ciphertext"`
			AssociatedData string `json:"associated_data"`
		} `json:"resource"`
	}
	if json.Unmarshal(body, &envelope) != nil || !notificationIDPattern.MatchString(envelope.ID) ||
		envelope.CreateTime.IsZero() || envelope.ResourceType != "encrypt-resource" ||
		envelope.Resource.Algorithm != "AEAD_AES_256_GCM" || len(envelope.Resource.Nonce) != c.aead.NonceSize() ||
		len(envelope.Resource.Ciphertext) > 1<<20 {
		return Notification{}, errNotification
	}
	switch envelope.EventType {
	case "TRANSACTION.SUCCESS":
		if envelope.Resource.OriginalType != "transaction" {
			return Notification{}, errNotification
		}
	case "REFUND.SUCCESS", "REFUND.CLOSED", "REFUND.ABNORMAL":
		if envelope.Resource.OriginalType != "refund" {
			return Notification{}, errNotification
		}
	default:
		return Notification{}, errNotification
	}
	ciphertext, err := base64.StdEncoding.Strict().DecodeString(envelope.Resource.Ciphertext)
	if err != nil || len(ciphertext) <= c.aead.Overhead() {
		return Notification{}, errNotification
	}
	plain, err := c.aead.Open(nil, []byte(envelope.Resource.Nonce), ciphertext, []byte(envelope.Resource.AssociatedData))
	if err != nil {
		return Notification{}, errNotification
	}
	defer clear(plain)
	out := Notification{ID: envelope.ID, EventType: envelope.EventType}
	if envelope.EventType == "TRANSACTION.SUCCESS" {
		var tx Transaction
		if json.Unmarshal(plain, &tx) != nil || tx.TradeState != "SUCCESS" || c.validateTransaction(tx) != nil {
			return Notification{}, errTransaction
		}
		out.Transaction = &tx
	} else {
		var data struct {
			Refund
			RefundStatus string `json:"refund_status"`
		}
		if json.Unmarshal(plain, &data) != nil || "REFUND."+data.RefundStatus != envelope.EventType ||
			(data.Status != "" && data.Status != data.RefundStatus) {
			return Notification{}, errRefund
		}
		data.Status = strings.TrimPrefix(envelope.EventType, "REFUND.")
		if data.Amount.Currency == "" {
			// Domestic refund notifications do not include a currency field.
			data.Amount.Currency = currencyCNY
		}
		if err := c.validateRefund(data.Refund); err != nil {
			return Notification{}, err
		}
		out.Refund = &data.Refund
	}
	return out, nil
}
