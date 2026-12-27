package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/lock"
)

// PolicyTick runs the limit stop and the inactivity policy once against the
// persisted operator profile. It backs the idle user timer and fails when
// operator.json is unreadable rather than falling back to default paths.
func PolicyTick(ctx context.Context, home string) error {
	return SystemBackend().PolicyTick(ctx, home)
}

func (b Backend) PolicyTick(ctx context.Context, home string) error {
	controller, _, cleanup, err := b.activatedController(ctx, home)
	if errors.Is(err, errOperationRunning) {
		// The next tick runs in 60 seconds. A command that changes the
		// workload can hold the gate for longer than that.
		_, _ = fmt.Fprintln(os.Stderr, "policy tick skipped:", err)
		return nil
	}
	if err != nil {
		return err
	}
	defer cleanup()
	// The limit stop can stop a unit whose limits fail. The inactivity
	// policy can cold-stop an inactive workload to Idle.
	return controller.TickWithLimits(ctx, os.Stderr)
}

// gateWait is how long a background run waits for the operation gate. The
// status poll of the desktop holds it for some milliseconds every 5 seconds.
var gateWait = 10 * time.Second

// errOperationRunning reports a gate that another command held for all of
// gateWait.
var errOperationRunning = errors.New("another supervisor command is running")

func waitForGate(ctx context.Context, statePath string) (*lock.File, error) {
	wait, cancel := context.WithTimeout(ctx, gateWait)
	defer cancel()
	gate, err := lock.AcquireContext(wait, statePath+".lock", false)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return nil, errOperationRunning
	}
	return gate, err
}
