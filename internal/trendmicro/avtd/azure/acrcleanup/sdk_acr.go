package acrcleanup

import (
	"context"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerregistry/armcontainerregistry"
)

// sdkACR implements ACR with the ARM container registry SDK.
type sdkACR struct {
	registries *armcontainerregistry.RegistriesClient
	tokens     *armcontainerregistry.TokensClient
	resGroup   map[string]string // registry name -> resource group (from the list)
	location   map[string]string // registry name -> location
}

// NewSDKACR builds the production ACR client for one subscription.
func NewSDKACR(subscription string, cred azcore.TokenCredential, opts *arm.ClientOptions) (ACR, error) {
	reg, err := armcontainerregistry.NewRegistriesClient(subscription, cred, opts)
	if err != nil {
		return nil, err
	}
	tok, err := armcontainerregistry.NewTokensClient(subscription, cred, opts)
	if err != nil {
		return nil, err
	}
	return &sdkACR{registries: reg, tokens: tok, resGroup: map[string]string{}, location: map[string]string{}}, nil
}

func (s *sdkACR) ListRegistries(ctx context.Context, location string) ([]string, error) {
	var out []string
	pager := s.registries.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range page.Value {
			if r == nil || r.Name == nil || r.Location == nil {
				continue
			}
			// The script matches the location with an exact, case-sensitive compare.
			if *r.Location != location {
				continue
			}
			s.location[*r.Name] = *r.Location
			if r.ID != nil {
				s.resGroup[*r.Name] = resourceGroupOf(*r.ID)
			}
			out = append(out, *r.Name)
		}
	}
	return out, nil
}

func (s *sdkACR) ListTokens(ctx context.Context, registry string) ([]string, error) {
	var out []string
	pager := s.tokens.NewListPager(s.resGroup[registry], registry, nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, t := range page.Value {
			if t != nil && t.Name != nil {
				out = append(out, *t.Name)
			}
		}
	}
	return out, nil
}

func (s *sdkACR) DeleteToken(ctx context.Context, registry, token string) error {
	poller, err := s.tokens.BeginDelete(ctx, s.resGroup[registry], registry, token, nil)
	if err != nil {
		return err
	}
	_, err = poller.PollUntilDone(ctx, nil)
	return err
}

// resourceGroupOf reads the resource group out of an ARM resource id.
func resourceGroupOf(id string) string {
	parts := strings.Split(id, "/")
	for i := 0; i+1 < len(parts); i++ {
		if strings.EqualFold(parts[i], "resourceGroups") {
			return parts[i+1]
		}
	}
	return ""
}
