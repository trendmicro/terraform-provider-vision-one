// Package rolewait waits for custom roles to become visible in the RBAC catalog.
//
// It polls each role up to Attempts times, Interval apart. If a role is still not
// visible after the bound, the wait proceeds and returns a warning (not an error);
// the role assignments that follow then surface the real error.
package rolewait

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Lookup reports whether a role is visible by name. A lookup error means "not
// visible yet" and is retried, never treated as visible.
type Lookup interface {
	Visible(ctx context.Context, name string) (bool, error)
}

// WaitOptions bound the wait (production defaults: 20 attempts, 15 s apart, about 5 minutes).
type WaitOptions struct {
	Attempts int
	Interval time.Duration
}

// DefaultWaitOptions returns the production bound (20 x 15 s).
func DefaultWaitOptions() WaitOptions {
	return WaitOptions{Attempts: 20, Interval: 15 * time.Second}
}

// WaitResult reports the outcome. AllVisible false with a Warning means the wait
// proceeded after the bound.
type WaitResult struct {
	AllVisible bool
	Warning    string
}

// WaitForRoles polls each role until it is visible or the attempts run out. It
// never returns an error for a role that stays invisible: that is a warning.
// It returns an error only if ctx is cancelled.
func WaitForRoles(ctx context.Context, l Lookup, roles []string, opts WaitOptions) (WaitResult, error) {
	var missing []string
	for _, role := range roles {
		visible := false
		for attempt := 1; attempt <= opts.Attempts; attempt++ {
			ok, err := l.Visible(ctx, role)
			if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				return WaitResult{}, err
			}
			if ctx.Err() != nil {
				return WaitResult{}, ctx.Err()
			}
			if ok {
				visible = true
				break
			}
			if attempt < opts.Attempts {
				select {
				case <-ctx.Done():
					return WaitResult{}, ctx.Err()
				case <-time.After(opts.Interval):
				}
			}
		}
		if !visible {
			missing = append(missing, role)
		}
	}
	if len(missing) == 0 {
		return WaitResult{AllVisible: true}, nil
	}
	return WaitResult{
		AllVisible: false,
		Warning: fmt.Sprintf("custom roles not visible after the bound (%s): proceeding to role assignments; the provider will surface the real error if a role is still missing",
			strings.Join(missing, ", ")),
	}, nil
}
