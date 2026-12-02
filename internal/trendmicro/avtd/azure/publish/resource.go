package publish

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// readSASTTL bounds the publish's read SAS. The host fetches the package during the
// publish (seconds to minutes), so an hour is ample.
const readSASTTL = time.Hour

// OnedeployResource is visionone_azure_avtd_onedeploy: publishes one flex package to
// a function app with bounded retries.
// It takes storage inputs and mints the read SAS at publish time, so the plan sees
// only known values. Destroy removes nothing in Azure.
type OnedeployResource struct {
	// NewPublisher builds the publisher for an app. Injected for tests.
	NewPublisher func(functionAppID, environment string) (Publisher, error)
	// MintSAS returns the blob URL with a read SAS. Injected for tests.
	MintSAS func(m onedeployModel) (string, error)
	// HasDeployment reports whether the function app exists and has deployed functions.
	// Injected for tests.
	HasDeployment func(ctx context.Context, functionAppID, environment string) (bool, error)
}

var _ resource.Resource = &OnedeployResource{}

// NewOnedeployResource is registered in the provider.
func NewOnedeployResource() resource.Resource {
	return &OnedeployResource{
		NewPublisher: productionPublisher,
		MintSAS: func(m onedeployModel) (string, error) {
			return ReadSAS(m.StorageAccountURL.ValueString(), m.StorageAccountName.ValueString(), m.StorageAccountKey.ValueString(), m.Container.ValueString(), m.BlobName.ValueString(), readSASTTL)
		},
		HasDeployment: productionHasDeployment,
	}
}

type onedeployModel struct {
	ID                 types.String `tfsdk:"id"`
	StorageAccountName types.String `tfsdk:"storage_account_name"`
	StorageAccountURL  types.String `tfsdk:"storage_account_url"`
	StorageAccountKey  types.String `tfsdk:"storage_account_key"`
	Container          types.String `tfsdk:"container"`
	BlobName           types.String `tfsdk:"blob_name"`
	FunctionAppID      types.String `tfsdk:"function_app_id"`
	FunctionAppName    types.String `tfsdk:"function_app_name"`
	Trigger            types.String `tfsdk:"trigger"`
	AzureEnvironment   types.String `tfsdk:"azure_environment"`
}

func (r *OnedeployResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_onedeploy"
}

func (r *OnedeployResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Publishes one flex package (onedeploy) to a function app with retry. The read SAS is minted at publish time; the plan has no SAS value. Order it after the upload with depends_on.",
		Attributes: map[string]schema.Attribute{
			"id":                   schema.StringAttribute{Computed: true, Description: "function app id."},
			"storage_account_name": schema.StringAttribute{Required: true, Description: "Storage account name."},
			"storage_account_url":  schema.StringAttribute{Required: true, Description: "Blob service endpoint."},
			"storage_account_key":  schema.StringAttribute{Required: true, Sensitive: true, Description: "Storage account key. Sensitive; signs the publish SAS."},
			"container":            schema.StringAttribute{Required: true, Description: "Functions container name."},
			"blob_name":            schema.StringAttribute{Required: true, Description: "Blob name, for example onedeploy/<zip>/released-package.zip."},
			"function_app_id":      schema.StringAttribute{Required: true, Description: "Resource id of the flex app."},
			"function_app_name":    schema.StringAttribute{Required: true, Description: "Name of the flex app (for messages)."},
			"trigger":              schema.StringAttribute{Optional: true, Description: "Change to force a publish (for example the zip content hash)."},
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

func (r *OnedeployResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m onedeployModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.publish(ctx, m, &resp.Diagnostics) {
		return
	}
	m.ID = m.FunctionAppID
	m.AzureEnvironment = types.StringValue(m.environment())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Read checks whether the target function app exists and still has deployed
// functions. If the app was deleted or recreated empty out-of-band, the resource
// is removed from state so the next apply republishes the package.
func (r *OnedeployResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m onedeployModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.HasDeployment != nil {
		deployed, err := r.HasDeployment(ctx, m.FunctionAppID.ValueString(), m.environment())
		if err != nil {
			resp.Diagnostics.AddError("Onedeploy read failed", fmt.Sprintf("check deployment [%s]: %s", m.FunctionAppName.ValueString(), err.Error()))
			return
		}
		if !deployed {
			resp.State.RemoveResource(ctx)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *OnedeployResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m onedeployModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !r.publish(ctx, m, &resp.Diagnostics) {
		return
	}
	m.ID = m.FunctionAppID
	m.AzureEnvironment = types.StringValue(m.environment())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Delete removes nothing in Azure: the app keeps its code.
func (r *OnedeployResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// publish mints the read SAS, then publishes with retry. It logs the app name only;
// the SAS-bearing URL never reaches a log or a diagnostic.
func (r *OnedeployResource) publish(ctx context.Context, m onedeployModel, diags *diag.Diagnostics) bool {
	uri, err := r.MintSAS(m)
	if err != nil {
		diags.AddError("Read SAS failed", fmt.Sprintf("%s: %s", m.BlobName.ValueString(), err.Error()))
		return false
	}
	p, err := r.NewPublisher(m.FunctionAppID.ValueString(), m.environment())
	if err != nil {
		diags.AddError("Onedeploy setup failed", err.Error())
		return false
	}
	tflog.Info(ctx, fmt.Sprintf("[AVTD onedeploy] %s: publishing", m.FunctionAppName.ValueString()))
	if err := p.Publish(ctx, uri); err != nil {
		diags.AddError("Onedeploy failed", fmt.Sprintf("onedeploy [%s]: %s", m.FunctionAppName.ValueString(), err.Error()))
		return false
	}
	tflog.Info(ctx, fmt.Sprintf("[AVTD onedeploy] %s: published", m.FunctionAppName.ValueString()))
	return true
}

// environment is the model's azure_environment, defaulting to public when unset.
func (m *onedeployModel) environment() string {
	if m.AzureEnvironment.IsNull() || m.AzureEnvironment.IsUnknown() || m.AzureEnvironment.ValueString() == "" {
		return "public"
	}
	return m.AzureEnvironment.ValueString()
}
