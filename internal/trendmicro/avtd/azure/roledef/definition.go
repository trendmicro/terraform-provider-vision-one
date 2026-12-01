package roledef

import (
	"encoding/json"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v2"
)

// roleJSON is the role definition JSON schema: Name, IsCustom,
// Description, Actions, NotActions, AssignableScopes.
type stackRoleJSON struct {
	Name             string   `json:"Name"`
	IsCustom         bool     `json:"IsCustom"`
	Description      string   `json:"Description"`
	Actions          []string `json:"Actions"`
	NotActions       []string `json:"NotActions"`
	AssignableScopes []string `json:"AssignableScopes"`
}

// toSDKDefinition maps the role definition JSON onto the ARM role definition. Actions go into
// Permissions, the name into RoleName, and a custom role gets RoleType "CustomRole".
// When expectedName is non-empty, the JSON Name must match it (or be empty, in which case
// expectedName is used as RoleName).
func toSDKDefinition(raw []byte, expectedName ...string) (armauthorization.RoleDefinition, error) {
	var s stackRoleJSON
	if err := json.Unmarshal(raw, &s); err != nil {
		return armauthorization.RoleDefinition{}, fmt.Errorf("role definition: %w", err)
	}
	want := ""
	if len(expectedName) > 0 {
		want = expectedName[0]
	}
	if want != "" && s.Name != "" && s.Name != want {
		return armauthorization.RoleDefinition{}, fmt.Errorf("role definition Name %q does not match resource name %q", s.Name, want)
	}
	actions := make([]*string, 0, len(s.Actions))
	for i := range s.Actions {
		actions = append(actions, &s.Actions[i])
	}
	notActions := make([]*string, 0, len(s.NotActions))
	for i := range s.NotActions {
		notActions = append(notActions, &s.NotActions[i])
	}
	scopes := make([]*string, 0, len(s.AssignableScopes))
	for i := range s.AssignableScopes {
		scopes = append(scopes, &s.AssignableScopes[i])
	}
	roleType := "BuiltInRole"
	if s.IsCustom {
		roleType = "CustomRole"
	}
	name := s.Name
	if name == "" {
		name = want
	}
	desc := s.Description
	return armauthorization.RoleDefinition{
		Properties: &armauthorization.RoleDefinitionProperties{
			RoleName:         &name,
			Description:      &desc,
			RoleType:         &roleType,
			Permissions:      []*armauthorization.Permission{{Actions: actions, NotActions: notActions}},
			AssignableScopes: scopes,
		},
	}, nil
}
