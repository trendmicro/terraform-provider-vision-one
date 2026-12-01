package cloudcfg

import (
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
)

// ManagementEndpoint returns the Azure Resource Manager endpoint for the environment
// (https://management.azure.com for public, the China host for china), with any trailing
// slash trimmed so callers can concatenate resource IDs and "/.default" directly.
func ManagementEndpoint(environment string) (string, error) {
	c, err := ConfigFor(environment)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(c.Services[cloud.ResourceManager].Endpoint, "/"), nil
}
