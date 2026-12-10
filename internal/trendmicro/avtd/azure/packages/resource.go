package packages

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const driftIDPrefix = "drift:"

// PackageResource is visionone_azure_avtd_package: one function zip, downloaded
// from source_url (optional), uploaded to blob storage, deleted on destroy.
// id is the SHA-256 of the local zip, so it changes only with content.
type PackageResource struct {
	// NewStore builds a BlobStore for a package resource. Overridden in tests.
	NewStore func(accountURL, accountName, accountKey, container string) (BlobStore, error)
}

var (
	_ resource.Resource               = &PackageResource{}
	_ resource.ResourceWithModifyPlan = &PackageResource{}
)

// NewPackageResource is registered in provider.go.
func NewPackageResource() resource.Resource {
	return &PackageResource{
		NewStore: func(accountURL, accountName, accountKey, container string) (BlobStore, error) {
			return NewAzBlobStore(accountURL, accountName, accountKey, container)
		},
	}
}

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

// Read checks that the blob still exists in Azure Storage with the expected
// Content-MD5 and keeps the local content ID in sync. If the blob was deleted
// out-of-band, the resource is removed from state so the next plan recreates
// and re-uploads it. If the blob's Content-MD5 drifted or is missing, state
// records the drift so the next apply re-uploads it.
func (r *PackageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m packageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if hasStorageConfig(m) {
		store, err := r.blobStore(m)
		if err != nil {
			resp.Diagnostics.AddError("Package read failed", fmt.Sprintf("storage client: %s", err.Error()))
			return
		}
		stored, found, err := store.StoredMD5(ctx, m.BlobName.ValueString())
		if err != nil {
			if isContainerNotFound(err) {
				resp.State.RemoveResource(ctx)
				return
			}
			if isStorageAuthError(err) {
				// Prior state holds the previous storage_account_key; warn and preserve state
				// so a key rotation in config can proceed to Update.
				resp.Diagnostics.AddWarning(
					"Package remote check skipped",
					fmt.Sprintf("authentication failed checking blob %s (keeping state so updated credentials can apply): %s", m.BlobName.ValueString(), err.Error()),
				)
			} else {
				resp.Diagnostics.AddError("Package read failed", fmt.Sprintf("check blob %s: %s", m.BlobName.ValueString(), err.Error()))
				return
			}
		} else if !found {
			resp.State.RemoveResource(ctx)
			return
		} else if expected, ok := expectedBlobMD5Base64(m); ok && (stored == "" || stored != expected) {
			if isSetString(m.ContentHash) {
				m.ContentHash = types.StringValue(storedMD5ToHex(stored))
			} else {
				// Keep the confirmed blob in state (so destroy/removal still deletes it)
				// and mark id with driftIDPrefix so ModifyPlan schedules an Update.
				m.ID = types.StringValue(driftIDPrefix + storedMD5ToHex(stored))
				resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
				return
			}
		}
	}
	if id, err := ContentID(m.LocalPath.ValueString()); err == nil {
		m.ID = types.StringValue(id)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// ModifyPlan schedules an in-place Update when Read flagged remote Content-MD5
// drift on id (used when content_hash is unset), while leaving destroy plans untouched.
func (r *PackageResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var state, plan packageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if strings.HasPrefix(state.ID.ValueString(), driftIDPrefix) {
		plan.ID = types.StringUnknown()
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
	}
}

// expectedBlobMD5Base64 returns the base64 Content-MD5 expected in Azure Storage
// for m: decoded from m.ContentHash when it holds a 32-char hex MD5, or hashed
// from m.LocalPath when present on disk. Returns ("", false) when neither is available.
func expectedBlobMD5Base64(m packageModel) (string, bool) {
	if isSetString(m.ContentHash) {
		if raw, err := hex.DecodeString(m.ContentHash.ValueString()); err == nil && len(raw) == 16 {
			return base64.StdEncoding.EncodeToString(raw), true
		}
	}
	if isSetString(m.LocalPath) {
		if b64, err := fileMD5Base64(m.LocalPath.ValueString()); err == nil {
			return b64, true
		}
	}
	return "", false
}

// storedMD5ToHex converts Azure's base64 Content-MD5 to lowercase hex matching
// content_hash, or "" if empty/invalid (guaranteeing a mismatch with any 32-char MD5).
func storedMD5ToHex(storedBase64 string) string {
	if storedBase64 == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(storedBase64)
	if err != nil || len(raw) != 16 {
		return ""
	}
	return hex.EncodeToString(raw)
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
	store, err := r.blobStore(m)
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

func hasStorageConfig(m packageModel) bool {
	return isSetString(m.AccountURL) && isSetString(m.AccountName) && isSetString(m.AccountKey) && isSetString(m.Container) && isSetString(m.BlobName)
}

func isSetString(s types.String) bool {
	return !s.IsNull() && !s.IsUnknown() && s.ValueString() != ""
}

func (r *PackageResource) blobStore(m packageModel) (BlobStore, error) {
	if r.NewStore != nil {
		return r.NewStore(m.AccountURL.ValueString(), m.AccountName.ValueString(), m.AccountKey.ValueString(), m.Container.ValueString())
	}
	return NewAzBlobStore(m.AccountURL.ValueString(), m.AccountName.ValueString(), m.AccountKey.ValueString(), m.Container.ValueString())
}

// sync builds the blob store from the resource inputs and runs SyncPackage.
func (r *PackageResource) sync(ctx context.Context, m *packageModel) error {
	store, err := r.blobStore(*m)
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
