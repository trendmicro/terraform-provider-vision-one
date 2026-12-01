package functiontriggers

import (
	"context"
	"strings"
)

// rgInfo is one resource group and its tags, as the discovery needs them.
type rgInfo struct {
	name string
	tags map[string]string
}

// appLister is the ARM listing the discovery needs. The production implementation wraps
// the ARM SDK pagers (resource groups by subscription; web apps by resource group).
type appLister interface {
	listRGs(ctx context.Context) ([]rgInfo, error)
	listApps(ctx context.Context, resourceGroup string) ([]string, error)
}

// ARMDiscovery implements Discovery.
type ARMDiscovery struct {
	lister appLister
}

// ResourceGroups returns the group names whose trend-micro-product tag equals the tag and
// whose name starts with the prefix.
func (d ARMDiscovery) ResourceGroups(ctx context.Context, _, tag, prefix string) ([]string, error) {
	rgs, err := d.lister.listRGs(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, rg := range rgs {
		if rg.tags["trend-micro-product"] == tag && strings.HasPrefix(rg.name, prefix) {
			out = append(out, rg.name)
		}
	}
	return out, nil
}

// FunctionApps returns the web app names in one resource group.
func (d ARMDiscovery) FunctionApps(ctx context.Context, _, resourceGroup string) ([]string, error) {
	return d.lister.listApps(ctx, resourceGroup)
}
