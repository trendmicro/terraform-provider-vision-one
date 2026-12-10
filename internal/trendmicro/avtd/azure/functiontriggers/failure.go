package functiontriggers

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// validateLogComponent rejects empty, traversal, or path-separator values so a log filename
// built from subscription and prefix cannot escape FailureDir.
func validateLogComponent(name, val string) error {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || trimmed == "." || trimmed == ".." ||
		strings.ContainsAny(val, `/\`) || strings.Contains(val, "..") ||
		filepath.Base(val) != val {
		return fmt.Errorf("invalid %s for log path", name)
	}
	return nil
}

// FormatFailure builds one failure log line with an explicit UTC timestamp.
func FormatFailure(kind, function, rg, prefix, subscription string, at time.Time) string {
	return fmt.Sprintf("[%s] Function: %s | RG: %s | Prefix: %s | Subscription: %s | %s",
		kind, function, rg, prefix, subscription, at.UTC().Format("2006-01-02 15:04:05 UTC"))
}

// FailureLogPath returns <dir>/<subscription>_<prefix>_sync_failures.log after
// validating both path components.
func FailureLogPath(dir, subscription, prefix string) (string, error) {
	if err := validateLogComponent("subscription", subscription); err != nil {
		return "", err
	}
	if err := validateLogComponent("prefix", prefix); err != nil {
		return "", err
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%s_sync_failures.log", subscription, prefix)), nil
}

// ClearFailureLog removes any stale <dir>/<subscription>_<prefix>_sync_failures.log
// from a previous run so a clean apply does not leave an old failure file behind.
func ClearFailureLog(dir, subscription, prefix string) error {
	path, err := FailureLogPath(dir, subscription, prefix)
	if err != nil {
		return err
	}
	if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
		return rmErr
	}
	return nil
}

// RecordFailure appends one line to <dir>/<subscription>_<prefix>_sync_failures.log. The
// header is written once, on the first record. It returns the file path. A failure is
// recorded, never returned as an error to the apply (current tolerant behaviour).
func RecordFailure(dir, subscription, prefix, line string) (string, error) {
	path, err := FailureLogPath(dir, subscription, prefix)
	if err != nil {
		return "", err
	}
	if mkErr := os.MkdirAll(dir, 0o750); mkErr != nil {
		return "", mkErr
	}
	_, statErr := os.Stat(path)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: path is built from subscription and prefix under FailureDir
	if err != nil {
		return "", err
	}
	if os.IsNotExist(statErr) {
		header := fmt.Sprintf(
			"Sync failures for subscription: %s | Prefix: %s\nTimestamp: %s\n----------------------------------------\n",
			subscription, prefix, time.Now().UTC().Format("2006-01-02 15:04:05 UTC"),
		)
		if _, err := fmt.Fprint(f, header); err != nil {
			_ = f.Close()
			return "", err
		}
	}
	if _, err := fmt.Fprintln(f, line); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return path, nil
}
