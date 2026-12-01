package packages

import (
	"context"
	"fmt"
	"os"
)

// SyncOptions describes one package the resource manages.
// SourceURL empty means the package is already local: only the upload runs.
type SyncOptions struct {
	SourceURL string
	LocalPath string
	BlobName  string
	Upload    UploadOptions
	// DownloadID names the shared download this package waits for (the
	// visionone_azure_avtd_download id). Empty means no ordering is required.
	DownloadID string
	// Downloaded records which download ids have completed in this apply.
	Downloaded map[string]bool
}

// SyncResult reports what SyncPackage did.
type SyncResult struct {
	Downloaded bool
	Uploaded   bool
}

// SyncPackage is the Create/Update path for one package: download from S3 when a
// source is given, then upload to blob storage only if the blob changed
// (Content-MD5 comparison). Uploaded is false when the upload was skipped.
func SyncPackage(ctx context.Context, store BlobStore, opts SyncOptions) (SyncResult, error) {
	var res SyncResult
	// The upload compares against the local file, so it must not run before the
	// shared download for this package has completed or the file is present on disk.
	if opts.DownloadID != "" && !opts.Downloaded[opts.DownloadID] {
		if st, err := os.Stat(opts.LocalPath); err != nil || st.IsDir() {
			return res, fmt.Errorf("download %q has not completed; refusing to upload %s", opts.DownloadID, opts.BlobName)
		}
	}
	if opts.SourceURL != "" {
		dl, err := DownloadPackage(ctx, opts.SourceURL, opts.LocalPath)
		if err != nil {
			return res, err
		}
		if dl.Skipped {
			return res, fmt.Errorf("source package not found at %s", redactURL(opts.SourceURL))
		}
		res.Downloaded = dl.Written
	}
	uploaded, err := UploadIfChanged(ctx, store, opts.Upload, opts.BlobName, opts.LocalPath)
	if err != nil {
		return res, err
	}
	res.Uploaded = uploaded
	return res, nil
}

// DestroyPackage is the Delete path: best-effort blob removal.
func DestroyPackage(ctx context.Context, store BlobStore, blobName string) (string, error) {
	return DeletePackage(ctx, store, blobName)
}
