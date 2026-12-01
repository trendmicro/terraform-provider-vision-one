// Package acrcleanup deletes the sentry pull tokens from the customer's container
// registries on uninstall.
package acrcleanup

import (
	"context"
	"fmt"
)

// ACR is the registry access the cleanup needs.
type ACR interface {
	ListRegistries(ctx context.Context, location string) ([]string, error)
	ListTokens(ctx context.Context, registry string) ([]string, error)
	DeleteToken(ctx context.Context, registry, token string) error
}

// Cleanup deletes the sentry pull token named "trendmicrotoken<Prefix>" in every registry
// in Location. Any other token is never deleted. A failure is recorded and the cleanup
// continues, so it never blocks an uninstall.
type Cleanup struct {
	ACR      ACR
	Prefix   string
	Location string
}

const tokenNamePrefix = "trendmicrotoken"

func matchesSentryToken(token, prefix string) bool {
	if prefix == "" {
		return false
	}
	return token == tokenNamePrefix+prefix
}

// Result is what the cleanup did: the failures, one line each, naming the registry and the token.
type Result struct {
	Deleted  []string
	Failures []string
}

// Run performs the cleanup. An empty prefix does nothing (it would match every token).
func (c Cleanup) Run(ctx context.Context) Result {
	var res Result
	if c.Prefix == "" {
		res.Failures = append(res.Failures, "[ACR CLEANUP SKIPPED] empty resource prefix")
		return res
	}
	regs, err := c.ACR.ListRegistries(ctx, c.Location)
	if err != nil {
		res.Failures = append(res.Failures, fmt.Sprintf("[ACR CLEANUP FAILED] list registries in %s: %v", c.Location, err))
		return res
	}
	for _, reg := range regs {
		tokens, err := c.ACR.ListTokens(ctx, reg)
		if err != nil {
			res.Failures = append(res.Failures, fmt.Sprintf("[ACR CLEANUP FAILED] list tokens in %s: %v", reg, err))
			continue
		}
		for _, tok := range tokens {
			if !matchesSentryToken(tok, c.Prefix) {
				continue
			}
			if err := c.ACR.DeleteToken(ctx, reg, tok); err != nil {
				res.Failures = append(res.Failures, fmt.Sprintf("[ACR TOKEN DELETE FAILED] %s/%s: %v", reg, tok, err))
				continue
			}
			res.Deleted = append(res.Deleted, reg+"/"+tok)
		}
	}
	return res
}
