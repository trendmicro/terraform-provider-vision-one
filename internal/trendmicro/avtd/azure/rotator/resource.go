package rotator

import (
	"context"
	"net/http"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TokenRotatorResource is visionone_azure_avtd_token_rotator. It fires the logic-app trigger
// once on create, and again only when the key vault is replaced. A failed trigger fails the apply.
type TokenRotatorResource struct {
	Client *http.Client
	Sleep  func(time.Duration)
}

var _ resource.Resource = &TokenRotatorResource{}

// DefaultRotatorTimeout bounds a single token-rotator HTTP trigger request.
const DefaultRotatorTimeout = 60 * time.Second

// NewTokenRotatorResource is registered in the provider. Production uses a bounded client
// and 3 tries, 10 s apart.
func NewTokenRotatorResource() resource.Resource {
	return &TokenRotatorResource{Client: &http.Client{Timeout: DefaultRotatorTimeout}}
}

type tokenRotatorModel struct {
	ID         types.String `tfsdk:"id"`
	URL        types.String `tfsdk:"callback_url"`
	KeyVaultID types.String `tfsdk:"key_vault_id"`
}

func (r *TokenRotatorResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_token_rotator"
}

func (r *TokenRotatorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Fires the token rotator's logic-app trigger. A failed trigger fails the apply.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"callback_url": schema.StringAttribute{
				Required:    true,
				Sensitive:   true,
				Description: "Logic-app trigger callback URL (carries a signature).",
			},
			"key_vault_id": schema.StringAttribute{
				Required:      true,
				Description:   "Key vault ID. A change replaces the resource and fires the trigger again.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
		},
	}
}

// create fires the trigger. It returns false and an error diagnostic on failure.
func (r *TokenRotatorResource) create(ctx context.Context, m *tokenRotatorModel, diags *diag.Diagnostics) bool {
	tr := Trigger{URL: m.URL.ValueString(), Retries: 3, RetryDelay: 10 * time.Second, Client: r.Client, Sleep: r.Sleep}
	if err := tr.Run(ctx); err != nil {
		diags.AddError("Token rotator trigger failed", err.Error())
		return false
	}
	m.ID = types.StringValue("rotator|" + m.KeyVaultID.ValueString())
	return true
}

func (r *TokenRotatorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m tokenRotatorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.create(ctx, &m, &resp.Diagnostics) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	}
}

func (r *TokenRotatorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m tokenRotatorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Update is never reached: every input change replaces the resource (RequiresReplace on
// key_vault_id) or only changes the callback URL. The URL changing must not re-fire the
// trigger, so Update only records the new values.
func (r *TokenRotatorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m tokenRotatorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.ID = types.StringValue("rotator|" + m.KeyVaultID.ValueString())
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Delete removes nothing in Azure.
func (r *TokenRotatorResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}
