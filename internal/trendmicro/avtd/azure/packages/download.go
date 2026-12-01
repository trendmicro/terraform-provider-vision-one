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

// DownloadPackage downloads a package using DefaultDownloadOptions.
func DownloadPackage(ctx context.Context, sourceURL, destPath string) (DownloadResult, error) {
	return DownloadPackageWithOptions(ctx, sourceURL, destPath, DefaultDownloadOptions)
}

// DownloadPackageWithOptions downloads a package from sourceURL to destPath:
//  1. HEAD the source URL; a missing object is a skip, not an error.
//  2. GET it to a temp file in the destination directory.
//  3. Replace the destination only when its MD5 differs (or it does not exist).
//
// Transient errors are retried up to opts.Attempts times with opts.Backoff between attempts;
// a 404 on HEAD or context cancellation returns immediately without retrying.
func DownloadPackageWithOptions(ctx context.Context, sourceURL, destPath string, opts DownloadOptions) (DownloadResult, error) {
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
		return DownloadResult{Skipped: true}, nil
	}
	if head.StatusCode != http.StatusOK {
		return DownloadResult{}, fmt.Errorf("head %s: unexpected status %d", safeURL, head.StatusCode)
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
	if oldSum, err := fileMD5(destPath); err == nil && oldSum == newSum {
		return DownloadResult{Written: false}, nil
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		return DownloadResult{}, fmt.Errorf("replace %s: %w", destPath, err)
	}
	return DownloadResult{Written: true}, nil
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
