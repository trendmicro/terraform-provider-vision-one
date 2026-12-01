package functiontriggers

import (
	"context"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v4"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
)

// sdkLister lists resource groups and web apps through the ARM SDK. It is the only code
// here that talks to Azure directly for discovery; the mapping is in discovery_client.go.
type sdkLister struct {
	subscription string
	groups       *armresources.ResourceGroupsClient
	webApps      *armappservice.WebAppsClient
}

func newSDKLister(subscription string, cred azcore.TokenCredential, opts *arm.ClientOptions) (*sdkLister, error) {
	g, err := armresources.NewResourceGroupsClient(subscription, cred, opts)
	if err != nil {
		return nil, err
	}
	w, err := armappservice.NewWebAppsClient(subscription, cred, opts)
	if err != nil {
		return nil, err
	}
	return &sdkLister{subscription: subscription, groups: g, webApps: w}, nil
}

func (s *sdkLister) listRGs(ctx context.Context) ([]rgInfo, error) {
	var out []rgInfo
	pager := s.groups.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, rg := range page.Value {
			if rg == nil || rg.Name == nil {
				continue
			}
			tags := map[string]string{}
			for k, v := range rg.Tags {
				if v != nil {
					tags[k] = *v
				}
			}
			out = append(out, rgInfo{name: *rg.Name, tags: tags})
		}
	}
	return out, nil
}

func (s *sdkLister) listApps(ctx context.Context, resourceGroup string) ([]string, error) {
	var out []string
	pager := s.webApps.NewListByResourceGroupPager(resourceGroup, nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, site := range page.Value {
			if site != nil && site.Name != nil {
				out = append(out, *site.Name)
			}
		}
	}
	return out, nil
}
