package functiontriggers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultSyncHTTPTimeout bounds a single ARM or function-host request during trigger sync.
const DefaultSyncHTTPTimeout = 120 * time.Second
var defaultSyncHTTPClient = &http.Client{Timeout: DefaultSyncHTTPTimeout}

// TokenSource returns a bearer token for the ARM API.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// HTTPAzure is the production Azure client. It uses the ARM REST API for the sync and the
// host key list, and a direct HTTPS call to the function host for invoke.
type HTTPAzure struct {
	Token        TokenSource
	ARMEndpoint  string // e.g. https://management.azure.com (sovereign clouds differ)
	HostSuffix   string // e.g. azurewebsites.net
	Subscription string
	Client       *http.Client
	// URLFor returns the base URL of an app's host. Default: https://<app>.<HostSuffix>.
	URLFor func(app string) string
}

const armAPIVersion = "2024-04-01"

func (c *HTTPAzure) httpClient() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return defaultSyncHTTPClient
}

// Preflight fetches a token once.
func (c *HTTPAzure) Preflight(ctx context.Context) error {
	_, err := c.Token.Token(ctx)
	return err
}

func (c *HTTPAzure) siteURL(resourceGroup, app, suffix string) string {
	return fmt.Sprintf("%s/subscriptions/%s/resourceGroups/%s/providers/Microsoft.Web/sites/%s%s?api-version=%s",
		strings.TrimSuffix(c.ARMEndpoint, "/"), c.Subscription, resourceGroup, app, suffix, armAPIVersion)
}

func (c *HTTPAzure) do(ctx context.Context, method, url string, body []byte, headers map[string]string) (respBody []byte, status int, err error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return b, resp.StatusCode, nil
}

// bearer adds the ARM token. The token is never included in an error message.
func (c *HTTPAzure) bearer(ctx context.Context) (map[string]string, error) {
	tok, err := c.Token.Token(ctx)
	if err != nil {
		return nil, errors.New("token: " + err.Error())
	}
	return map[string]string{"Authorization": "Bearer " + tok}, nil
}

// SyncTriggers POSTs syncfunctiontriggers for one app (timeout 120 s per try).
func (c *HTTPAzure) SyncTriggers(ctx context.Context, app, resourceGroup string) error {
	h, err := c.bearer(ctx)
	if err != nil {
		return err
	}
	_, status, err := c.do(ctx, http.MethodPost, c.siteURL(resourceGroup, app, "/syncfunctiontriggers"), nil, h)
	if err != nil {
		return err
	}
	if status < 200 || status > 299 {
		return fmt.Errorf("syncfunctiontriggers HTTP %d", status)
	}
	return nil
}

// MasterKey reads the host master key (POST host/default/listkeys).
func (c *HTTPAzure) MasterKey(ctx context.Context, app, resourceGroup string) (string, error) {
	h, err := c.bearer(ctx)
	if err != nil {
		return "", err
	}
	b, status, err := c.do(ctx, http.MethodPost, c.siteURL(resourceGroup, app, "/host/default/listkeys"), nil, h)
	if err != nil {
		return "", err
	}
	if status < 200 || status > 299 {
		return "", fmt.Errorf("listkeys HTTP %d", status)
	}
	var out struct {
		MasterKey string `json:"masterKey"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", errors.New("listkeys: unreadable response")
	}
	return out.MasterKey, nil
}

// Invoke POSTs one function on the app's host with the master key and an empty JSON body.
// The key is sent in x-functions-key and never in an error message.
func (c *HTTPAzure) Invoke(ctx context.Context, app, function, key string) error {
	base := ""
	if c.URLFor != nil {
		base = c.URLFor(app)
	} else {
		base = "https://" + app + "." + c.HostSuffix
	}
	url := base + "/admin/functions/" + function
	headers := map[string]string{"Content-Type": "application/json", "x-functions-key": key}
	_, status, err := c.do(ctx, http.MethodPost, url, []byte("{}"), headers)
	if err != nil {
		return err
	}
	if status < 200 || status > 299 {
		return fmt.Errorf("invoke %s HTTP %d", function, status)
	}
	return nil
}
