package aicosttest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ErrUnreconciled means the ledger cannot yet support a definite charge.
// In particular an empty successful query is not evidence of a free request.
var ErrUnreconciled = errors.New("usage ledger not reconciled")

// ErrUsageConflict distinguishes contradictory billing evidence from a ledger
// that has not published any evidence yet. It does not include row contents.
var ErrUsageConflict = errors.Join(ErrUnreconciled, errors.New("conflicting usage ledger evidence"))

const maxUsagePages = 10

// UsageSummary contains exact ledger amounts in AiCost billing units (RMB).
// USD field names are historical; no exchange rate is applied here.
type UsageSummary struct {
	USD, ConsumeUSD, RefundUSD *big.Rat
	QuotaPerUSD                *big.Int
	LogCount                   int
	// Verified ledger row bounds, for rejecting stale or shortened rechecks.
	MinLogID, MaxLogID int64
	ledgerRows         []verifiedUsageRow
	// TaskID is an optional, unambiguous association from the ledger rows.
	// It is not evidence that the task ran or that a result is available.
	TaskID string
}

type verifiedUsageRow struct {
	id     int64
	quota  *big.Int
	refund bool
}

// LedgerPrefix returns the canonical digest through a verified supplier row,
// including event ID, kind and exact quota. It contains no credential, task ID
// or response body. A later read must reproduce the last accepted prefix.
func (s UsageSummary) LedgerPrefix(endID int64) string {
	h := sha256.New()
	for i := len(s.ledgerRows) - 1; i >= 0; i-- {
		r := s.ledgerRows[i]
		_, _ = fmt.Fprintf(h, "%d/%t/%s\n", r.id, r.refund, r.quota)
		if r.id == endID {
			return hex.EncodeToString(h.Sum(nil))
		}
	}
	return ""
}

// ContainsLedgerBaseline requires that the complete read still contains a
// prefix reproducing the previous consume and refund totals. Historic initial
// settlements stored only those amounts, not supplier event IDs.
func (s UsageSummary) ContainsLedgerBaseline(consume, refund *big.Rat) bool {
	if s.QuotaPerUSD == nil || consume == nil || refund == nil {
		return false
	}
	c := new(big.Rat).Mul(consume, new(big.Rat).SetInt(s.QuotaPerUSD))
	r := new(big.Rat).Mul(refund, new(big.Rat).SetInt(s.QuotaPerUSD))
	if !c.IsInt() || !r.IsInt() {
		return false
	}
	var cq, rq big.Int
	for i := len(s.ledgerRows) - 1; i >= 0; i-- {
		row := s.ledgerRows[i]
		if row.refund {
			rq.Add(&rq, row.quota)
		} else {
			cq.Add(&cq, row.quota)
		}
		if cq.Cmp(c.Num()) == 0 && rq.Cmp(r.Num()) == 0 {
			return true
		}
		if cq.Cmp(c.Num()) > 0 || rq.Cmp(r.Num()) > 0 {
			return false
		}
	}
	return false
}

// AssociatedTaskID never allows the original request ID to be used for polling.
func (s UsageSummary) AssociatedTaskID(requestID string) string {
	if s.TaskID != requestID && validTaskID(s.TaskID) {
		return s.TaskID
	}
	return ""
}

type usagePage struct {
	Success bool `json:"success"`
	Data    struct {
		Items []struct {
			ID        int64           `json:"id"`
			Type      string          `json:"type"`
			RequestID string          `json:"request_id"`
			TaskID    json.RawMessage `json:"task_id"`
			Model     string          `json:"model"`
			Quota     json.RawMessage `json:"quota"`
			Amount    json.RawMessage `json:"amount"`
		} `json:"items"`
		HasMore        bool            `json:"has_more"`
		NextBeforeID   int64           `json:"next_before_id"`
		StartTimestamp int64           `json:"start_timestamp"`
		EndTimestamp   int64           `json:"end_timestamp"`
		Currency       string          `json:"currency"`
		QuotaPerUnit   json.RawMessage `json:"quota_per_unit"`
	} `json:"data"`
}

