package roledef

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v2"
)

// roleIDByName returns the GUID of a role definition with the given name.
func roleIDByName(index map[string]string, name string) (string, bool) {
	id, ok := index[name]
	return id, ok
}

// newRoleGUID returns a random RFC 4122 version 4 GUID for a new role definition.
func newRoleGUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// AzureRoles implements Roles on the ARM RoleDefinitions API for one subscription.
type AzureRoles struct {
	client *armauthorization.RoleDefinitionsClient
	scope  string
}

// NewAzureRoles builds the production role client for a subscription.
func NewAzureRoles(subscription string, cred azcore.TokenCredential, opts *arm.ClientOptions) (*AzureRoles, error) {
	c, err := armauthorization.NewRoleDefinitionsClient(cred, opts)
	if err != nil {
		return nil, err
	}
	return &AzureRoles{client: c, scope: "/subscriptions/" + subscription}, nil
}

func (a *AzureRoles) index(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	pager := a.client.NewListPager(a.scope, nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range page.Value {
			if r == nil || r.Name == nil || r.Properties == nil || r.Properties.RoleName == nil {
				continue
			}
			out[*r.Properties.RoleName] = *r.Name
		}
	}
	return out, nil
}

// Get reports whether a role with that name exists.
func (a *AzureRoles) Get(ctx context.Context, name string) (bool, error) {
	idx, err := a.index(ctx)
	if err != nil {
		return false, err
	}
	_, ok := roleIDByName(idx, name)
	return ok, nil
}

func (a *AzureRoles) put(ctx context.Context, id, name string, definition []byte) error {
	body, err := toSDKDefinition(definition, name)
	if err != nil {
		return err
	}
	_, err = a.client.CreateOrUpdate(ctx, a.scope, id, body, nil)
	return err
}

// Create writes a new role with a fresh GUID.
func (a *AzureRoles) Create(ctx context.Context, name string, definition []byte) error {
	return a.put(ctx, newRoleGUID(), name, definition)
}

// Update writes the existing role (found by name, so its GUID is kept).
func (a *AzureRoles) Update(ctx context.Context, name string, definition []byte) error {
	idx, err := a.index(ctx)
	if err != nil {
		return err
	}
	id, ok := roleIDByName(idx, name)
	if !ok {
		return fmt.Errorf("RoleDefinitionDoesNotExist: %s", name)
	}
	return a.put(ctx, id, name, definition)
}

// Delete removes the role by name.
func (a *AzureRoles) Delete(ctx context.Context, name string) error {
	idx, err := a.index(ctx)
	if err != nil {
		return err
	}
	id, ok := roleIDByName(idx, name)
	if !ok {
		return nil
	}
	_, err = a.client.Delete(ctx, a.scope, id, nil)
	return err
}
