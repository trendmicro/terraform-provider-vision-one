package publish

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"terraform-provider-vision-one/internal/trendmicro/avtd/azure/cloudcfg"
)

const armFunctionsAPIVersion = "2023-12-01"

// DefaultDeploymentCheckTimeout bounds the ARM GET .../functions check used during Read.
const DefaultDeploymentCheckTimeout = 30 * time.Second

var defaultDeploymentCheckHTTP = &http.Client{Timeout: DefaultDeploymentCheckTimeout}

// productionPublisher builds the publisher for one app: the provider's Azure
// credential, the management-plane onedeploy URL, and the production bounds
// (480 s budget, 20 s interval).
func productionPublisher(functionAppID, environment string) (Publisher, error) {
	cred, err := cloudcfg.Credential(environment)
	if err != nil {
		return Publisher{}, fmt.Errorf("credential: %w", err)
	}
	mgmt, err := cloudcfg.ManagementEndpoint(environment)
	if err != nil {
		return Publisher{}, err
	}
	mgmt = strings.TrimRight(mgmt, "/")
	url := fmt.Sprintf("%s%s/extensions/onedeploy?api-version=2023-12-01", mgmt, functionAppID)
	ts := tokenFunc(func(ctx context.Context) (string, error) {
		tok, err := cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{mgmt + "/.default"}})
		if err != nil {
			return "", err
		}
		return tok.Token, nil
	})
	return DefaultPublisher(NewAzureClient(ts, url)), nil
}

// tokenFunc adapts a function to TokenSource.
type tokenFunc func(ctx context.Context) (string, error)

func (f tokenFunc) Token(ctx context.Context) (string, error) { return f(ctx) }

// productionHasDeployment queries ARM for the function app's functions list.
// A 404 (app or resource group missing) or an empty functions list (newly recreated
// empty app) returns false so Terraform plans a republish.
func productionHasDeployment(ctx context.Context, functionAppID, environment string) (bool, error) {
	cred, err := cloudcfg.Credential(environment)
	if err != nil {
		return false, fmt.Errorf("credential: %w", err)
	}
	mgmt, err := cloudcfg.ManagementEndpoint(environment)
	if err != nil {
		return false, err
	}
	mgmt = strings.TrimRight(mgmt, "/")
	ts := tokenFunc(func(ctx context.Context) (string, error) {
		tok, err := cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{mgmt + "/.default"}})
		if err != nil {
			return "", err
		}
		return tok.Token, nil
	})
	return checkAppHasFunctions(ctx, defaultDeploymentCheckHTTP, ts, mgmt, functionAppID)
}

func checkAppHasFunctions(ctx context.Context, httpClient *http.Client, ts TokenSource, mgmtEndpoint, functionAppID string) (bool, error) {
	tok, err := ts.Token(ctx)
	if err != nil {
		return false, fmt.Errorf("token: %w", err)
	}
	url := fmt.Sprintf("%s%s/functions?api-version=%s", strings.TrimRight(mgmtEndpoint, "/"), functionAppID, armFunctionsAPIVersion)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := httpClient.Do(req) //nolint:gosec // G704: URL is built from validated ARM endpoint + functionAppID
	if err != nil {
		return false, fmt.Errorf("list functions: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return false, fmt.Errorf("list functions HTTP %d: %s", resp.StatusCode, truncate(string(b), 500))
	}
	var out struct {
		Value []json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return false, fmt.Errorf("parse functions list: %w", err)
	}
	return len(out.Value) > 0, nil
}
