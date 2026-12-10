package packages

import (
	"context"
	"crypto/md5" //nolint:gosec // G501: MD5 used for non-cryptographic zip content_hash tracking
	"encoding/hex"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// DownloadResourceOnce downloads one package from sourceURL to destPath. It is
// the single-step behaviour of visionone_azure_avtd_download: a missing source
// is a skip (not an error) and an unchanged file is not rewritten.
func DownloadResourceOnce(ctx context.Context, sourceURL, destPath string) (DownloadResult, error) {
	return DownloadPackage(ctx, sourceURL, destPath)
}

// downloadContentHash downloads sourceURL to destPath and returns the MD5 hex of
// the bytes now on disk. It is the value the package takes as content_hash, so a
// change in the zip bytes (for example after a bucket switch) plans an update.
func downloadContentHash(ctx context.Context, sourceURL, destPath string) (string, error) {
	res, err := DownloadPackage(ctx, sourceURL, destPath)
	if err != nil {
		return "", err
	}
	if res.Skipped {
		return "", fmt.Errorf("no object at %s", redactURL(sourceURL))
	}
	tflog.Info(ctx, downloadLogMessage(destPath, res))
	b, err := os.ReadFile(destPath) //nolint:gosec // G304: destPath is the configured local_path
	if err != nil {
		return "", err
	}
	sum := md5.Sum(b) //nolint:gosec // G401: MD5 used for non-cryptographic zip content_hash tracking
	return hex.EncodeToString(sum[:]), nil
}

// downloadLogMessage is the TF_LOG=INFO line for one download: skipped GET via
// ETag cache, written to disk, or unchanged after GET.
func downloadLogMessage(destPath string, res DownloadResult) string {
	switch {
	case res.Cached:
		return fmt.Sprintf("[AVTD download] %s: skipped GET (ETag matches local file)", destPath)
	case res.Written:
		return fmt.Sprintf("[AVTD download] %s: downloaded (written to disk)", destPath)
	default:
		return fmt.Sprintf("[AVTD download] %s: unchanged (GET matched local MD5)", destPath)
	}
}

// DownloadResource is visionone_azure_avtd_download: one zip, downloaded once per
// apply, shared by every region. It does no storage I/O. Per-region uploads
// depend on it through visionone_azure_avtd_package.
type DownloadResource struct{}

var _ resource.Resource = &DownloadResource{}

// NewDownloadResource is registered in provider.go.
func NewDownloadResource() resource.Resource { return &DownloadResource{} }

type downloadModel struct {
	ID          types.String `tfsdk:"id"`
	SourceURL   types.String `tfsdk:"source_url"`
	LocalPath   types.String `tfsdk:"local_path"`
	Triggers    types.String `tfsdk:"triggers"`
	ContentHash types.String `tfsdk:"content_hash"`
}

func (r *DownloadResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_azure_avtd_download"
}

func (r *DownloadResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "One AVTD function zip downloaded from source_url to local_path. Re-runs on apply when triggers change (for example when triggers is set to timestamp()).",
		Attributes: map[string]schema.Attribute{
			"id":           schema.StringAttribute{Computed: true, Description: "local_path; the download is keyed by its file."},
			"source_url":   schema.StringAttribute{Required: true, Description: "Full S3 URL of the zip."},
			"local_path":   schema.StringAttribute{Required: true, Description: "Local path the zip is written to."},
			"triggers":     schema.StringAttribute{Optional: true, Description: "Change this value to force a download on apply."},
			"content_hash": schema.StringAttribute{Computed: true, Description: "MD5 hex of the zip written to local_path. Known after the download; a package takes it as its content_hash input."},
		},
	}
}

// Create downloads the zip. A missing source is an error so an un-fetched package
// cannot be uploaded downstream.
func (r *DownloadResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m downloadModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !download(ctx, &m, &resp.Diagnostics) {
		return
	}
	setDownloadID(&m)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Read keeps the state as is: there is no remote object to refresh.
func (r *DownloadResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m downloadModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Update re-downloads when triggers change.
func (r *DownloadResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m downloadModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !download(ctx, &m, &resp.Diagnostics) {
		return
	}
	setDownloadID(&m)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Delete removes nothing in Azure; the local file stays for reuse.
func (r *DownloadResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// download runs DownloadPackage and records the id. It returns false when the
// download failed (diagnostics are set).
func download(ctx context.Context, m *downloadModel, diags *diag.Diagnostics) bool {
	hash, err := downloadContentHash(ctx, m.SourceURL.ValueString(), m.LocalPath.ValueString())
	if err != nil {
		diags.AddError("Package download failed", err.Error())
		return false
	}
	m.ContentHash = types.StringValue(hash)
	markDownloadDone(m.LocalPath.ValueString())
	return true
}

// setDownloadID sets the computed id. The download is keyed by its local path, so
// id is known after apply; leaving it unknown fails Terraform's apply check.
func setDownloadID(m *downloadModel) {
	m.ID = m.LocalPath
}
