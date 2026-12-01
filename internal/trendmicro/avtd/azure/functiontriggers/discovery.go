// Package functiontriggers orchestrates function trigger synchronization and
// invocation across regions. Pure discovery, counting, readiness checks, and failure
// formatting live here without direct Azure SDK dependencies.
package functiontriggers

import (
	"errors"
	"strings"
)

// FilterByName returns the names that contain the given fragment.
func FilterByName(names []string, fragment string) []string {
	var out []string
	for _, n := range names {
		if strings.Contains(n, fragment) {
			out = append(out, n)
		}
	}
	return out
}

// CountFlexApps counts apps whose name ends with -fx.
// Function apps with legacy -fc names being torn down during migration are excluded.
func CountFlexApps(names []string) int {
	n := 0
	for _, s := range names {
		if strings.HasSuffix(s, "-fx") {
			n++
		}
	}
	return n
}

// PickCommonRG returns the first common resource group.
// No match is an error.
func PickCommonRG(rgs []string) (string, error) {
	if len(rgs) == 0 {
		return "", errors.New("no common resource group found for this prefix")
	}
	return rgs[0], nil
}

// ExpectedTotals returns the flex app totals the readiness gate waits for.
// Sentry: regions*5 + 2 (the primary region adds dispatch and res-col); vnet: regions*3.
// A disabled feature expects 0.
func ExpectedTotals(sentryOn, vnetOn bool, sentryRegions, vnetRegions int) (sentry, vnet int) {
	if sentryOn {
		sentry = sentryRegions*5 + 2
	}
	if vnetOn {
		vnet = vnetRegions * 3
	}
	return sentry, vnet
}
