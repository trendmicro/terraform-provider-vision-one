package packages

import (
	"context"
	"crypto/md5" //nolint:gosec // G501: MD5 required by Azure Blob Storage Content-MD5 header
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
)

// ContentID returns the hex SHA-256 of a local package file. The package
// resource uses it as its ID: it changes only when the zip content
// changes, so dependents such as EP1 restart only on a real code change.
func ContentID(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: path is the configured local_path
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// fileMD5Base64 returns the base64 MD5 of a local file, the form Azure stores in Content-MD5.
func fileMD5Base64(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: path is the configured local_path
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	h := md5.New() //nolint:gosec // G401: MD5 required by Azure Blob Storage Content-MD5 header
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return base64.StdEncoding.EncodeToString(h.Sum(nil)), nil
}

// UploadIfChanged uploads localPath unless the blob already holds the same bytes.
// It skips only when the stored Content-MD5 equals the local MD5. A missing blob,
// a missing stored MD5, or a failed property read all upload (the existing behaviour).
// It returns whether an upload happened.
func UploadIfChanged(ctx context.Context, store BlobStore, opts UploadOptions, blobName, localPath string) (bool, error) {
	local, err := fileMD5Base64(localPath)
	if err != nil {
		return false, fmt.Errorf("local package %s: %w", localPath, err)
	}
	stored, found, err := store.StoredMD5(ctx, blobName)
	if err == nil && found && stored != "" && stored == local {
		return false, nil
	}
	if err := uploadWithRetry(ctx, store, opts, blobName, localPath, local); err != nil {
		return false, err
	}
	return true, nil
}
