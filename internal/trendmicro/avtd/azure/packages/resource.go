package packages

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// PackageResource is visionone_azure_avtd_package: one function zip, downloaded
// from source_url (optional), uploaded to blob storage, deleted on destroy.
// id is the SHA-256 of the local zip, so it changes only with content.
type PackageResource struct{}

var _ resource.Resource = &PackageResource{}

// NewPackageResource is registered in provider.go.
func NewPackageResource() resource.Resource { return &PackageResource{} }

type packageModel struct {
	ID          types.String `tfsdk:"id"`
	SourceURL   types.String `tfsdk:"source_url"`
	LocalPath   types.String `tfsdk:"local_path"`
	BlobName    types.String `tfsdk:"blob_name"`
	AccountURL  types.String `tfsdk:"storage_account_url"`
	AccountName types.String `tfsdk:"storage_account_name"`
	AccountKey  types.String `tfsdk:"storage_account_key"`
	Container   types.String `tfsdk:"container"`
	DownloadID  types.String `tfsdk:"download_id"`
	ContentHash types.String `tfsdk:"content_hash"`
}

func (r *PackageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_package"
}

func (r *PackageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An Azure AVTD function package zip: downloaded from S3 (optional), uploaded to blob storage with retries.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "SHA-256 of the local zip. Changes only when the content changes.",
			},
			"source_url":           schema.StringAttribute{Optional: true, Description: "Source URL to download the zip from. Empty means the local file is used as-is."},
			"local_path":           schema.StringAttribute{Required: true, Description: "Local path of the zip."},
			"blob_name":            schema.StringAttribute{Required: true, Description: "Blob name in the container."},
			"storage_account_url":  schema.StringAttribute{Required: true, Description: "Blob service endpoint, for example https://<account>.blob.core.windows.net."},
			"storage_account_name": schema.StringAttribute{Required: true, Description: "Storage account name."},
			"storage_account_key": schema.StringAttribute{
				Required:    true,
				Sensitive:   true,
				Description: "Storage account key. Sensitive; never written to plan output.",
			},
			"container":    schema.StringAttribute{Required: true, Description: "Container name."},
			"content_hash": schema.StringAttribute{Optional: true, Description: "Content hash of the zip (for example from visionone_azure_avtd_download.content_hash). A change plans an Update, so the package re-uploads when the bytes change."},
			"download_id":  schema.StringAttribute{Optional: true, Description: "Local path of the shared visionone_azure_avtd_download this package waits for. Unset means no ordering."},
		},
	}
}

// Create runs SyncPackage (download then upload) and records the content ID.
func (r *PackageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m packageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.sync(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Package sync failed", err.Error())
		return
	}
	id, err := ContentID(m.LocalPath.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Package hash failed", err.Error())
		return
	}
	m.ID = types.StringValue(id)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Read keeps state; the content ID is recomputed so a local change shows as a diff.
func (r *PackageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m packageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if id, err := ContentID(m.LocalPath.ValueString()); err == nil {
		m.ID = types.StringValue(id)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Update re-runs the sync; a changed content ID is the trigger.
func (r *PackageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m packageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.sync(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Package sync failed", err.Error())
		return
	}
	id, err := ContentID(m.LocalPath.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Package hash failed", err.Error())
		return
	}
	m.ID = types.StringValue(id)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Delete is best-effort: a failed blob delete is a warning, not an error.
func (r *PackageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m packageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	store, err := NewAzBlobStore(m.AccountURL.ValueString(), m.AccountName.ValueString(), m.AccountKey.ValueString(), m.Container.ValueString())
	if err != nil {
		resp.Diagnostics.AddWarning("Package delete skipped", err.Error())
		return
	}
	warn, _ := DestroyPackage(ctx, store, m.BlobName.ValueString())
	if warn != "" {
		resp.Diagnostics.AddWarning("Package delete warning", warn)
	}
}

func (r *PackageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("blob_name"), req.ID)...)
}

// sync builds the blob store from the resource inputs and runs SyncPackage.
func (r *PackageResource) sync(ctx context.Context, m *packageModel) error {
	store, err := NewAzBlobStore(m.AccountURL.ValueString(), m.AccountName.ValueString(), m.AccountKey.ValueString(), m.Container.ValueString())
	if err != nil {
		return fmt.Errorf("storage client: %w", err)
	}
	res, err := SyncPackage(ctx, store, packageSyncOptions(*m))
	if err != nil {
		return err
	}
	tflog.Info(ctx, syncLogMessage(m.BlobName.ValueString(), res))
	return nil
}

// syncLogMessage is the apply-log line for one package: uploaded, or skipped
// because the blob's Content-MD5 already matches the local zip.
func syncLogMessage(blobName string, res SyncResult) string {
	if res.Uploaded {
		return fmt.Sprintf("[AVTD package] %s: uploaded (blob content changed or new)", blobName)
	}
	return fmt.Sprintf("[AVTD package] %s: skipped (blob Content-MD5 matches local zip)", blobName)
}

// packageSyncOptions maps the resource model to the sync inputs. download_id is
// the local path of the shared download; its completion is read from the registry.
func packageSyncOptions(m packageModel) SyncOptions {
	opts := SyncOptions{
		SourceURL:  m.SourceURL.ValueString(),
		LocalPath:  m.LocalPath.ValueString(),
		BlobName:   m.BlobName.ValueString(),
		Upload:     DefaultUploadOptions,
		Downloaded: map[string]bool{},
	}
	if !m.DownloadID.IsNull() && !m.DownloadID.IsUnknown() && m.DownloadID.ValueString() != "" {
		opts.DownloadID = m.DownloadID.ValueString()
		opts.Downloaded[opts.DownloadID] = downloadDone(opts.DownloadID)
	}
	return opts
}
