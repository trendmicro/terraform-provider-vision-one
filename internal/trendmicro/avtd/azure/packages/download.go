// Package packages holds the Azure AVTD package steps for zip download, upload, and delete.
package packages

import (
	"context"
	"crypto/md5" //nolint:gosec // G501: MD5 used for non-cryptographic zip checksum comparison
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// redactURL strips query parameters, fragments, and userinfo from rawURL so presigned
// query-string credentials can never leak into error messages or diagnostics.
func redactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "<redacted-url>"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// unwrapHTTPTransportErr strips *url.Error's URL field so net/http errors never echo
// query-string parameters from a presigned URL.
func unwrapHTTPTransportErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}

// DownloadResult reports what DownloadPackage did for one package.
type DownloadResult struct {
	Written bool // local file was created or replaced
	Skipped bool // object does not exist at the source URL
	Cached  bool // skipped GET because remote ETag matched the local file
}

// DownloadOptions controls retry attempts and delay between attempts.
type DownloadOptions struct {
	Attempts int
	Backoff  time.Duration
}

// DefaultDownloadOptions sets the package download retry policy
// (5 attempts, 20s delay between attempts).
var DefaultDownloadOptions = DownloadOptions{
	Attempts: 5,
	Backoff:  20 * time.Second,
}

// downloadClient bounds each request so a stalled link fails instead of hanging.
var downloadClient = &http.Client{Timeout: 5 * time.Minute}

type verifiedDownload struct {
	sourceURL string
	etag      string
	localMD5  string
}

// destLocks serializes concurrent downloads targeting the same local destination
// path (for example multiple subscriptions sharing one working directory in a
// management-group deployment) so they do not race HEAD/GET/rename or download
// identical bytes repeatedly. Each entry is a 1-slot semaphore so waiting callers
// can cancel on ctx.Done().
//
// verifiedDownloads caches the last source URL, strong ETag (including S3
// multipart ETags such as "<hex>-2"), and local file MD5 verified for each
// destination path in this provider process so sibling subscriptions skip
// redundant GET requests.
var (
	destLocksMu         sync.Mutex
	destLocks           = map[string]chan struct{}{}
	verifiedDownloadsMu sync.Mutex
	verifiedDownloads   = map[string]verifiedDownload{}
)

func cleanPathKey(destPath string) string {
	if abs, err := filepath.Abs(destPath); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(destPath)
}

func semForPath(destPath string) chan struct{} {
	key := cleanPathKey(destPath)
	destLocksMu.Lock()
	defer destLocksMu.Unlock()
	sem, ok := destLocks[key]
	if !ok {
		sem = make(chan struct{}, 1)
		destLocks[key] = sem
	}
	return sem
}

