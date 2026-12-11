package legacyplan

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v4"
)

type sdkPlans struct {
	plans *armappservice.PlansClient
}

// NewSDKPlans builds the production client for one subscription.
func NewSDKPlans(subscription string, cred azcore.TokenCredential, opts *arm.ClientOptions) (Plans, error) {
	c, err := armappservice.NewPlansClient(subscription, cred, opts)
	if err != nil {
		return nil, err
	}
	return &sdkPlans{plans: c}, nil
}

func (s *sdkPlans) Get(ctx context.Context, resourceGroup, name string) (skuName string, found bool, err error) {
	resp, err := s.plans.Get(ctx, resourceGroup, name, nil)
	if err != nil {
		if hasStatus(err, http.StatusNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	// App Service has answered a missing plan with 200 and an empty body.
	if resp.ID == nil {
		return "", false, nil
	}
	sku := ""
	if resp.SKU != nil && resp.SKU.Name != nil {
		sku = *resp.SKU.Name
	}
	return sku, true, nil
}

func (s *sdkPlans) ListApps(ctx context.Context, resourceGroup, name string) ([]string, error) {
	var out []string
	pager := s.plans.NewListWebAppsPager(resourceGroup, name, nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			if hasStatus(err, http.StatusNotFound) {
				return nil, nil
			}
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

func (s *sdkPlans) Delete(ctx context.Context, resourceGroup, name string) error {
	_, err := s.plans.Delete(ctx, resourceGroup, name, nil)
	if err == nil || hasStatus(err, http.StatusNotFound) {
		return nil
	}
	if hasStatus(err, http.StatusConflict) {
		return fmt.Errorf("%w: %v", ErrPlanHasApps, err)
	}
	return err
}

func hasStatus(err error, status int) bool {
	var re *azcore.ResponseError
	return errors.As(err, &re) && re.StatusCode == status
}
