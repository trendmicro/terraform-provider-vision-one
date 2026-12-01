package publish

import (
	"context"
	"fmt"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"terraform-provider-vision-one/internal/trendmicro/avtd/azure/cloudcfg"
)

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
