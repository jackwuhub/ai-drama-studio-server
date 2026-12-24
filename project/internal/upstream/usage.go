package upstream

import (
	"errors"
	"math/big"
)

// ErrUnreconciled means the ledger cannot yet support a definite charge.
// In particular an empty successful query is not evidence of a free request.
var ErrUnreconciled = errors.New("usage ledger not reconciled")

// ErrUsageConflict distinguishes contradictory billing evidence from a ledger
// that has not published any evidence yet. It does not include row contents.
var ErrUsageConflict = errors.Join(ErrUnreconciled, errors.New("conflicting usage ledger evidence"))

// ErrUsageRateLimited tells callers to defer reconciliation rather than retry
// within the same pass. It does not include request IDs or credentials.
var ErrUsageRateLimited = errors.New("usage ledger query deferred by rate limit")

// ErrUsageStatus marks a failed upstream ledger status. The message retains
// the legacy transport wording for compatibility.
var ErrUsageStatus = errors.New("media experiment upstream status unsuccessful")

// UsageSummary contains exact amounts in the legacy ledger's billing unit
// (RMB). USD field names are historical; no exchange rate is applied here.
type UsageSummary struct {
	USD, ConsumeUSD, RefundUSD *big.Rat
	QuotaPerUSD                *big.Int
	LogCount                   int
	// TaskID is an optional, unambiguous association from the ledger rows.
	// It is not evidence that the task ran or that a result is available.
	TaskID string
}

// AssociatedTaskID never allows the original request ID to be used for polling.
func (s UsageSummary) AssociatedTaskID(requestID string) string {
	if s.TaskID != requestID && ledgerRequestIDPattern.MatchString(s.TaskID) {
		return s.TaskID
	}
	return ""
}
