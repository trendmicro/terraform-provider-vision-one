// Package cloudcfg selects the Azure cloud for every Azure client the AVTD resources build.
// It follows the azurerm provider's environment input: "public" (default) or "china".
package cloudcfg

import (
	"fmt"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
)

// ConfigFor maps the environment name to the SDK cloud configuration. An empty name is the
// public cloud. An unknown name is an error, never a silent public default.
func ConfigFor(environment string) (cloud.Configuration, error) {
	switch strings.ToLower(strings.TrimSpace(environment)) {
	case "", "public":
		return cloud.AzurePublic, nil
	case "china":
		return cloud.AzureChina, nil
	default:
		return cloud.Configuration{}, fmt.Errorf("azure_environment must be \"public\" or \"china\", got %q", environment)
	}
}

// ARMOptions returns the ARM client options for the environment.
func ARMOptions(environment string) (*arm.ClientOptions, error) {
	c, err := ConfigFor(environment)
	if err != nil {
		return nil, err
	}
	return &arm.ClientOptions{ClientOptions: azcore.ClientOptions{Cloud: c}}, nil
}

// Credential returns a DefaultAzureCredential that authenticates against the environment's
// authority (login.chinacloudapi.cn for China).
func Credential(environment string) (*azidentity.DefaultAzureCredential, error) {
	c, err := ConfigFor(environment)
	if err != nil {
		return nil, err
	}
	return azidentity.NewDefaultAzureCredential(&azidentity.DefaultAzureCredentialOptions{
		ClientOptions: azcore.ClientOptions{Cloud: c},
	})
}
