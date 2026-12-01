package roledef

import (
	"context"
	"errors"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// parseImportID splits "subscription|name" or "subscription|name|environment".
func parseImportID(id string) (subscription, name, env string, err error) {
	parts := strings.Split(id, "|")
	if (len(parts) != 2 && len(parts) != 3) || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", "", "", errors.New("import id must be subscription|role-name or subscription|role-name|environment")
	}
	env = "public"
	if len(parts) == 3 {
		env = strings.TrimSpace(parts[2])
		if env == "" {
			return "", "", "", errors.New("import id environment cannot be empty")
		}
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), env, nil
}

// ImportState adopts an existing role: the id is "subscription|name" (or
// "subscription|name|environment" for China), and the rest of the state comes from
// the configuration on the next plan.
func (r *RoleDefinitionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	sub, name, env, err := parseImportID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("subscription_id"), types.StringValue(sub))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), types.StringValue(name))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("azure_environment"), types.StringValue(env))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(sub+"|"+name))...)
}
