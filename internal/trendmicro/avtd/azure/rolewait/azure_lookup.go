package rolewait

import (
	"context"
	"fmt"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v2"
	"terraform-provider-vision-one/internal/trendmicro/avtd/azure/cloudcfg"
)

// roleNameFilter builds the OData filter for a role name, escaping single quotes.
func roleNameFilter(name string) string {
	return fmt.Sprintf("roleName eq '%s'", strings.ReplaceAll(name, "'", "''"))
}

// ListByName returns the role names that match name at scope. It is the single
// Azure call, injected so the lookup logic is testable without Azure.
type ListByName func(ctx context.Context, scope, name string) ([]string, error)

// AzureLookup reports whether a custom role is visible at a scope. An API error
// is returned, never reported as visible.
type AzureLookup struct {
	scope  string
	listBy ListByName
}

// NewAzureLookup builds a lookup over an injected role list call.
func NewAzureLookup(scope string, listBy ListByName) *AzureLookup {
	return &AzureLookup{scope: scope, listBy: listBy}
}

// Visible implements Lookup.
func (a *AzureLookup) Visible(ctx context.Context, name string) (bool, error) {
	names, err := a.listBy(ctx, a.scope, name)
	if err != nil {
		return false, err
	}
	for _, n := range names {
		if n == name {
			return true, nil
		}
	}
	return false, nil
}

// NewSDKListByName returns the production ListByName, backed by the Azure role
// definitions API (filter on roleName at the given scope).
func NewSDKListByName(subscriptionScope, environment string) (ListByName, error) {
	cred, err := cloudcfg.Credential(environment)
	if err != nil {
		return nil, fmt.Errorf("credential: %w", err)
	}
	opts, err := cloudcfg.ARMOptions(environment)
	if err != nil {
		return nil, err
	}
	client, err := armauthorization.NewRoleDefinitionsClient(cred, opts)
	if err != nil {
		return nil, fmt.Errorf("role definitions client: %w", err)
	}
	return func(ctx context.Context, scope, name string) ([]string, error) {
		filter := roleNameFilter(name)
		pager := client.NewListPager(scope, &armauthorization.RoleDefinitionsClientListOptions{Filter: to.Ptr(filter)})
		var names []string
		for pager.More() {
			page, err := pager.NextPage(ctx)
			if err != nil {
				return nil, err
			}
			for _, rd := range page.Value {
				if rd.Properties != nil && rd.Properties.RoleName != nil {
					names = append(names, *rd.Properties.RoleName)
				}
			}
		}
		return names, nil
	}, nil
}
