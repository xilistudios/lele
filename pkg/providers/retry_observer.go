package providers

import (
	"context"
	"time"
)

type RetryNotice struct {
	Provider string
	Model    string
	Attempt  int
	Max      int
	Wait     time.Duration
	Reason   FailoverReason
	Err      error
}

type retryObserverKey struct{}

func WithRetryObserver(ctx context.Context, fn func(RetryNotice)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, retryObserverKey{}, fn)
}

func notifyRetry(ctx context.Context, notice RetryNotice) {
	if fn, ok := ctx.Value(retryObserverKey{}).(func(RetryNotice)); ok && fn != nil {
		fn(notice)
	}
}
