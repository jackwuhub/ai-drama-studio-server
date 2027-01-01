// Package requestoutcome carries delivery evidence to HTTP request metrics.
package requestoutcome

import (
	"context"
	"sync/atomic"
)

type contextKey struct{}

type outcome struct{ failed atomic.Bool }

func WithTracking(ctx context.Context) context.Context {
	return context.WithValue(ctx, contextKey{}, new(outcome))
}

func MarkDeliveryFailed(ctx context.Context) {
	if value, ok := ctx.Value(contextKey{}).(*outcome); ok {
		value.failed.Store(true)
	}
}

func DeliveryFailed(ctx context.Context) bool {
	value, ok := ctx.Value(contextKey{}).(*outcome)
	return ok && value.failed.Load()
}
