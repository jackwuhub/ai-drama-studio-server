package workermetrics

import "context"

type rateLimitObserverKey struct{}

// WithRateLimitObserver scopes observation to requests made by one worker task.
func WithRateLimitObserver(ctx context.Context, observe func()) context.Context {
	return context.WithValue(ctx, rateLimitObserverKey{}, observe)
}

func ObserveRateLimit(ctx context.Context) {
	if observe, ok := ctx.Value(rateLimitObserverKey{}).(func()); ok && observe != nil {
		observe()
	}
}
