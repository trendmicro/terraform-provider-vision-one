package functiontriggers

import (
	"fmt"
	"os"
	"path/filepath"
)

// RunLogPath is the per-subscription run log: the full debug output of the last run.
// It is overwritten on each run, so it always shows the latest sync.
func RunLogPath(dir, subscription, prefix string) string {
	return filepath.Join(dir, fmt.Sprintf("%s_%s_sync_last_run.log", filepath.Base(subscription), filepath.Base(prefix)))
}

// WriteRunLog writes the debug log of one run and returns the path.
func WriteRunLog(dir, subscription, prefix string, lines []string) (string, error) {
	if err := validateLogComponent("subscription", subscription); err != nil {
		return "", err
	}
	if err := validateLogComponent("prefix", prefix); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	path := RunLogPath(dir, subscription, prefix)
	body := ""
	for _, l := range lines {
		body += l + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return "", err
	}
	return path, nil
}
