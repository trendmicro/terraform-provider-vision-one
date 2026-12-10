package functiontriggers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"terraform-provider-vision-one/internal/trendmicro/avtd/azure/cloudcfg"
)

// SyncDeps builds the discovery and Azure clients. Production uses the ARM SDK and the
// default Azure credential; tests inject fakes.
type SyncDeps struct {
	NewCredential func(environment string) (azcore.TokenCredential, error)
	NewDiscovery  func(subscription string, cred azcore.TokenCredential, arm, environment string) (Discovery, error)
	NewAzure      func(subscription string, cred azcore.TokenCredential, arm, suffix string) (Azure, error)
}

// SyncResource is visionone_azure_avtd_sync_functions: orchestrates cross-region function
// trigger synchronization and startup invocations. It runs on create and on every change of
// its inputs (for example when run_id changes per apply).
type SyncResource struct {
	Deps       SyncDeps
	FailureDir string
	Sleep      func(time.Duration)
}

var _ resource.Resource = &SyncResource{}

// NewSyncResource is registered in the provider.
func NewSyncResource() resource.Resource {
	return &SyncResource{
		Deps: SyncDeps{
			NewCredential: func(environment string) (azcore.TokenCredential, error) { return cloudcfg.Credential(environment) },
			NewDiscovery: func(sub string, cred azcore.TokenCredential, armEndpoint, environment string) (Discovery, error) {
				l, err := newSDKLister(sub, cred, armClientOptions(armEndpoint, environment))
				if err != nil {
					return nil, err
				}
				return ARMDiscovery{lister: l}, nil
			},
			NewAzure: func(sub string, cred azcore.TokenCredential, armEndpoint, suffix string) (Azure, error) {
				return &HTTPAzure{Token: credToken{cred: cred, scope: armTokenScope(armEndpoint)}, ARMEndpoint: armEndpoint, HostSuffix: suffix, Subscription: sub, Client: nil}, nil
			},
		},
		FailureDir: "terraform-sync-logs",
	}
}

// armClientOptions sets the ARM endpoint for sovereign clouds (China uses its own host).
func armClientOptions(endpoint, environment string) *arm.ClientOptions {
	base, _ := cloudcfg.ConfigFor(environment)
	return &arm.ClientOptions{ClientOptions: azcore.ClientOptions{Cloud: cloud.Configuration{
		ActiveDirectoryAuthorityHost: base.ActiveDirectoryAuthorityHost,
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Audience: endpoint, Endpoint: endpoint},
		},
	}}}
}

func armTokenScope(armEndpoint string) string {
	ep := strings.TrimRight(strings.TrimSpace(armEndpoint), "/")
	if ep == "" {
		ep = "https://management.azure.com"
	}
	return ep + "/.default"
}

// credToken adapts an azcore credential to the TokenSource the HTTP client uses.
type credToken struct {
	cred  azcore.TokenCredential
	scope string
}

func (c credToken) Token(ctx context.Context) (string, error) {
	scope := c.scope
	if scope == "" {
		scope = "https://management.azure.com/.default"
	}
	tok, err := c.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{scope}})
	if err != nil {
		return "", err
	}
	return tok.Token, nil
}

type syncModel struct {
	ID               types.String `tfsdk:"id"`
	SubscriptionID   types.String `tfsdk:"subscription_id"`
	PrefixCommon     types.String `tfsdk:"resource_prefix_common"`
	PrefixSentry     types.String `tfsdk:"resource_prefix_sentry"`
	PrefixVnet       types.String `tfsdk:"resource_prefix_vnet"`
	SentryEnabled    types.Bool   `tfsdk:"sentry_enabled"`
	VnetEnabled      types.Bool   `tfsdk:"vnet_enabled"`
	SentryRegions    types.Int64  `tfsdk:"sentry_regions"`
	VnetRegions      types.Int64  `tfsdk:"vnet_regions"`
	ARMEndpoint      types.String `tfsdk:"arm_endpoint"`
	AzureEnvironment types.String `tfsdk:"azure_environment"`
	HostSuffix       types.String `tfsdk:"app_hostname_suffix"`
	RunID            types.String `tfsdk:"run_id"`
	Log              types.String `tfsdk:"log"`
	FailureFile      types.String `tfsdk:"failure_file"`
	RunLogFile       types.String `tfsdk:"run_log_file"`
}

func (r *SyncResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_sync_functions"
}