// ReconcileUsage reads only the documented token ledger, never a generation
// endpoint. requestID is the site's X-Oneapi-Request-Id, not an upstream ID.
// The exact rational result derives from integer quotas and quota_per_unit;
// the displayed amount must agree exactly, otherwise reconciliation fails.
// Documentation: https://www.aicost.me/api/api-docs (token-usage-logs).
func (c *Client) ReconcileUsage(ctx context.Context, requestID, model string) (UsageSummary, error) {
	return c.reconcileUsage(ctx, requestID, model, false)
}

// ReconcileBillingUsage is reserved for the bounded settlement worker. It
// verifies the same evidence but paces starts rather than serializing jobs.
func (c *Client) ReconcileBillingUsage(ctx context.Context, requestID, model string) (UsageSummary, error) {
	return c.reconcileUsage(ctx, requestID, model, true)
}

func (c *Client) reconcileUsage(ctx context.Context, requestID, model string, billing bool) (UsageSummary, error) {
	if !validTaskID(requestID) || !validModel(model) && model != "seedance2.0-480p-100%" && model != "seedance2.0-720p-100%" || c == nil || c.http == nil || c.token == "" || ctx == nil {
		return UsageSummary{}, ErrInput
	}
	limiter := c.usage
	if limiter == nil {
		limiter = &sharedUsageLimiter
	}
	wait, result := limiter.wait, limiter.result
	if billing {
		wait, result = limiter.waitBilling, limiter.billingResult
	} else {
		if err := limiter.claim(time.Now()); err != nil {
			return UsageSummary{}, err
		}
		defer limiter.release()
	}
	seenLogs := make(map[int64]string)
	seenCursors := make(map[int64]bool)
	consumeQuota, refundQuota := new(big.Int), new(big.Int)
	var unit *big.Int
	var currency string
	var taskID string
	var invalidTaskAssociation bool
	var start, end int64
	var cursor int64
	var minLogID, maxLogID int64
	var ledgerRows []verifiedUsageRow
	for pageNo := 0; pageNo < maxUsagePages; pageNo++ {
		query := url.Values{"request_id": {requestID}}
		if pageNo > 0 {
			query.Set("before_id", strconv.FormatInt(cursor, 10))
			// Keep the first page's fixed time window when one was returned.
			if start != 0 || end != 0 {
				query.Set("start_timestamp", strconv.FormatInt(start, 10))
				query.Set("end_timestamp", strconv.FormatInt(end, 10))
			}
		}
		if err := wait(ctx); err != nil {
			return UsageSummary{}, err
		}
		pageCtx := ctx
		cancel := func() {}
		if billing {
			pageCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
		}
		body, err := c.request(pageCtx, http.MethodGet, "/api/usage/token/logs?"+query.Encode(), nil)
		cancel()
		result(time.Now(), err)
		if err != nil {
			return UsageSummary{}, err
		}
		var page usagePage
		if json.Unmarshal(body, &page) != nil || !page.Success || page.Data.Items == nil ||
			(page.Data.Currency != "USD" && page.Data.Currency != "CNY") ||
			page.Data.StartTimestamp < 0 || page.Data.EndTimestamp < 0 {
			return UsageSummary{}, ErrUnreconciled
		}
		pageUnit, ok := positiveInteger(page.Data.QuotaPerUnit)
		if !ok {
			return UsageSummary{}, ErrUnreconciled
		}
		if (currency != "" && page.Data.Currency != currency) || (unit != nil && unit.Cmp(pageUnit) != 0) {
			return UsageSummary{}, ErrUsageConflict
		}
		unit, currency = pageUnit, page.Data.Currency
		if pageNo == 0 {
			start, end = page.Data.StartTimestamp, page.Data.EndTimestamp
		} else if page.Data.StartTimestamp != start || page.Data.EndTimestamp != end {
			return UsageSummary{}, ErrUnreconciled
		}
		var previousID int64
		for _, item := range page.Data.Items {
			// The documented before_id cursor pages rows in descending ID order.
			// An out-of-order page could omit an intervening refund. Refuse it
			// instead of treating a repeated higher ID as a harmless replay.
			if previousID != 0 && item.ID >= previousID || pageNo > 0 && item.ID >= cursor {
				return UsageSummary{}, ErrUnreconciled
			}
			previousID = item.ID
			quota, ok := nonnegativeInteger(item.Quota)
			amount, amountOK := decimalRat(item.Amount)
			if item.ID <= 0 || item.RequestID != requestID || item.Model != model ||
				(item.Type != "consume" && item.Type != "refund") || !ok || !amountOK || amount.Sign() < 0 ||
				amount.Cmp(new(big.Rat).SetFrac(quota, unit)) != 0 {
				return UsageSummary{}, ErrUsageConflict
			}
			if _, exists := seenLogs[item.ID]; exists {
				return UsageSummary{}, ErrUnreconciled
			}
			seenLogs[item.ID] = item.Type
			if maxLogID == 0 {
				maxLogID = item.ID
			}
			minLogID = item.ID
			ledgerRows = append(ledgerRows, verifiedUsageRow{id: item.ID, quota: quota, refund: item.Type == "refund"})
			// The optional task_id is documented only for associated async
			// tasks. A malformed or conflicting association must not direct
			// polling, but does not invalidate the independent bill amounts.
			if len(item.TaskID) != 0 {
				var id string
				if json.Unmarshal(item.TaskID, &id) != nil || id != "" && (!validTaskID(id) || id == requestID || taskID != "" && taskID != id) {
					invalidTaskAssociation = true
				} else if id != "" {
					taskID = id
				}
			}
			if item.Type == "consume" {
				consumeQuota.Add(consumeQuota, quota)
			} else {
				refundQuota.Add(refundQuota, quota)
			}
		}
		if !page.Data.HasMore {
			if len(seenLogs) == 0 {
				return UsageSummary{}, ErrUnreconciled
			}
			if consumeQuota.Cmp(refundQuota) < 0 {
				return UsageSummary{}, ErrUsageConflict
			}
			consume := new(big.Rat).SetFrac(consumeQuota, unit)
			refund := new(big.Rat).SetFrac(refundQuota, unit)
			if invalidTaskAssociation {
				taskID = ""
			}
			return UsageSummary{USD: new(big.Rat).Sub(consume, refund), ConsumeUSD: consume, RefundUSD: refund,
				QuotaPerUSD: unit, LogCount: len(seenLogs), MinLogID: minLogID, MaxLogID: maxLogID, ledgerRows: ledgerRows, TaskID: taskID}, nil
		}
		cursor = page.Data.NextBeforeID
		if cursor <= 0 || seenCursors[cursor] || len(page.Data.Items) == 0 || cursor != previousID {
			return UsageSummary{}, ErrUnreconciled
		}
		seenCursors[cursor] = true
	}
	return UsageSummary{}, ErrUnreconciled
}

func positiveInteger(n json.RawMessage) (*big.Int, bool) {
	if len(n) == 0 || n[0] < '0' || n[0] > '9' {
		return nil, false
	}
	i, ok := new(big.Int).SetString(string(n), 10)
	return i, ok && i.Sign() > 0
}

func nonnegativeInteger(n json.RawMessage) (*big.Int, bool) {
	if len(n) == 0 || n[0] < '0' || n[0] > '9' {
		return nil, false
	}
	i, ok := new(big.Int).SetString(string(n), 10)
	return i, ok && i.Sign() >= 0
}

func decimalRat(n json.RawMessage) (*big.Rat, bool) {
	// big.Rat.SetString accepts exact JSON decimal and scientific notation.
	if len(n) == 0 || !(n[0] >= '0' && n[0] <= '9' || n[0] == '-') {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(string(n))
	return r, ok
}
