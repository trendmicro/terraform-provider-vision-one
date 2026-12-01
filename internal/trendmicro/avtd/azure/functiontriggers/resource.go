package functiontriggers

import (
	"context"
	"strings"
)

// runOutput is what the resource exposes after a run.
type runOutput struct {
	Log         string
	LogLines    []string
	FailureFile string
	Failures    []string
}

// runSequence runs the sequence once and returns its debug log (Terraform output) and the
// failure file path (empty when nothing failed). The resource create calls it.
func runSequence(ctx context.Context, cfg SyncConfig, d Discovery, az Azure) (runOutput, error) {
	res, err := cfg.Run(ctx, d, az)
	if err != nil {
		return runOutput{}, err
	}
	return runOutput{Log: strings.Join(res.Log, "\n"), LogLines: res.Log, FailureFile: res.FailuresFile, Failures: res.Failures}, nil
}
