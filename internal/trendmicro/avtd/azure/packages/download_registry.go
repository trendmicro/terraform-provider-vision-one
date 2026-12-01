package packages

import "sync"

// completedDownloads records which downloads succeeded in this provider process.
// A package sync for a zip checks it so its upload cannot run before the download.
var (
	downloadsMu        sync.Mutex
	completedDownloads = map[string]bool{}
)

// markDownloadDone records that the download for path completed.
func markDownloadDone(path string) {
	downloadsMu.Lock()
	defer downloadsMu.Unlock()
	completedDownloads[path] = true
}

// downloadDone reports whether the download for path completed in this process.
func downloadDone(path string) bool {
	downloadsMu.Lock()
	defer downloadsMu.Unlock()
	return completedDownloads[path]
}
