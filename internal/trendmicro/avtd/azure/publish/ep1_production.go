package publish

import (
	"context"
	"fmt"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v4"
	"terraform-provider-vision-one/internal/trendmicro/avtd/azure/cloudcfg"
)

// subscriptionOf returns the subscription id from an ARM resource id
// (/subscriptions/<id>/resourceGroups/...).
func subscriptionOf(resourceID string) (string, error) {
	parts := strings.Split(strings.Trim(resourceID, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if strings.EqualFold(parts[i], "subscriptions") {
			return parts[i+1], nil
		}
	}
	return "", fmt.Errorf("no subscription in resource id %q", resourceID)
}

// productionRestart restarts the app with the App Service API and the provider's
// Azure credential. The subscription is taken from the app's resource id.
func productionRestart(ctx context.Context, appID, app, resourceGroup, environment string) error {
	sub, err := subscriptionOf(appID)
	if err != nil {
		return err
	}
	cred, err := cloudcfg.Credential(environment)
	if err != nil {
		return err
	}
	opts, err := cloudcfg.ARMOptions(environment)
	if err != nil {
		return err
	}
	client, err := armappservice.NewWebAppsClient(sub, cred, opts)
	if err != nil {
		return err
	}
	_, err = client.Restart(ctx, resourceGroup, app, nil)
	return err
}
