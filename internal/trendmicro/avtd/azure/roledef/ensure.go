// Package roledef keeps the AVTD custom role definitions in place.
package roledef

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
)

func isRoleAlreadyExistsError(err error) bool {
	var respErr *azcore.ResponseError
	if errors.As(err, &respErr) && respErr.ErrorCode == "RoleDefinitionWithSameNameExists" {
		return true
	}
	return strings.Contains(err.Error(), "RoleDefinitionWithSameNameExists")
}

// Roles is the role-definition API needed to inspect, create, update, and delete roles
// (backed by the Azure RoleDefinitions client in production or a fake in tests).
type Roles interface {
	Get(ctx context.Context, name string) (exists bool, err error)
	Create(ctx context.Context, name string, definition []byte) error
	Update(ctx context.Context, name string, definition []byte) error
	Delete(ctx context.Context, name string) error
}

// Ensure makes a custom role match its definition. An existing role is updated in place,
// and a missing role is created. A create that hits "already exists" (propagation lag)
// retries as an update; a failing update is retried up to MaxAttempts with RetryDelay
// between tries; a 60 s buffer follows each write. A role is never deleted here.
type Ensure struct {
	Roles       Roles
	Name        string
	Definition  []byte
	RetryDelay  time.Duration
	MaxAttempts int
	Buffer      time.Duration
	Sleep       func(time.Duration)
}

func sleepCtx(ctx context.Context, sleep func(time.Duration), d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if sleep != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		sleep(d)
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Run creates or updates the role.
func (e Ensure) Run(ctx context.Context) error {
	if _, err := toSDKDefinition(e.Definition, e.Name); err != nil {
		return err
	}
	exists, err := e.Roles.Get(ctx, e.Name)
	if err != nil {
		return fmt.Errorf("role %s: lookup: %w", e.Name, err)
	}
	if exists {
		if err := e.updateWithRetry(ctx); err != nil {
			return err
		}
	} else {
		createErr := e.Roles.Create(ctx, e.Name, e.Definition)
		switch {
		case createErr == nil:
		case isRoleAlreadyExistsError(createErr):
			// The list API has not caught up with this apply's own create yet: update instead.
			if err := e.updateWithRetry(ctx); err != nil {
				return err
			}
		default:
			return fmt.Errorf("role %s: create: %w", e.Name, createErr)
		}
	}
	return sleepCtx(ctx, e.Sleep, e.Buffer)
}

func (e Ensure) updateWithRetry(ctx context.Context) error {
	maxAttempts := e.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var last error
	for i := 1; i <= maxAttempts; i++ {
		err := e.Roles.Update(ctx, e.Name, e.Definition)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		last = err
		if i < maxAttempts {
			if err := sleepCtx(ctx, e.Sleep, e.RetryDelay); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("role %s: update failed after %d attempts (propagation lag exceeded): %w", e.Name, maxAttempts, last)
}

// Destroy deletes the role by name.
func (e Ensure) Destroy(ctx context.Context) error {
	if err := e.Roles.Delete(ctx, e.Name); err != nil {
		return errors.New("role " + e.Name + ": delete: " + err.Error())
	}
	return nil
}