func (r *SyncResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	str := func(desc string, required bool, modifiers ...planmodifier.String) schema.StringAttribute {
		a := schema.StringAttribute{Description: desc, PlanModifiers: modifiers}
		if required {
			a.Required = true
		} else {
			a.Optional = true
		}
		return a
	}
	resp.Schema = schema.Schema{
		Description: "Syncs function triggers and invokes the updater, pattern updater, and vnet watcher. Failures are recorded to a local file and never fail the apply.",
		Attributes: map[string]schema.Attribute{
			"id":                     schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"subscription_id":        str("Subscription to sync.", true, stringplanmodifier.RequiresReplace()),
			"resource_prefix_common": str("Prefix of the common resource group (v1-common).", true, stringplanmodifier.RequiresReplace()),
			"resource_prefix_sentry": str("Prefix of the sentry resource groups.", true),
			"resource_prefix_vnet":   str("Prefix of the vnet resource group.", true),
			"sentry_enabled":         schema.BoolAttribute{Required: true, Description: "Sentry feature enabled."},
			"vnet_enabled":           schema.BoolAttribute{Required: true, Description: "Vnet feature enabled."},
			"sentry_regions":         schema.Int64Attribute{Required: true, Description: "Number of sentry regions (expected apps = regions*5+2)."},
			"vnet_regions":           schema.Int64Attribute{Required: true, Description: "Number of vnet regions (expected apps = regions*3)."},
			"arm_endpoint":           str("ARM endpoint (sovereign clouds differ).", true),
			"app_hostname_suffix":    str("Function app host suffix (sovereign clouds differ).", true),
			"run_id":                 str("Changes each apply so the sync runs again.", true),
			"log":                    schema.StringAttribute{Computed: true, Description: "Debug log of the run (shown as Terraform output)."},
			"failure_file":           schema.StringAttribute{Computed: true, Description: "Failure record file, empty when nothing failed."},
			"run_log_file":           schema.StringAttribute{Computed: true, Description: "Full debug log of the last run (written every run)."},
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

// execute runs the sequence and fills the model. It returns false on an error.
func (r *SyncResource) execute(ctx context.Context, m *syncModel, diags *diag.Diagnostics) bool {
	cred, err := r.Deps.NewCredential(m.environment())
	if err != nil {
		diags.AddError("Azure credential", err.Error())
		return false
	}
	armEP := m.ARMEndpoint.ValueString()
	suffix := m.HostSuffix.ValueString()
	sub := m.SubscriptionID.ValueString()
	prefixCommon := m.PrefixCommon.ValueString()
	if clearErr := ClearFailureLog(r.FailureDir, sub, prefixCommon); clearErr != nil {
		diags.AddWarning("Stale function trigger failure log not cleared", clearErr.Error())
	}
	disc, err := r.Deps.NewDiscovery(sub, cred, armEP, m.environment())
	if err != nil {
		diags.AddError("Discovery client", err.Error())
		return false
	}
	az, err := r.Deps.NewAzure(sub, cred, armEP, suffix)
	if err != nil {
		diags.AddError("Azure client", err.Error())
		return false
	}
	cfg := SyncConfig{
		Subscription:  sub,
		PrefixCommon:  prefixCommon,
		PrefixSentry:  m.PrefixSentry.ValueString(),
		PrefixVnet:    m.PrefixVnet.ValueString(),
		SentryOn:      m.SentryEnabled.ValueBool(),
		VnetOn:        m.VnetEnabled.ValueBool(),
		SentryRegions: int(m.SentryRegions.ValueInt64()),
		VnetRegions:   int(m.VnetRegions.ValueInt64()),
		FailureDir:    r.FailureDir,
		RetryDelay:    15 * time.Second,
		KeyDelay:      30 * time.Second,
		ReadyAttempts: 10,
		ReadyInterval: 90 * time.Second,
		Sleep:         r.Sleep,
	}
	out, err := runSequence(ctx, cfg, disc, az)
	if err != nil {
		diags.AddError("Sync functions", err.Error())
		return false
	}
	m.Log = types.StringValue(out.Log)
	m.FailureFile = types.StringValue(out.FailureFile)
	// Every run writes its full debug log to a file (overwritten each run). Nothing is shown
	// in the terminal unless a step failed.
	runFile, err := WriteRunLog(r.FailureDir, sub, prefixCommon, out.LogLines)
	if err != nil {
		diags.AddWarning("Function trigger run log not written", err.Error())
	}
	m.RunLogFile = types.StringValue(runFile)
	if out.FailureFile != "" {
		// Warning only on failure: names each failed function, and both files.
		detail := strings.Join(out.Failures, "\n") +
			"\nFailure record: " + out.FailureFile +
			"\nRun log:        " + runFile
		diags.AddWarning("Function trigger sync failed (recorded, apply continues)", detail)
		tflog.Warn(ctx, fmt.Sprintf("[AVTD sync] failures recorded to %s", out.FailureFile))
	}
	m.ID = types.StringValue(sub + "|" + strings.TrimSpace(prefixCommon))
	m.AzureEnvironment = types.StringValue(m.environment())
	return true
}

func (r *SyncResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m syncModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.execute(ctx, &m, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	}
}

func (r *SyncResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m syncModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *SyncResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m syncModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.execute(ctx, &m, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	}
}

// Delete removes nothing in Azure (the sync has no remote object to remove).
func (r *SyncResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// environment is the model's azure_environment, defaulting to public when unset.
func (m *syncModel) environment() string {
	if m.AzureEnvironment.IsNull() || m.AzureEnvironment.IsUnknown() || m.AzureEnvironment.ValueString() == "" {
		return "public"
	}
	return m.AzureEnvironment.ValueString()
}
