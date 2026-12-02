package packages

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
)

// BlobStore is the subset of blob operations the package steps need. The
// production implementation wraps azblob; tests use a fake.
type BlobStore interface {
	// StoredMD5 returns the blob's Content-MD5 (base64) and whether the blob exists.
	StoredMD5(ctx context.Context, blobName string) (md5 string, found bool, err error)
	// UploadFile uploads localPath, setting Content-MD5 to contentMD5 (base64).
	UploadFile(ctx context.Context, blobName, localPath, contentMD5 string) error
	DeleteBlob(ctx context.Context, blobName string) error
}

// UploadOptions controls upload retries: a fixed number of attempts with
// a delay between them. Each attempt is bounded by PerAttemptTimeout.
type UploadOptions struct {
	Attempts          int
	Backoff           time.Duration
	PerAttemptTimeout time.Duration
}

// DefaultUploadOptions configures the default zip upload retry policy (3 attempts, 15s
// apart, 300s per attempt).
var DefaultUploadOptions = UploadOptions{Attempts: 3, Backoff: 15 * time.Second, PerAttemptTimeout: 300 * time.Second}

const (
	// uploadFloorBytesPerSec is the throughput we are willing to wait out before
	// declaring an attempt hopeless. Azure China has been measured at ~26 KB/s to
	// *.blob.core.chinacloudapi.cn for an 8 MB package while public Azure moves the
	// same 41 MB package in a few seconds, so the fixed 300s budget below is only
	// adequate for small blobs on a bad link.
	uploadFloorBytesPerSec = 20 * 1024

	// uploadMaxAttemptTimeout caps the size-derived budget so a stalled link cannot
	// hold an apply indefinitely.
	uploadMaxAttemptTimeout = 45 * time.Minute
)

// perAttemptTimeout returns the wall-clock budget for one upload attempt. It keeps
// opts.PerAttemptTimeout for blobs that fit and grows it when they cannot, using
// uploadFloorBytesPerSec as the pessimistic throughput floor. The result is capped
// at uploadMaxAttemptTimeout.
func perAttemptTimeout(opts UploadOptions, size int64) time.Duration {
	t := opts.PerAttemptTimeout
	if t <= 0 {
		t = DefaultUploadOptions.PerAttemptTimeout
	}
	if size > 0 {
		need := time.Duration(float64(size) / float64(uploadFloorBytesPerSec) * float64(time.Second))
		if need > t {
			t = need
		}
	}
	if t > uploadMaxAttemptTimeout {
		t = uploadMaxAttemptTimeout
	}
	return t
}

// UploadPackage uploads localPath as blobName, retrying up to opts.Attempts times.
// A missing local file is an error before any attempt is made.
func UploadPackage(ctx context.Context, store BlobStore, opts UploadOptions, blobName, localPath string) error {
	contentMD5, err := fileMD5Base64(localPath)
	if err != nil {
		return fmt.Errorf("local package %s: %w", localPath, err)
	}
	return uploadWithRetry(ctx, store, opts, blobName, localPath, contentMD5)
}

// uploadWithRetry is the attempt loop shared by UploadPackage and UploadIfChanged.
func uploadWithRetry(ctx context.Context, store BlobStore, opts UploadOptions, blobName, localPath, contentMD5 string) error {
	if opts.Attempts < 1 {
		opts.Attempts = 1
	}
	// Size decides the per-attempt budget: a 41 MB package cannot complete in the
	// 300s that is plenty for 8 MB on a slow (Azure China) link.
	var size int64
	if st, err := os.Stat(localPath); err == nil {
		size = st.Size()
	}
	attemptTimeout := perAttemptTimeout(opts, size)
	var last error
	for i := 1; i <= opts.Attempts; i++ {
		attemptCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
		last = store.UploadFile(attemptCtx, blobName, localPath, contentMD5)
		cancel()
		if last == nil {
			return nil
		}
		if i < opts.Attempts {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(opts.Backoff):
			}
		}
	}
	return fmt.Errorf("upload %s failed after %d attempts: %w", blobName, opts.Attempts, last)
}

