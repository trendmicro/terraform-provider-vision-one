package functiontriggers

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Discovery lists resource groups by tag and the function apps in a group.
type Discovery interface {
	ResourceGroups(ctx context.Context, subscription, tag, prefix string) ([]string, error)
	FunctionApps(ctx context.Context, subscription, resourceGroup string) ([]string, error)
}

// SyncConfig is the input to the function trigger sync sequence.
type SyncConfig struct {
	Subscription  string
	PrefixCommon  string
	PrefixSentry  string
	PrefixVnet    string
	SentryOn      bool
	VnetOn        bool
	SentryRegions int
	VnetRegions   int
	FailureDir    string
	RetryDelay    time.Duration
	KeyDelay      time.Duration
	ReadyAttempts int
	ReadyInterval time.Duration
	Sleep         func(time.Duration)
}

// Result is what the run produced: the debug log (kept as Terraform output), the failure
// records, and the failure file (empty when there were none).
type Result struct {
	Log          []string
	Failures     []string // summary lines, shown in the warning
	FileRecords  []string // one line per failed function, written to the failure file
	FailuresFile string
}

const (
	updaterFn = "function-app-updater"
	patternFn = "function-am-pattern-updater"
	vnetFn    = "function-flow-log-config-watcher-http"
)

// Run executes the function trigger sync sequence: pre-fetch token, discover, readiness gate
// (re-reads the apps each attempt), sync updaters, invoke pattern updater and vnet watcher,
// and invoke the updater last. Failures are recorded and never returned as an error, except a
// missing common resource group.
func (c SyncConfig) Run(ctx context.Context, d Discovery, az Azure) (Result, error) {
	var res Result
	var detailed []string
	logf := func(format string, a ...any) { res.Log = append(res.Log, fmt.Sprintf(format, a...)) }
	fail := func(line string) { res.Failures = append(res.Failures, line) }

	logf("")
	logf("==============================================")
	logf("PRIMARY REGION SYNC CONFIGURATION")
	logf("==============================================")
	logf("DEBUG: subscription_id               = %s", c.Subscription)
	logf("DEBUG: resource_prefix               = %s", c.PrefixCommon)
	logf("DEBUG: sentry_enabled                = %t", c.SentryOn)
	logf("DEBUG: vnet_enabled                  = %t", c.VnetOn)
	logf("DEBUG: deployment_mode               = single-subscription")
	logf("==============================================")

	logf("")
	logf("DEBUG: Pre-fetching Azure authentication token...")
	if err := az.Preflight(ctx); err != nil {
		logf("WARNING: Token pre-fetch failed: %v", err)
	} else {
		logf("DEBUG: Successfully pre-fetched authentication token")
	}

	// Step 1: discover resource groups by tag and prefix.
	logf("")
	logf("Step 1: Discovering resource groups...")
	commonRGs, err := d.ResourceGroups(ctx, c.Subscription, "v1-common", c.PrefixCommon)
	if err != nil {
		return res, err
	}
	rgCommon, err := PickCommonRG(commonRGs)
	if err != nil {
		return res, fmt.Errorf("ERROR: no common resource group found for prefix '%s' in subscription %s", c.PrefixCommon, c.Subscription)
	}
	var sentryRGs []string
	if c.SentryOn {
		if sentryRGs, err = d.ResourceGroups(ctx, c.Subscription, "avtd", c.PrefixSentry); err != nil {
			return res, err
		}
	}
	rgVnet := ""
	if c.VnetOn {
		var vnetRGs []string
		vnetRGs, err = d.ResourceGroups(ctx, c.Subscription, "vnet", c.PrefixVnet)
		if err != nil {
			return res, err
		}
		if len(vnetRGs) > 0 {
			rgVnet = vnetRGs[0]
		}
	}
	logf("DEBUG: rg_common       = %s", rgCommon)
	logf("DEBUG: rg_sentry_list  = %s", strings.Join(sentryRGs, " "))
	logf("DEBUG: rg_vnet         = %s", rgVnet)

	appsOf := func(rg string) ([]string, error) {
		if rg == "" {
			return nil, nil
		}
		return d.FunctionApps(ctx, c.Subscription, rg)
	}
	// countNow re-reads the flex app totals; the readiness gate calls it on every attempt.
	// A transient list error during polling is logged and treated as 0 for that RG so the
	// readiness loop can retry on the next attempt.
	countNow := func() Counts {
		var s int
		for _, rg := range sentryRGs {
			names, listErr := appsOf(rg)
			if listErr != nil {
				logf("WARNING: listing function apps in %s: %v", rg, listErr)
			}
			s += CountFlexApps(names)
		}
		vnetNames, listErr := appsOf(rgVnet)
		if listErr != nil {
			logf("WARNING: listing function apps in %s: %v", rgVnet, listErr)
		}
		return Counts{Sentry: s, Vnet: CountFlexApps(vnetNames)}
	}

	// Step 2: discover updaters, scanners, vnet watchers.
	logf("")
	logf("Step 2: Discovering function apps...")
	commonApps, err := appsOf(rgCommon)
	if err != nil {
		return res, fmt.Errorf("discovering function apps in %s: %w", rgCommon, err)
	}
	updaters := FilterByName(commonApps, "updater-fx")
	var scanners, scannerRGs []string
	for _, rg := range sentryRGs {
		var names []string
		names, err = appsOf(rg)
		if err != nil {
			return res, fmt.Errorf("discovering function apps in %s: %w", rg, err)
		}
		for _, n := range FilterByName(names, "disk-scanner-fx") {
			scanners = append(scanners, n)
			scannerRGs = append(scannerRGs, rg)
		}
	}
	vnetApps, err := appsOf(rgVnet)
	if err != nil {
		return res, fmt.Errorf("discovering function apps in %s: %w", rgVnet, err)
	}
	watchers := FilterByName(vnetApps, "vnet-watch-fx")

	logf("DEBUG: updaters found      = %d: %s", len(updaters), strings.Join(updaters, " "))
	if c.SentryOn {
		logf("DEBUG: scanners found      = %d: %s", len(scanners), strings.Join(scanners, " "))
	}
	if c.VnetOn {
		logf("DEBUG: vnet watchers found = %d: %s", len(watchers), strings.Join(watchers, " "))
	}
	if len(updaters) == 0 {
		logf("WARNING: No updater functions found in %s", rgCommon)
	}

	// Step 2.5: cross-region readiness gate.
	logf("")
	logf("Step 2.5: Waiting for cross-region function apps to be ready...")
	sentryExp, vnetExp := ExpectedTotals(c.SentryOn, c.VnetOn, c.SentryRegions, c.VnetRegions)
	expected := Expected{Sentry: sentryExp, Vnet: vnetExp, SentryOn: c.SentryOn, VnetOn: c.VnetOn}
	logf("DEBUG: expected_sentry_apps  = %d", expected.Sentry)
	logf("DEBUG: expected_vnet_apps    = %d", expected.Vnet)
	wait, err := WaitForReadiness(ctx, WaitOptions{MaxAttempts: c.ReadyAttempts, Interval: c.ReadyInterval, Sleep: c.Sleep}, expected, countNow)
	if err != nil {
		return res, err
	}
	if wait.Ready {
		logf("DEBUG: cross-region readiness achieved after %d attempt(s)", wait.Attempts)
	} else {
		logf("WARNING: discovered %d/%d sentry function apps after %ds; proceeding anyway. Missing apps will sync on the next hourly updater run.",
			wait.Counts.Sentry, expected.Sentry, c.ReadyAttempts*int(c.ReadyInterval.Seconds()))
		fail(fmt.Sprintf("[INCOMPLETE DISCOVERY] sentry_apps %d/%d | vnet_apps %d/%d", wait.Counts.Sentry, expected.Sentry, wait.Counts.Vnet, expected.Vnet))
	}
	if c.SentryOn {
		logf("DEBUG: sentry apps final   = %d/%d  (scanners discovered for Step 4: %d)", wait.Counts.Sentry, expected.Sentry, len(scanners))
	}
	if c.VnetOn {
		logf("DEBUG: vnet apps final     = %d/%d  (vnet watchers discovered for Step 4: %d)", wait.Counts.Vnet, expected.Vnet, len(watchers))
	}

	runner := Runner{Azure: az, RetryDelay: c.RetryDelay, KeyDelay: c.KeyDelay, Sleep: c.Sleep,
		Log: func(s string) { res.Log = append(res.Log, s) },
		Fail: func(kind, function, rg, target string) {
			line := fmt.Sprintf("[%s] Function: %s", kind, function)
			if target != "" {
				line += fmt.Sprintf(" (%s)", target)
			}
			line += fmt.Sprintf(" | RG: %s | Prefix: %s | Subscription: %s | %s", rg, c.PrefixCommon, c.Subscription, time.Now().UTC().Format("2006-01-02 15:04:05 UTC"))
			detailed = append(detailed, line)
		}}

	// Step 3: sync updater triggers; one retry round after a 30 s cooldown.
	logf("")
	logf("Step 3: Syncing updater triggers...")
	syncFailed := false
	for _, u := range updaters {
		logf("")
		logf("  Syncing triggers: %s (RG: %s)", u, rgCommon)
		if err := runner.SyncOne(ctx, u, rgCommon); err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			syncFailed = true
		} else {
			logf("  ✓ Synced triggers for %s", u)
		}
	}
	if syncFailed {
		logf("")
		logf("  Retrying failed updater sync after 30s cooldown...")
		if err := sleepCtx(ctx, c.Sleep, 30*time.Second); err != nil {
			return res, err
		}
		syncFailed = false
		for _, u := range updaters {
			if err := runner.SyncOne(ctx, u, rgCommon); err != nil {
				if ctx.Err() != nil {
					return res, ctx.Err()
				}
				syncFailed = true
			} else {
				logf("  ✓ Synced triggers for %s", u)
			}
		}
		if syncFailed {
			logf("WARNING: Updater sync failed after retry. Deployment will continue.")
			fail("[SYNC FAILED] Updater sync | Prefix: " + c.PrefixCommon + " | Subscription: " + c.Subscription)
		}
	}

	// Step 4: pattern updater on each scanner, vnet watcher on each watcher.
	logf("")
	logf("Step 4: Invoking scanners and vnet watchers (populate dependencies)...")
	invokeFailed := false
	for i, s := range scanners {
		logf("")
		logf("  Invoking %s → %s (RG: %s)", s, patternFn, scannerRGs[i])
		if err := runner.Invoke(ctx, s, patternFn, scannerRGs[i]); err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			invokeFailed = true
		} else {
			logf("  ✓ Invoked %s → %s", s, patternFn)
		}
	}
	for _, w := range watchers {
		logf("")
		logf("  Invoking %s → %s (RG: %s)", w, vnetFn, rgVnet)
		if err := runner.Invoke(ctx, w, vnetFn, rgVnet); err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			invokeFailed = true
		} else {
			logf("  ✓ Invoked %s → %s", w, vnetFn)
		}
	}

	// Step 5: the updater last; it syncs every other app.
	logf("")
	logf("Step 5: Invoking updater (triggers sync of all other function apps)...")
	for _, u := range updaters {
		logf("")
		logf("  Invoking %s → %s (RG: %s)", u, updaterFn, rgCommon)
		if err := runner.Invoke(ctx, u, updaterFn, rgCommon); err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			invokeFailed = true
		} else {
			logf("  ✓ Invoked %s → %s", u, updaterFn)
		}
	}
	if invokeFailed {
		logf("WARNING: One or more function invoke operations failed. Deployment will continue. Failed functions will retry on their next scheduled run.")
		fail("[INVOKE FAILED] One or more function invoke operations failed")
	}

	logf("")
	logf("==============================================")
	logf("Sync completed for subscription: %s", c.Subscription)
	logf("==============================================")

	// Record failures to the local file; the apply still continues. Each failed function
	// gets its own line (what failed, where); the summary lines stay for the warning.
	// The file gets the per-function lines and the summary lines (discovery, invoke), each
	// once. Failures keeps the summary lines for the warning.
	res.FileRecords = append(append([]string{}, detailed...), res.Failures...)
	// The warning names what failed: the per-function lines first, then the summary lines.
	res.Failures = res.FileRecords
	for _, line := range res.FileRecords {
		path, err := RecordFailure(c.FailureDir, c.Subscription, c.PrefixCommon, line)
		if err != nil {
			logf("WARNING: could not record failure to %s: %v", c.FailureDir, err)
			break
		}
		res.FailuresFile = path
	}
	return res, nil
}
