package upstreammedia

import "context"

type anonymousResultURLKey struct{}

// WithAnonymousResultURL opts in to the direct URL receipt contract, leaving
// callers using a legacy credential scope on their previous transport path.
func WithAnonymousResultURL(ctx context.Context) context.Context {
	return context.WithValue(ctx, anonymousResultURLKey{}, true)
}

func RequiresAnonymousResultURL(ctx context.Context) bool {
	return ctx != nil && ctx.Value(anonymousResultURLKey{}) == true
}
