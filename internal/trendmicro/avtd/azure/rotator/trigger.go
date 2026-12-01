// Package rotator triggers the token rotator logic-app callback URL with bounded retries.
// A rotator failure is fatal to the apply (unlike function sync, which records failures and warns).
package rotator

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// Trigger POSTs the logic-app callback URL with fixed-delay retries (default 3 retries, 10 s apart).
type Trigger struct {
	URL        string
	Retries    int
	RetryDelay time.Duration
	Client     *http.Client
	Sleep      func(time.Duration)
}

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

// Run returns nil on the first 2xx response. Otherwise it retries; after the last try it
// returns an error. The error never includes the URL, because the callback URL carries a
// signature.
func (t Trigger) Run(ctx context.Context) error {
	client := t.Client
	if client == nil {
		client = http.DefaultClient
	}
	tries := t.Retries
	if tries < 1 {
		tries = 1
	}
	var last string
	for i := 1; i <= tries; i++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, http.NoBody)
		if err != nil {
			return fmt.Errorf("rotator trigger: invalid request")
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			last = "transport error"
		} else {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			last = fmt.Sprintf("HTTP status %d", resp.StatusCode)
		}
		if i < tries {
			if err := sleepCtx(ctx, t.Sleep, t.RetryDelay); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("failed to call the token rotator trigger after %d attempts (last: %s)", tries, last)
}
