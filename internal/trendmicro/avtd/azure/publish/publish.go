// Package publish publishes a flex function package via the SCM onedeploy API
// with bounded retries, and restarts EP1 apps after a package change (non-fatal).
package publish

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrDeadline is returned when the budget runs out before a 2xx. The app keeps its
// previously published package.
var ErrDeadline = errors.New("onedeploy did not succeed before the deadline; the app still runs its previously published package, if any")

// Client talks to the SCM. Token returns an access token ("" = not yet available).
// Put sends the publish request and returns the HTTP status and body.
type Client interface {
	Token(ctx context.Context) (string, error)
	Put(ctx context.Context, token string, body []byte) (int, string, error)
}

// Publisher runs the publish loop. Budget is the total time allowed (480 s in
// production); Interval is the pause between attempts (20 s).
type Publisher struct {
	Client   Client
	Budget   time.Duration
	Interval time.Duration
	Now      func() time.Time
	Sleep    func(time.Duration)
}

// DefaultPublisher returns the production bounds.
func DefaultPublisher(c Client) Publisher {
	return Publisher{Client: c, Budget: 480 * time.Second, Interval: 20 * time.Second, Now: time.Now}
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

// Publish sends packageURI to the SCM, retrying transient failures until success,
// a non-retryable error, or the budget runs out.
func (p Publisher) Publish(ctx context.Context, packageURI string) error {
	body := []byte(fmt.Sprintf(`{"properties":{"packageUri":%q,"remoteBuild":false}}`, packageURI))
	deadline := p.Now().Add(p.Budget)
	if p.Budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	for {
		token, err := p.Client.Token(ctx)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && !p.Now().Before(deadline) {
				return p.deadlineError()
			}
			return fmt.Errorf("token: %w", err)
		}
		if token != "" {
			status, resp, err := p.Client.Put(ctx, token, body)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return fmt.Errorf("publish request: %w", err)
				}
				if errors.Is(err, context.DeadlineExceeded) && !p.Now().Before(deadline) {
					return p.deadlineError()
				}
				if ctx.Err() != nil && !p.Now().Before(deadline) {
					return p.deadlineError()
				}
				if ctx.Err() != nil {
					return fmt.Errorf("publish request: %w", err)
				}
				// Transient transport or per-request timeout error while budget remains: retry below.
			} else {
				switch {
				case status == 200 || status == 201 || status == 202:
					return nil
				case status == 429 || status >= 500:
					// transient: retry below
				case strings.HasPrefix(strings.TrimSpace(resp), "<"):
					// SCM still specialising (HTML page): retry below
				default:
					return fmt.Errorf("onedeploy failed with http %d: %s", status, truncate(redactQueryParams(resp), 2000))
				}
			}
		}
		if !p.Now().Before(deadline) {
			return p.deadlineError()
		}
		if err := sleepCtx(ctx, p.Sleep, p.Interval); err != nil {
			if errors.Is(err, context.DeadlineExceeded) && !p.Now().Before(deadline) {
				return p.deadlineError()
			}
			return err
		}
	}
}

func (p Publisher) deadlineError() error {
	if tc, ok := p.Client.(interface{ LastTokenError() error }); ok {
		if err := tc.LastTokenError(); err != nil {
			return fmt.Errorf("%w (last token error: %w)", ErrDeadline, err)
		}
	}
	return ErrDeadline
}

func redactQueryParams(s string) string {
	// Redact any query-string values (e.g. echoed SAS ?sv=...&sig=...) while preserving URL path/code.
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '?' {
			out.WriteByte('?')
			j := i + 1
			for j < len(s) && s[j] != '"' && s[j] != '\'' && s[j] != ' ' && s[j] != '\n' && s[j] != '\r' && s[j] != '	' && s[j] != '<' && s[j] != '>' {
				j++
			}
			if j > i+1 {
				out.WriteString("<redacted>")
			}
			i = j
			continue
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// RestartFunc restarts the EP1 app.
type RestartFunc func(ctx context.Context) error

// RestartEP1 restarts the app so it re-reads WEBSITE_RUN_FROM_PACKAGE. A failure is
// a warning: the apply continues and the hourly updater corrects the app.
func RestartEP1(ctx context.Context, restart RestartFunc) string {
	if e := restart(ctx); e != nil {
		return fmt.Sprintf("ep1 restart failed (%v); the app keeps its previous package until the hourly updater restarts it", e)
	}
	return ""
}
