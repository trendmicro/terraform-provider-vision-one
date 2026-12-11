package legacyplan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"terraform-provider-vision-one/internal/trendmicro/avtd/azure/cloudcfg"
)

// LegacyPlanCleanupResource is visionone_azure_avtd_legacy_plan_cleanup. On create it
// deletes the listed plans concurrently, each once its apps are gone; Read and Delete do
// not call Azure. Use one per stack: a waiting instance holds a parallelism slot.
type LegacyPlanCleanupResource struct {
	// NewPlans builds the Azure client. Injected for tests.
	NewPlans func(subscription, environment string) (Plans, error)
	Opts     Options
}

var _ resource.Resource = &LegacyPlanCleanupResource{}

// NewLegacyPlanCleanupResource is registered in the provider.
func NewLegacyPlanCleanupResource() resource.Resource {
	return &LegacyPlanCleanupResource{
		NewPlans: func(sub, environment string) (Plans, error) {
			cred, err := cloudcfg.Credential(environment)
			if err != nil {
				return nil, err
			}
			opts, err := cloudcfg.ARMOptions(environment)
			if err != nil {
				return nil, err
			}
			return NewSDKPlans(sub, cred, opts)
		},
		Opts: DefaultOptions(),
	}
}

type legacyPlanModel struct {
	ResourceGroupName types.String `tfsdk:"resource_group_name"`
	Name              types.String `tfsdk:"name"`
}

type legacyPlanCleanupModel struct {
	ID               types.String      `tfsdk:"id"`
	SubscriptionID   types.String      `tfsdk:"subscription_id"`
	Plans            []legacyPlanModel `tfsdk:"plans"`
	AllowedSKUNames  types.List        `tfsdk:"allowed_sku_names"`
	TimeoutMinutes   types.Int64       `tfsdk:"timeout_minutes"`
	AzureEnvironment types.String      `tfsdk:"azure_environment"`
	Results          types.Map         `tfsdk:"results"`
}

func (r *LegacyPlanCleanupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_legacy_plan_cleanup"
}

func (r *LegacyPlanCleanupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "Deletes legacy shared App Service plans once the function apps on them are gone. " +
			"Use it with `removed { lifecycle { destroy = false } }` for each old plan, so Terraform no longer deletes the plans itself " +
			"(which can race the app deletes and fail with 409). Use one instance per stack: the plans are handled at the same time, " +
			"so the instance holds a single Terraform parallelism slot while it waits. Runs once on create; a plan that does not exist is a no-op. " +
			"Only a plan whose SKU is in `allowed_sku_names` is deleted.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "Subscription and a hash of the plan list.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"subscription_id": schema.StringAttribute{Required: true, PlanModifiers: replace},
			"plans": schema.ListNestedAttribute{
				Required:      true,
				Description:   "The legacy App Service plans to delete. May be empty (nothing to do).",
				PlanModifiers: []planmodifier.List{listplanmodifier.RequiresReplace()},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"resource_group_name": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
						"name":                schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthAtLeast(1)}, Description: "Plan name."},
					},
				},
			},
			"allowed_sku_names": schema.ListAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Default:     listdefault.StaticValue(types.ListValueMust(types.StringType, []attr.Value{types.StringValue("Y1")})),
				Validators:  []validator.List{listvalidator.SizeAtLeast(1), listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
				Description: "Safety check: a plan is deleted only when its SKU name is in this list; otherwise the apply fails and that plan is not deleted. Defaults to [\"Y1\"].",
			},
			"timeout_minutes": schema.Int64Attribute{
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(20),
				Validators:  []validator.Int64{int64validator.Between(1, 120)},
				Description: "How long to wait for the apps on each plan to be deleted. The wait can include time the old apps spend queued behind other operations in the same apply. Defaults to 20.",
			},
			"azure_environment": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString("public"),
				Validators:    []validator.String{stringvalidator.OneOf("public", "china")},
				PlanModifiers: replace,
				Description:   "Azure cloud: \"public\" (default) or \"china\".",
			},
			"results": schema.MapAttribute{
				ElementType:   types.StringType,
				Computed:      true,
				Description:   "Per plan (`<resource_group_name>/<name>`): \"deleted\" or \"not_found\".",
				PlanModifiers: []planmodifier.Map{mapplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *LegacyPlanCleanupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m legacyPlanCleanupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var skus []string
	resp.Diagnostics.Append(m.AllowedSKUNames.ElementsAs(ctx, &skus, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	refs := m.refs()

	results := map[string]string{}
	if len(refs) > 0 {
		plans, err := r.NewPlans(m.SubscriptionID.ValueString(), m.environment())
		if err != nil {
			resp.Diagnostics.AddError("Legacy plan cleanup setup failed", err.Error())
			return
		}
		opts := r.Opts
		if !m.TimeoutMinutes.IsNull() && !m.TimeoutMinutes.IsUnknown() {
			opts.Timeout = time.Duration(m.TimeoutMinutes.ValueInt64()) * time.Minute
		}
		opts.Logf = func(format string, args ...any) {
			tflog.Info(ctx, "[AVTD legacy plan cleanup] "+fmt.Sprintf(format, args...))
		}
		var errs []error
		results, errs = RunAll(ctx, plans, refs, skus, opts)
		if len(errs) > 0 {
			// Not saved, so the next apply retries the whole list.
			resp.Diagnostics.AddError("Legacy plan cleanup failed", errors.Join(errs...).Error())
			return
		}
	}

	resultMap, diags := types.MapValueFrom(ctx, types.StringType, results)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.ID = types.StringValue(cleanupID(m.SubscriptionID.ValueString(), refs))
	m.Results = resultMap
	m.AzureEnvironment = types.StringValue(m.environment())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Read keeps state as is: the cleanup is one-time and the plans being gone is expected.
func (r *LegacyPlanCleanupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m legacyPlanCleanupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Update records allowed_sku_names/timeout_minutes without re-running the cleanup.
func (r *LegacyPlanCleanupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state legacyPlanCleanupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID = state.ID
	plan.Results = state.Results
	plan.AzureEnvironment = types.StringValue(plan.environment())
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes nothing in Azure.
func (r *LegacyPlanCleanupResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

func (m *legacyPlanCleanupModel) refs() []PlanRef {
	refs := make([]PlanRef, 0, len(m.Plans))
	for _, p := range m.Plans {
		refs = append(refs, PlanRef{ResourceGroup: p.ResourceGroupName.ValueString(), Name: p.Name.ValueString()})
	}
	return refs
}

// cleanupID is "<subscription>/legacy-plan-cleanup/<hash of sorted plan keys>".
func cleanupID(subscription string, refs []PlanRef) string {
	keys := make([]string, 0, len(refs))
	for _, r := range refs {
		keys = append(keys, strings.ToLower(r.Key()))
	}
	sort.Strings(keys)
	sum := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return subscription + "/legacy-plan-cleanup/" + hex.EncodeToString(sum[:8])
}

func (m *legacyPlanCleanupModel) environment() string {
	if m.AzureEnvironment.IsNull() || m.AzureEnvironment.IsUnknown() || m.AzureEnvironment.ValueString() == "" {
		return "public"
	}
	return m.AzureEnvironment.ValueString()
}
