package publish

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// DefaultSCMTimeout bounds a single onedeploy PUT attempt so a hung SCM socket cannot
// block indefinitely past the publish budget.
const DefaultSCMTimeout = 90 * time.Second

// TokenSource is the subset of azcore's credential the adapter needs.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// AzureClient implements Client against the SCM onedeploy endpoint. A token error is
// reported as "" (not yet available, retry), because the az token cache is not
// concurrency-safe and several publishes can race. The last token error is retained
// so a deadline timeout can surface the underlying credential failure.
type AzureClient struct {
	creds        TokenSource
	url          string
	http         *http.Client
	lastTokenErr error
}

// NewAzureClient builds the adapter. url is the full onedeploy URL.
func NewAzureClient(creds TokenSource, url string) *AzureClient {
	return &AzureClient{creds: creds, url: url, http: &http.Client{Timeout: DefaultSCMTimeout}}
}

// Token returns an access token, or "" when none is available yet.
// Context cancellation is preserved so a canceled apply stops immediately.
func (c *AzureClient) Token(ctx context.Context) (string, error) {
	tok, err := c.creds.Token(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		c.lastTokenErr = err
		return "", nil
	}
	c.lastTokenErr = nil
	return tok, nil
}

// LastTokenError returns the most recent non-cancellation token acquisition error, if any.
func (c *AzureClient) LastTokenError() error {
	return c.lastTokenErr
}

// Put sends the publish request with a bearer token.
func (c *AzureClient) Put(ctx context.Context, token string, body []byte) (status int, respBody string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.url, bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("publish request: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, string(b), nil
}
