package publish

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// EP1RestartFunc restarts an app (name, resource group). Production uses the App
// Service API (WebAppsClient.Restart).
type EP1RestartFunc func(ctx context.Context, appID, app, resourceGroup, environment string) error

// EP1RestartResource is visionone_azure_avtd_ep1_restart: it restarts an EP1 app so
// the platform re-reads WEBSITE_RUN_FROM_PACKAGE after a package change. A failed
// restart is a warning, not an error: the hourly updater corrects the app.
type EP1RestartResource struct {
	Restart EP1RestartFunc
}

var _ resource.Resource = &EP1RestartResource{}

// NewEP1RestartResource is registered in the provider.
func NewEP1RestartResource() resource.Resource {
	return &EP1RestartResource{Restart: productionRestart}
}

type ep1Model struct {
	ID               types.String `tfsdk:"id"`
	FunctionAppID    types.String `tfsdk:"function_app_id"`
	FunctionAppName  types.String `tfsdk:"function_app_name"`
	ResourceGroup    types.String `tfsdk:"resource_group"`
	Trigger          types.String `tfsdk:"trigger"`
	Warning          types.String `tfsdk:"warning"`
	AzureEnvironment types.String `tfsdk:"azure_environment"`
}

func (r *EP1RestartResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_ep1_restart"
}

func (r *EP1RestartResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Restarts an EP1 function app after its package changes. A failed restart is a warning, not an error.",
		Attributes: map[string]schema.Attribute{
			"id":                schema.StringAttribute{Computed: true, Description: "function app id."},
			"function_app_id":   schema.StringAttribute{Required: true, Description: "Resource id of the EP1 app."},
			"function_app_name": schema.StringAttribute{Required: true, Description: "Name of the EP1 app."},
			"resource_group":    schema.StringAttribute{Required: true, Description: "Resource group of the EP1 app."},
			"trigger":           schema.StringAttribute{Optional: true, Description: "Change this to restart again (zip upload / package id)."},
			"warning":           schema.StringAttribute{Computed: true, Description: "Empty on success; otherwise why the restart failed (the app keeps its previous package)."},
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

func (r *EP1RestartResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m ep1Model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	warn := r.restart(ctx, m.FunctionAppID.ValueString(), m.FunctionAppName.ValueString(), m.ResourceGroup.ValueString(), m.environment())
	m.ID = m.FunctionAppID
	m.Warning = types.StringValue(warn)
	m.AzureEnvironment = types.StringValue(m.environment())
	if warn != "" {
		tflog.Warn(ctx, "[AVTD ep1 restart] "+warn)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Read keeps state: a restart is not a durable remote object.
func (r *EP1RestartResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m ep1Model
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *EP1RestartResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	cr := resource.CreateResponse{State: resp.State, Diagnostics: resp.Diagnostics}
	r.Create(ctx, resource.CreateRequest{Plan: req.Plan}, &cr)
	resp.State = cr.State
	resp.Diagnostics = cr.Diagnostics
}

// Delete removes nothing in Azure.
func (r *EP1RestartResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// restart runs the restart and turns a failure into a warning (never an error).
func (r *EP1RestartResource) restart(ctx context.Context, appID, app, rg, environment string) string {
	if err := r.Restart(ctx, appID, app, rg, environment); err != nil {
		return fmt.Sprintf("ep1 restart [%s] failed (%v); the app keeps its previous package until the hourly updater restarts it", app, err)
	}
	return ""
}

// environment is the model's azure_environment, defaulting to public when unset.
func (m *ep1Model) environment() string {
	if m.AzureEnvironment.IsNull() || m.AzureEnvironment.IsUnknown() || m.AzureEnvironment.ValueString() == "" {
		return "public"
	}
	return m.AzureEnvironment.ValueString()
}
