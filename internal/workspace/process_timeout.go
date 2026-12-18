package workspace

import (
	"context"
	"time"
)

type processTerminationTimeoutKey struct{}

const defaultProcessTerminationTimeout time.Duration = 0

// WithProcessTerminationTimeout attaches the grace period used when a running
// process is cancelled. A zero value requests immediate forceful termination.
func WithProcessTerminationTimeout(ctx context.Context, timeout time.Duration) context.Context {
	if timeout < 0 {
		timeout = 0
	}
	return context.WithValue(ctx, processTerminationTimeoutKey{}, timeout)
}

// ProcessTerminationTimeout returns the cancellation grace period for a process.
func ProcessTerminationTimeout(ctx context.Context) time.Duration {
	if timeout, ok := ctx.Value(processTerminationTimeoutKey{}).(time.Duration); ok {
		return timeout
	}
	return defaultProcessTerminationTimeout
}