func acquirePathLock(ctx context.Context, destPath string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sem := semForPath(destPath)
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func getVerifiedDownload(key string) (verifiedDownload, bool) {
	verifiedDownloadsMu.Lock()
	defer verifiedDownloadsMu.Unlock()
	v, ok := verifiedDownloads[key]
	return v, ok
}

func setVerifiedDownload(key string, v verifiedDownload) {
	verifiedDownloadsMu.Lock()
	defer verifiedDownloadsMu.Unlock()
	verifiedDownloads[key] = v
}

func clearVerifiedDownload(key string) {
	verifiedDownloadsMu.Lock()
	defer verifiedDownloadsMu.Unlock()
	delete(verifiedDownloads, key)
}

// DownloadPackage downloads a package using DefaultDownloadOptions.
func DownloadPackage(ctx context.Context, sourceURL, destPath string) (DownloadResult, error) {
	return DownloadPackageWithOptions(ctx, sourceURL, destPath, DefaultDownloadOptions)
}

// DownloadPackageWithOptions downloads a package from sourceURL to destPath:
//  1. Serialize concurrent callers targeting the same destPath (respecting ctx cancellation).
//  2. HEAD the source URL; a missing object is a skip, not an error.
//  3. Skip GET if the destination file already exists and the source URL, remote
//     strong ETag, and local MD5 match the entry recorded in verifiedDownloads
//     by an earlier call in this process.
//  4. Otherwise GET to a temp file and atomically replace the destination only
//     when its MD5 differs (or it does not exist), recording the strong ETag.
//
// Transient errors are retried up to opts.Attempts times with opts.Backoff between attempts;
// a 404 on HEAD or context cancellation returns immediately without retrying.
func DownloadPackageWithOptions(ctx context.Context, sourceURL, destPath string, opts DownloadOptions) (DownloadResult, error) {
	release, err := acquirePathLock(ctx, destPath)
	if err != nil {
		return DownloadResult{}, err
	}
	defer release()

	if opts.Attempts < 1 {
		opts.Attempts = 1
	}
	var lastErr error
	for attempt := 1; attempt <= opts.Attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return DownloadResult{}, err
		}
		res, err := downloadPackageOnce(ctx, sourceURL, destPath)
		if err == nil {
			return res, nil
		}
		if ctx.Err() != nil {
			return DownloadResult{}, ctx.Err()
		}
		lastErr = err
		if attempt < opts.Attempts && opts.Backoff > 0 {
			timer := time.NewTimer(opts.Backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return DownloadResult{}, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return DownloadResult{}, fmt.Errorf("download %s failed after %d attempts: %w", redactURL(sourceURL), opts.Attempts, lastErr)
}

func downloadPackageOnce(ctx context.Context, sourceURL, destPath string) (DownloadResult, error) {
	safeURL := redactURL(sourceURL)
	pathKey := cleanPathKey(destPath)
	headReq, err := http.NewRequestWithContext(ctx, http.MethodHead, sourceURL, http.NoBody)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("head %s: %w", safeURL, unwrapHTTPTransportErr(err))
	}
	head, err := downloadClient.Do(headReq) //nolint:gosec // G704: sourceURL is validated/configured by caller
	if err != nil {
		return DownloadResult{}, fmt.Errorf("head %s: %w", safeURL, unwrapHTTPTransportErr(err))
	}
	_ = head.Body.Close()
	if head.StatusCode == http.StatusNotFound {
		clearVerifiedDownload(pathKey)
		return DownloadResult{Skipped: true}, nil
	}
	if head.StatusCode != http.StatusOK {
		return DownloadResult{}, fmt.Errorf("head %s: unexpected status %d", safeURL, head.StatusCode)
	}

	headETag := strings.TrimSpace(head.Header.Get("ETag"))
	if isStrongETag(headETag) {
		if cached, ok := getVerifiedDownload(pathKey); ok && cached.sourceURL == sourceURL && cached.etag == headETag {
			if localMD5, md5Err := fileMD5(destPath); md5Err == nil && localMD5 == cached.localMD5 {
				return DownloadResult{Written: false, Cached: true}, nil
			}
		}
	}

	getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, http.NoBody)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("get %s: %w", safeURL, unwrapHTTPTransportErr(err))
	}
	resp, err := downloadClient.Do(getReq) //nolint:gosec // G704: sourceURL is validated/configured by caller
	if err != nil {
		return DownloadResult{}, fmt.Errorf("get %s: %w", safeURL, unwrapHTTPTransportErr(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return DownloadResult{}, fmt.Errorf("get %s: unexpected status %d", safeURL, resp.StatusCode)
	}

	tmp, err := os.CreateTemp(filepath.Dir(destPath), ".download-*")
	if err != nil {
		return DownloadResult{}, fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }() // no-op after a successful rename

	if _, copyErr := io.Copy(tmp, resp.Body); copyErr != nil {
		_ = tmp.Close()
		return DownloadResult{}, fmt.Errorf("write temp file: %w", copyErr)
	}
	if closeErr := tmp.Close(); closeErr != nil {
		return DownloadResult{}, fmt.Errorf("close temp file: %w", closeErr)
	}

	newSum, err := fileMD5(tmpPath)
	if err != nil {
		return DownloadResult{}, err
	}
	written := false
	if oldSum, oldErr := fileMD5(destPath); oldErr != nil || oldSum != newSum {
		if renameErr := os.Rename(tmpPath, destPath); renameErr != nil {
			return DownloadResult{}, fmt.Errorf("replace %s: %w", destPath, renameErr)
		}
		written = true
	}

	respETag := strings.TrimSpace(resp.Header.Get("ETag"))
	if isStrongETag(respETag) {
		setVerifiedDownload(pathKey, verifiedDownload{sourceURL: sourceURL, etag: respETag, localMD5: newSum})
	} else {
		clearVerifiedDownload(pathKey)
	}
	return DownloadResult{Written: written}, nil
}

// isStrongETag reports whether etag is a non-empty strong HTTP entity-tag
// (not weak W/...). S3 multipart ETags like `"<hex>-2"` are strong.
func isStrongETag(etag string) bool {
	return etag != "" && !strings.HasPrefix(etag, "W/")
}

func fileMD5(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: path is the configured destPath or temp file
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := md5.New() //nolint:gosec // G401: MD5 used for non-cryptographic zip checksum comparison
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
