package upstream

import (
	"context"
	"regexp"
)

type ledgerRequestObserverKey struct{}
type responseBillingKey struct{}

// WithResponseBilling is set only after reading the frozen server-side pricing
// contract. Such calls do not require a provider ledger-specific header.
func WithResponseBilling(ctx context.Context) context.Context {
	return context.WithValue(ctx, responseBillingKey{}, true)
}

func RequiresLedgerRequestID(ctx context.Context) bool {
	return ctx == nil || ctx.Value(responseBillingKey{}) != true
}

var ledgerRequestIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// WithLedgerRequestObserver scopes observation to a single generation submission.
func WithLedgerRequestObserver(ctx context.Context, observe func(string)) context.Context {
	return context.WithValue(ctx, ledgerRequestObserverKey{}, observe)
}

// LedgerRequestIDHeader is the supplier's documented ledger header name.
const LedgerRequestIDHeader = "X-Oneapi-Request-Id"

// CaptureLedgerRequestID validates the documented header values supplied by a
// transport adapter. Protocol response IDs and platform job IDs are distinct.
func CaptureLedgerRequestID(ctx context.Context, values []string) string {
	if len(values) != 1 || !ledgerRequestIDPattern.MatchString(values[0]) {
		return ""
	}
	if observe, ok := ctx.Value(ledgerRequestObserverKey{}).(func(string)); ok && observe != nil {
		observe(values[0])
	}
	return values[0]
}
