package runner

import (
	"errors"
	"fmt"
	"testing"

	"agentflow/internal/domain"
	flowruntime "agentflow/internal/runtime"
)

// H-2 regression: the Microsandbox driver starts the VM lazily on the first
// Exec, so a physical resource exhaustion or a pre-launch recheck rejection
// surfaces as a sandbox.Exec error wrapped by errProcessNotStarted — and the
// daemon must still classify it as the typed recovery state, or the engine
// would retry a terminal resource shortage as an ordinary node failure.
func TestRunnerErrorRecoveryStateKeepsSandboxLaunchStates(t *testing.T) {
	exhausted := flowruntime.ErrSandboxResourcesExhausted{
		AvailableMiB: 612, RequestedMiB: 2048,
		Detail: "failed to reserve memory for the sandbox",
	}
	notReady := flowruntime.ErrMicrosandboxNotReady{Report: nil}
	cases := []struct {
		name  string
		err   error
		state string
	}{
		{"lazy-start resource exhaustion", fmt.Errorf("%w: %w", flowruntime.ErrProcessNotStarted, exhausted), domain.RunRecoverySandboxResourcesExhausted},
		{"pre-launch recheck rejection", fmt.Errorf("%w: %w", flowruntime.ErrProcessNotStarted, notReady), domain.RunRecoverySandboxNotReady},
		{"max turns still wins", flowruntime.ErrMaxTurns, domain.RunRecoveryRetryDecision},
		{"plain error has none", errors.New("boom"), domain.RunRecoveryNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runnerErrorRecoveryState(tc.err); got != tc.state {
				t.Fatalf("runnerErrorRecoveryState(%v) = %q, want %q", tc.err, got, tc.state)
			}
		})
	}
}