// DeletePackage removes the blob. A failure is returned as a warning string, not
// an error, so destroy continues.
func DeletePackage(ctx context.Context, store BlobStore, blobName string) (warning string, err error) {
	if derr := store.DeleteBlob(ctx, blobName); derr != nil {
		return fmt.Sprintf("WARNING: failed to delete %s during destroy, continuing: %v", blobName, derr), nil
	}
	return "", nil
}

// AzBlobStore is the production BlobStore backed by azblob with shared-key auth.
type AzBlobStore struct {
	client    *azblob.Client
	container string
}

// NewAzBlobStore builds a store for one storage account and container.
func NewAzBlobStore(accountURL, accountName, accountKey, container string) (*AzBlobStore, error) {
	cred, err := azblob.NewSharedKeyCredential(accountName, accountKey)
	if err != nil {
		return nil, fmt.Errorf("shared key credential: %w", err)
	}
	c, err := azblob.NewClientWithSharedKeyCredential(accountURL, cred, nil)
	if err != nil {
		return nil, fmt.Errorf("blob client: %w", err)
	}
	return &AzBlobStore{client: c, container: container}, nil
}

// UploadFile uploads a local file as a block blob, overwriting any existing blob.
// Block size and concurrency are explicit so the chunked upload is predictable on
// slow links.
func (s *AzBlobStore) UploadFile(ctx context.Context, blobName, localPath, contentMD5 string) error {
	f, err := os.Open(localPath) //nolint:gosec // G304: localPath is the configured local_path
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	md5Bytes, err := base64.StdEncoding.DecodeString(contentMD5)
	if err != nil {
		return fmt.Errorf("content md5: %w", err)
	}
	_, err = s.client.UploadFile(ctx, s.container, blobName, f, &azblob.UploadFileOptions{
		BlockSize:   4 * 1024 * 1024,
		Concurrency: 4,
		HTTPHeaders: &blob.HTTPHeaders{BlobContentMD5: md5Bytes},
	})
	return err
}

// StoredMD5 reads the blob's Content-MD5 property. A missing blob is found=false, not an error.
func (s *AzBlobStore) StoredMD5(ctx context.Context, blobName string) (md5 string, found bool, err error) {
	props, err := s.client.ServiceClient().NewContainerClient(s.container).NewBlobClient(blobName).GetProperties(ctx, nil)
	if err != nil {
		if bloberror.HasCode(err, bloberror.BlobNotFound, bloberror.ContainerNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	if len(props.ContentMD5) == 0 {
		return "", true, nil
	}
	return base64.StdEncoding.EncodeToString(props.ContentMD5), true, nil
}

// isContainerNotFound reports whether an error indicates the Azure Storage
// container (or parent blob path) is absent.
func isContainerNotFound(err error) bool {
	return bloberror.HasCode(err, bloberror.BlobNotFound, bloberror.ContainerNotFound)
}

// isStorageAuthError reports whether an error is an Azure Storage authentication
// or authorization failure (for example, a stale rotated key in prior state).
func isStorageAuthError(err error) bool {
	if bloberror.HasCode(
		err,
		bloberror.AuthenticationFailed,
		bloberror.AuthorizationFailure,
		bloberror.AuthorizationPermissionMismatch,
		bloberror.InvalidAuthenticationInfo,
		bloberror.NoAuthenticationInformation,
	) {
		return true
	}
	var respErr *azcore.ResponseError
	if errors.As(err, &respErr) {
		return respErr.StatusCode == http.StatusUnauthorized || respErr.StatusCode == http.StatusForbidden
	}
	return false
}

// DeleteBlob deletes the blob if it exists.
func (s *AzBlobStore) DeleteBlob(ctx context.Context, blobName string) error {
	_, err := s.client.DeleteBlob(ctx, s.container, blobName, nil)
	return err
}
