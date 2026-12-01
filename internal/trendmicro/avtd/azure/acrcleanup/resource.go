package acrcleanup

import (
	"context"
	"strings"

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

// ACRCleanupResource is visionone_azure_avtd_acr_cleanup. It does nothing on create; on
// destroy it deletes the sentry pull tokens in the location's registries.
// A failed delete is a warning and never blocks the uninstall.
type ACRCleanupResource struct {
	NewACR func(subscription, environment string) (ACR, error)
}

var _ resource.Resource = &ACRCleanupResource{}

// NewACRCleanupResource is registered in the provider. Production uses the ARM registry SDK
// with the default Azure credential.
func NewACRCleanupResource() resource.Resource {
	return &ACRCleanupResource{NewACR: func(sub, environment string) (ACR, error) {
		cred, err := cloudcfg.Credential(environment)
		if err != nil {
			return nil, err
		}
		opts, err := cloudcfg.ARMOptions(environment)
		if err != nil {
			return nil, err
		}
		return NewSDKACR(sub, cred, opts)
	}}
}

type acrCleanupModel struct {
	ID               types.String `tfsdk:"id"`
	SubscriptionID   types.String `tfsdk:"subscription_id"`
	Prefix           types.String `tfsdk:"resource_prefix"`
	AzureEnvironment types.String `tfsdk:"azure_environment"`
	Location         types.String `tfsdk:"location"`
}

func (r *ACRCleanupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_acr_cleanup"
}

func (r *ACRCleanupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Deletes the sentry pull tokens from the location's container registries on uninstall. Non-blocking.",
		Attributes: map[string]schema.Attribute{
			"id":                schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"subscription_id":   schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"resource_prefix":   schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Description: "Only the sentry pull token named `trendmicrotoken<resource_prefix>` is deleted."},
			"location":          schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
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

// destroy runs the cleanup and records its failures as warnings. It returns false only
// when the registry client cannot be built at all (also a warning, never an error).
func (r *ACRCleanupResource) destroy(ctx context.Context, m *acrCleanupModel, diags *diag.Diagnostics) bool {
	client, err := r.NewACR(m.SubscriptionID.ValueString(), m.environment())
	if err != nil {
		diags.AddWarning("ACR cleanup skipped", "could not build the registry client: "+err.Error())
		return false
	}
	res := Cleanup{ACR: client, Prefix: m.Prefix.ValueString(), Location: m.Location.ValueString()}.Run(ctx)
	if len(res.Failures) > 0 {
		diags.AddWarning("ACR cleanup incomplete (uninstall continues)", strings.Join(res.Failures, "\n"))
	}
	return true
}

func (r *ACRCleanupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m acrCleanupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.ID = types.StringValue(m.SubscriptionID.ValueString() + "|" + m.Location.ValueString())
	m.AzureEnvironment = types.StringValue(m.environment())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *ACRCleanupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m acrCleanupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *ACRCleanupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m acrCleanupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.ID = types.StringValue(m.SubscriptionID.ValueString() + "|" + m.Location.ValueString())
	m.AzureEnvironment = types.StringValue(m.environment())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *ACRCleanupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m acrCleanupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.destroy(ctx, &m, &resp.Diagnostics)
}

// environment is the model's azure_environment, defaulting to public when unset.
func (m *acrCleanupModel) environment() string {
	if m.AzureEnvironment.IsNull() || m.AzureEnvironment.IsUnknown() || m.AzureEnvironment.ValueString() == "" {
		return "public"
	}
	return m.AzureEnvironment.ValueString()
}
