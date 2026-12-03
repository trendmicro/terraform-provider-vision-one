package rolewait

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// RoleWaitResource is visionone_azure_avtd_role_wait. It waits for the custom
// roles to become visible in the RBAC catalog, then proceeds: it never fails the
// apply for a role that stays invisible (current stack behaviour). A still-missing
// role is recorded in warning and logged.
type RoleWaitResource struct {
	// NewLookup builds the Azure lookup for a scope. Injected for tests.
	NewLookup func(scope, environment string) (Lookup, error)
	Opts      WaitOptions
}

var _ resource.Resource = &RoleWaitResource{}

// NewRoleWaitResource is registered in the provider. Production uses the Azure
// lookup and the 5-minute bound.
func NewRoleWaitResource() resource.Resource {
	return &RoleWaitResource{
		NewLookup: func(scope, environment string) (Lookup, error) {
			list, err := NewSDKListByName(scope, environment)
			if err != nil {
				return nil, err
			}
			return NewAzureLookup(scope, list), nil
		},
		Opts: DefaultWaitOptions(),
	}
}

type roleWaitModel struct {
	ID               types.String `tfsdk:"id"`
	Roles            types.List   `tfsdk:"roles"`
	Scope            types.String `tfsdk:"scope"`
	Warning          types.String `tfsdk:"warning"`
	AzureEnvironment types.String `tfsdk:"azure_environment"`
}

func (r *RoleWaitResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_role_wait"
}

func (r *RoleWaitResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Waits for custom roles to be visible, then proceeds after the bound (about 5 minutes). Never fails the apply for an invisible role; it records a warning.",
		Attributes: map[string]schema.Attribute{
			"id":                schema.StringAttribute{Computed: true, Description: "Scope and role list."},
			"roles":             schema.ListAttribute{ElementType: types.StringType, Required: true, Description: "Custom role names to wait for."},
			"scope":             schema.StringAttribute{Required: true, Description: "Scope to look the roles up at, for example /subscriptions/<id>."},
			"warning":           schema.StringAttribute{Computed: true, Description: "Empty when every role was visible; otherwise the roles that were still missing after the bound."},
			"azure_environment": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("public"),
				Validators:  []validator.String{stringvalidator.OneOf("public", "china")},
				Description: "Azure cloud: \"public\" (default) or \"china\".",
			},
		},
	}
}

func (r *RoleWaitResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m roleWaitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var roles []string
	resp.Diagnostics.Append(m.Roles.ElementsAs(ctx, &roles, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lookup, err := r.NewLookup(m.Scope.ValueString(), m.environment())
	if err != nil {
		resp.Diagnostics.AddError("Role lookup setup failed", err.Error())
		return
	}
	res, err := WaitForRoles(ctx, lookup, roles, r.Opts)
	if err != nil {
		resp.Diagnostics.AddError("Role wait cancelled", err.Error())
		return
	}
	m.Warning = types.StringValue(res.Warning)
	if res.Warning != "" {
		tflog.Warn(ctx, "[AVTD role wait] "+res.Warning)
	} else {
		tflog.Info(ctx, fmt.Sprintf("[AVTD role wait] all %d roles visible", len(roles)))
	}
	m.ID = types.StringValue(m.Scope.ValueString() + "|" + strings.Join(roles, ","))
	m.AzureEnvironment = types.StringValue(m.environment())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Read checks whether every awaited custom role is currently visible in the
// RBAC catalog. If any role is missing (for example after out-of-band deletion),
// the resource is removed from state so the next apply waits for propagation
// after recreation.
func (r *RoleWaitResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m roleWaitModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.NewLookup != nil && !m.Scope.IsNull() && !m.Scope.IsUnknown() && m.Scope.ValueString() != "" && !m.Roles.IsNull() && !m.Roles.IsUnknown() {
		var roles []string
		resp.Diagnostics.Append(m.Roles.ElementsAs(ctx, &roles, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if len(roles) > 0 {
			lookup, err := r.NewLookup(m.Scope.ValueString(), m.environment())
			if err != nil {
				resp.Diagnostics.AddError("Role wait read failed", fmt.Sprintf("role lookup setup: %s", err.Error()))
				return
			}
			for _, role := range roles {
				visible, err := lookup.Visible(ctx, role)
				if err != nil {
					resp.Diagnostics.AddError("Role wait read failed", fmt.Sprintf("check role %s: %s", role, err.Error()))
					return
				}
				if !visible {
					resp.State.RemoveResource(ctx)
					return
				}
			}
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *RoleWaitResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	cr := &resource.CreateResponse{State: resp.State}
	r.Create(ctx, resource.CreateRequest{Plan: req.Plan}, cr)
	resp.Diagnostics.Append(cr.Diagnostics...)
	resp.State = cr.State
}

// Delete removes nothing in Azure.
func (r *RoleWaitResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// environment is the model's azure_environment, defaulting to public when unset.
func (m *roleWaitModel) environment() string {
	if m.AzureEnvironment.IsNull() || m.AzureEnvironment.IsUnknown() || m.AzureEnvironment.ValueString() == "" {
		return "public"
	}
	return m.AzureEnvironment.ValueString()
}
