package roledef

import (
	"context"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"terraform-provider-vision-one/internal/trendmicro/avtd/azure/cloudcfg"
)

// RoleDefinitionResource is visionone_azure_avtd_role_definition: one AVTD custom role,
// kept in place. A change to the definition updates it; it is never deleted by a change.
type RoleDefinitionResource struct {
	NewRoles func(subscription, environment string) (Roles, error)
	Sleep    func(time.Duration)
}

var _ resource.Resource = &RoleDefinitionResource{}

// NewRoleDefinitionResource is registered in the provider.
func NewRoleDefinitionResource() resource.Resource {
	return &RoleDefinitionResource{
		NewRoles: func(sub, env string) (Roles, error) {
			cred, err := cloudcfg.Credential(env)
			if err != nil {
				return nil, err
			}
			opts, err := cloudcfg.ARMOptions(env)
			if err != nil {
				return nil, err
			}
			return NewAzureRoles(sub, cred, opts)
		},
	}
}

type roleDefinitionModel struct {
	ID               types.String `tfsdk:"id"`
	SubscriptionID   types.String `tfsdk:"subscription_id"`
	Name             types.String `tfsdk:"name"`
	Definition       types.String `tfsdk:"definition"`
	AzureEnvironment types.String `tfsdk:"azure_environment"`
}

func (r *RoleDefinitionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_role_definition"
}

func (r *RoleDefinitionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A custom AVTD role definition, created or updated in place. Destroy deletes it by name.",
		Attributes: map[string]schema.Attribute{
			"id":                schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"subscription_id":   schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"name":              schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Description: "Role name (stable; a change replaces it)."},
			"definition":        schema.StringAttribute{Required: true, Description: "Role definition JSON (Name, IsCustom, Description, Actions, NotActions, AssignableScopes)."},
			"azure_environment": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("public"),
				Validators:  []validator.String{stringvalidator.OneOf("public", "china")},
				Description: "Azure cloud: \"public\" (default) or \"china\". Selects the cloud for the role client.",
			},
		},
	}
}

func (r *RoleDefinitionResource) ensureOf(m *roleDefinitionModel) Ensure {
	return Ensure{
		Name:        m.Name.ValueString(),
		Definition:  []byte(m.Definition.ValueString()),
		RetryDelay:  15 * time.Second,
		MaxAttempts: 8,
		Buffer:      60 * time.Second,
		Sleep:       r.Sleep,
	}
}

// ensure creates or updates the role. It returns false with an error diagnostic on failure.
func (r *RoleDefinitionResource) ensure(ctx context.Context, m *roleDefinitionModel, diags *diag.Diagnostics) bool {
	roles, err := r.NewRoles(m.SubscriptionID.ValueString(), m.environment())
	if err != nil {
		diags.AddError("Role client", err.Error())
		return false
	}
	e := r.ensureOf(m)
	e.Roles = roles
	if err := e.Run(ctx); err != nil {
		diags.AddError("Role definition", err.Error())
		return false
	}
	m.ID = types.StringValue(m.SubscriptionID.ValueString() + "|" + m.Name.ValueString())
	m.AzureEnvironment = types.StringValue(m.environment())
	return true
}

// found reports whether the role exists in Azure now.
func (r *RoleDefinitionResource) found(ctx context.Context, m *roleDefinitionModel) (bool, error) {
	roles, err := r.NewRoles(m.SubscriptionID.ValueString(), m.environment())
	if err != nil {
		return false, err
	}
	return roles.Get(ctx, m.Name.ValueString())
}

// destroy deletes the role by name.
func (r *RoleDefinitionResource) destroy(ctx context.Context, m *roleDefinitionModel, diags *diag.Diagnostics) bool {
	roles, err := r.NewRoles(m.SubscriptionID.ValueString(), m.environment())
	if err != nil {
		diags.AddError("Role client", err.Error())
		return false
	}
	if err := (Ensure{Roles: roles, Name: m.Name.ValueString()}).Destroy(ctx); err != nil {
		diags.AddError("Role delete failed", strings.TrimSpace(err.Error()))
		return false
	}
	return true
}

func (r *RoleDefinitionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m roleDefinitionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.ensure(ctx, &m, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	}
}

func (r *RoleDefinitionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m roleDefinitionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ok, err := r.found(ctx, &m)
	if err != nil {
		resp.Diagnostics.AddError("Role read", err.Error())
		return
	}
	if !ok {
		// Gone from Azure: drop it from state so the next apply recreates it.
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *RoleDefinitionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m roleDefinitionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.ensure(ctx, &m, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	}
}

func (r *RoleDefinitionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m roleDefinitionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.destroy(ctx, &m, &resp.Diagnostics)
}

// environment is the model's azure_environment, defaulting to public when unset.
func (m *roleDefinitionModel) environment() string {
	if m.AzureEnvironment.IsNull() || m.AzureEnvironment.IsUnknown() || m.AzureEnvironment.ValueString() == "" {
		return "public"
	}
	return m.AzureEnvironment.ValueString()
}
