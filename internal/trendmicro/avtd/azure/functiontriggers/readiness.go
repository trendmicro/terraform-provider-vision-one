package functiontriggers

import (
	"context"
	"time"
)

func sleepCtx(ctx context.Context, sleep func(time.Duration), d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if sleep != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		sleep(d)
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Counts are the flex app totals observed in the sentry and vnet resource groups.
type Counts struct {
	Sentry int
	Vnet   int
}

// Expected is what the readiness gate waits for, per feature.
type Expected struct {
	Sentry   int
	Vnet     int
	SentryOn bool
	VnetOn   bool
}

// Ready reports whether every enabled feature has reached its expected total.
func Ready(c Counts, e Expected) bool {
	sentryReady := !e.SentryOn || c.Sentry >= e.Sentry
	vnetReady := !e.VnetOn || c.Vnet >= e.Vnet
	return sentryReady && vnetReady
}

// WaitOptions bound the readiness wait (default 10 attempts, 90 s apart).
type WaitOptions struct {
	MaxAttempts int
	Interval    time.Duration
	Sleep       func(time.Duration)
}

// WaitResult reports the readiness outcome.
type WaitResult struct {
	Ready    bool
	Attempts int
	Buffer   bool   // true when readiness took more than one attempt (adds a settling buffer)
	Counts   Counts // the last observation
}

// WaitForReadiness observes until ready or the attempts run out. It sleeps Interval
// between attempts and, when ready only after a retry, sleeps Interval once more as the
// buffer. On timeout it returns Ready=false (the caller records a failure and goes on).
func WaitForReadiness(ctx context.Context, opts WaitOptions, e Expected, observe func() Counts) (WaitResult, error) {
	var res WaitResult
	for attempt := 1; attempt <= opts.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		res.Attempts = attempt
		res.Counts = observe()
		if Ready(res.Counts, e) {
			res.Ready = true
			if attempt > 1 {
				res.Buffer = true
				if err := sleepCtx(ctx, opts.Sleep, opts.Interval); err != nil {
					return res, err
				}
			}
			return res, nil
		}
		if err := sleepCtx(ctx, opts.Sleep, opts.Interval); err != nil {
			return res, err
		}
	}
	return res, nil
}
