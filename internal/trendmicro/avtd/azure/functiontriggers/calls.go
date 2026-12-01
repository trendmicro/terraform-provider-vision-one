package functiontriggers

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Azure is the set of calls the sync sequence makes. The production implementation
// (ARM REST and the App Service SDK) is in azure_client.go; tests use a fake.
type Azure interface {
	// Preflight fetches an Azure token once, so a failure shows before the sequence starts.
	Preflight(ctx context.Context) error
	// SyncTriggers POSTs syncfunctiontriggers for one updater app.
	SyncTriggers(ctx context.Context, app, resourceGroup string) error
	// MasterKey returns the app's master key ("" when not available yet).
	MasterKey(ctx context.Context, app, resourceGroup string) (string, error)
	// Invoke calls one function on the app's host with the master key.
	Invoke(ctx context.Context, app, function, key string) error
}

// Runner applies retry rules and reports progress through Log (the debug lines
// kept as Terraform output). Before try i>1 it waits RetryDelay*i (backoff); after a
// failed try (not the last) it waits RetryDelay. The master key waits KeyDelay between tries.
type Runner struct {
	Azure      Azure
	RetryDelay time.Duration // default 15 s
	KeyDelay   time.Duration // default 30 s
	Sleep      func(time.Duration)
	Log        func(string)
	// Fail receives one record per failed function: kind (SYNC, MASTER KEY, CALL FUNCTION)
	// plus the function name, its resource group and the function it was asked to run.
	Fail func(kind, function, resourceGroup, target string)
}

const maxAttempts = 3

func (r Runner) failf(kind, function, resourceGroup, target string) {
	if r.Fail != nil {
		r.Fail(kind, function, resourceGroup, target)
	}
}

func (r Runner) logf(format string, a ...any) {
	if r.Log != nil {
		r.Log(fmt.Sprintf(format, a...))
	}
}

// SyncOne syncs one updater's triggers, up to 3 tries. Exhausted tries return an error;
// the caller records it and continues (tolerant behaviour).
func (r Runner) SyncOne(ctx context.Context, app, rg string) error {
	var last error
	for i := 1; i <= maxAttempts; i++ {
		if i > 1 {
			wait := r.RetryDelay * time.Duration(i)
			r.logf("  Exponential backoff: %ds before attempt %d/%d", int(wait.Seconds()), i, maxAttempts)
			if err := sleepCtx(ctx, r.Sleep, wait); err != nil {
				return err
			}
		}
		err := r.Azure.SyncTriggers(ctx, app, rg)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		last = err
		r.logf("  ! Sync attempt %d/%d failed for %s (error: %v)", i, maxAttempts, app, err)
		if i < maxAttempts {
			if err := sleepCtx(ctx, r.Sleep, r.RetryDelay); err != nil {
				return err
			}
		}
	}
	r.logf("  ✗ Failed to sync triggers for %s after %d attempts", app, maxAttempts)
	r.failf("SYNC FAILED", app, rg, "")
	return errors.New("sync failed after 3 attempts: " + last.Error())
}

// MasterKeyFor fetches the app's master key, up to 3 tries, KeyDelay apart. An empty key
// is a failed try.
func (r Runner) MasterKeyFor(ctx context.Context, app, rg string) (string, error) {
	for i := 1; i <= maxAttempts; i++ {
		key, err := r.Azure.MasterKey(ctx, app, rg)
		if err == nil && key != "" {
			r.logf("  ✓ Retrieved master key for %s", app)
			return key, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if i < maxAttempts {
			r.logf("  ! Failed to get master key, attempt %d/%d (waiting %ds for host warmup)", i, maxAttempts, int(r.KeyDelay.Seconds()))
			if err := sleepCtx(ctx, r.Sleep, r.KeyDelay); err != nil {
				return "", err
			}
		}
	}
	r.logf("  ✗ Could not retrieve master key for %s after %d attempts", app, maxAttempts)
	r.failf("MASTER KEY FAILED", app, rg, "")
	return "", errors.New("could not retrieve master key after 3 attempts")
}

// Invoke fetches the master key, then calls the function, up to 3 tries with backoff.
func (r Runner) Invoke(ctx context.Context, app, function, rg string) error {
	key, err := r.MasterKeyFor(ctx, app, rg)
	if err != nil {
		return err
	}
	var last error
	for i := 1; i <= maxAttempts; i++ {
		if i > 1 {
			wait := r.RetryDelay * time.Duration(i)
			r.logf("  Exponential backoff: %ds before attempt %d/%d", int(wait.Seconds()), i, maxAttempts)
			if err := sleepCtx(ctx, r.Sleep, wait); err != nil {
				return err
			}
		}
		err := r.Azure.Invoke(ctx, app, function, key)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		last = err
		r.logf("  ! Invoke attempt %d/%d failed for %s (error: %v)", i, maxAttempts, app, err)
		if i < maxAttempts {
			if err := sleepCtx(ctx, r.Sleep, r.RetryDelay); err != nil {
				return err
			}
		}
	}
	r.logf("  ✗ Failed to invoke %s → %s after %d attempts", app, function, maxAttempts)
	r.failf("CALL FUNCTION FAILED", app, rg, function)
	return errors.New("invoke failed after 3 attempts: " + last.Error())
}
