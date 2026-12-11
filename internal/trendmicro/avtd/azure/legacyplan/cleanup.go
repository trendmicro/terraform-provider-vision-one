// Package legacyplan deletes legacy shared App Service plans once their apps are gone.
// Terraform cannot order that delete after a `moved` re-address, and Azure answers
// 409 if the plan still has apps.
package legacyplan

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrPlanHasApps is returned by Plans.Delete on 409 (apps still assigned).
var ErrPlanHasApps = errors.New("app service plan still has apps assigned")

// Plans is the App Service plan access the cleanup needs.
type Plans interface {
	// Get returns found=false if the plan or its resource group does not exist.
	Get(ctx context.Context, resourceGroup, name string) (skuName string, found bool, err error)
	// ListApps returns the apps on the plan (none if the plan is gone).
	ListApps(ctx context.Context, resourceGroup, name string) ([]string, error)
	// Delete deletes the plan (already gone is not an error); wraps ErrPlanHasApps on 409.
	Delete(ctx context.Context, resourceGroup, name string) error
}

type Options struct {
	Timeout  time.Duration
	Interval time.Duration
	// Logf, if set, receives progress lines.
	Logf func(format string, args ...any)
}

// DefaultOptions waits up to 20 minutes, polling every 15s: nothing orders this resource
// after the old apps' destroys, which can queue behind other operations in the apply.
func DefaultOptions() Options {
	return Options{Timeout: 20 * time.Minute, Interval: 15 * time.Second}
}

const (
	StatusDeleted  = "deleted"
	StatusNotFound = "not_found"
)

type Cleanup struct {
	Plans         Plans
	ResourceGroup string
	Name          string
	// AllowedSKUs: only plans with one of these SKU names are deleted (case-insensitive).
	AllowedSKUs []string
}

// Run deletes the plan once it has no apps. It returns StatusNotFound if there is no plan,
// StatusDeleted after deleting it, or an error (SKU not allowed, timeout, Azure error).
func (c Cleanup) Run(ctx context.Context, opts Options) (string, error) {
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if c.ResourceGroup == "" || c.Name == "" {
		return "", errors.New("resource_group_name and plan_name must not be empty")
	}
	target := c.ResourceGroup + "/" + c.Name

	sku, found, err := c.Plans.Get(ctx, c.ResourceGroup, c.Name)
	if err != nil {
		return "", fmt.Errorf("get app service plan %s: %w", target, err)
	}
	if !found {
		logf("legacy app service plan %s not found; nothing to delete", target)
		return StatusNotFound, nil
	}
	if !skuAllowed(sku, c.AllowedSKUs) {
		return "", fmt.Errorf("refusing to delete app service plan %s: SKU %q is not in allowed_sku_names %v", target, sku, c.AllowedSKUs)
	}

	deadline := time.Now().Add(opts.Timeout)
	var apps []string
	for {
		apps, err = c.Plans.ListApps(ctx, c.ResourceGroup, c.Name)
		if err != nil {
			return "", fmt.Errorf("list apps on app service plan %s: %w", target, err)
		}
		if len(apps) == 0 {
			err = c.Plans.Delete(ctx, c.ResourceGroup, c.Name)
			if err == nil {
				logf("deleted legacy app service plan %s", target)
				return StatusDeleted, nil
			}
			if !errors.Is(err, ErrPlanHasApps) {
				return "", fmt.Errorf("delete app service plan %s: %w", target, err)
			}
			// The app list can lag Azure's check; keep waiting.
			logf("app service plan %s: delete refused because apps are still assigned; retrying", target)
		} else {
			logf("app service plan %s: waiting for %d app(s) to be deleted: %s", target, len(apps), strings.Join(apps, ", "))
		}

		if !time.Now().Add(opts.Interval).Before(deadline) {
			if len(apps) == 0 {
				return "", fmt.Errorf("app service plan %s: no apps listed, but delete was still refused with 409 Conflict after %s", target, opts.Timeout)
			}
			return "", fmt.Errorf("app service plan %s still has apps assigned after %s: %s", target, opts.Timeout, strings.Join(apps, ", "))
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(opts.Interval):
		}
	}
}

func skuAllowed(sku string, allowed []string) bool {
	sku = strings.TrimSpace(sku)
	if sku == "" {
		return false
	}
	for _, a := range allowed {
		if strings.EqualFold(strings.TrimSpace(a), sku) {
			return true
		}
	}
	return false
}

type PlanRef struct {
	ResourceGroup string
	Name          string
}

func (p PlanRef) Key() string { return p.ResourceGroup + "/" + p.Name }

// RunAll cleans up all plans concurrently, so one resource (one parallelism slot) covers a
// stack. Results are keyed "<resource group>/<name>"; each failed plan adds one error
// instead. Duplicate refs (case-insensitive) are handled once.
func RunAll(ctx context.Context, plans Plans, refs []PlanRef, allowedSKUs []string, opts Options) (map[string]string, []error) {
	refs = dedupeRefs(refs)
	type outcome struct {
		key    string
		status string
		err    error
	}
	ch := make(chan outcome, len(refs))
	for _, ref := range refs {
		go func(ref PlanRef) {
			status, err := Cleanup{Plans: plans, ResourceGroup: ref.ResourceGroup, Name: ref.Name, AllowedSKUs: allowedSKUs}.Run(ctx, opts)
			ch <- outcome{key: ref.Key(), status: status, err: err}
		}(ref)
	}
	results := map[string]string{}
	var errs []error
	for range refs {
		o := <-ch
		if o.err != nil {
			errs = append(errs, o.err)
			continue
		}
		results[o.key] = o.status
	}
	return results, errs
}

func dedupeRefs(refs []PlanRef) []PlanRef {
	seen := make(map[string]struct{}, len(refs))
	out := make([]PlanRef, 0, len(refs))
	for _, ref := range refs {
		k := strings.ToLower(ref.Key())
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, ref)
	}
	return out
}
