package runner

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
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

// failingMsbStub is a sandbox stub whose first Exec fails with the typed
// Microsandbox lazy-start resource exhaustion (R6-M-6): the MCP InstallScript
// provision is the first sandbox.Exec of a task, so the VM may be created
// exactly there and the failure must survive as the typed recovery state.
type failingMsbStub struct{ execs atomic.Int32 }

func (s *failingMsbStub) ID() string                          { return "stub-msb" }
func (s *failingMsbStub) Workspace() string                   { return "" }
func (s *failingMsbStub) Driver() string                      { return domain.SandboxDriverMicrosandbox }
func (s *failingMsbStub) Close(context.Context) error         { return nil }
func (s *failingMsbStub) Recreate(context.Context) error      { return nil }
func (s *failingMsbStub) BindWorkspace(context.Context) error { return nil }
func (s *failingMsbStub) IsolationEnv() map[string]string     { return nil }
func (s *failingMsbStub) Exec(ctx context.Context, command flowruntime.CommandSpec, sink flowruntime.EventSink) (string, error) {
	s.execs.Add(1)
	return "", fmt.Errorf("%w: %w", flowruntime.ErrProcessNotStarted,
		flowruntime.ErrSandboxResourcesExhausted{AvailableMiB: 512, RequestedMiB: 2048, Detail: "out of memory"})
}

// R6-M-6 regression: ProvisionMCPAssets runs the MCP InstallScript through
// sandbox.Exec — the lazy VM start can fail there with physical resource
// exhaustion. The wrapped error must still classify to
// sandbox_resources_exhausted so the daemon call sites' recoveryState mapping
// (executeTerminal/executeInvocation) reaches the engine's no-retry rule
// instead of degrading to an ordinary node failure.
func TestProvisionMCPInstallScriptResourceExhaustionClassifiesWithoutRetry(t *testing.T) {
	workspace := t.TempDir()
	stub := &failingMsbStub{}
	assets := domain.AgentAssetBundle{MCPServers: []domain.MCPServerDefinition{{
		ID: "mcp-1", Name: "Installer", Transport: "stdio", InstallScript: "echo installed",
	}}}
	err := flowruntime.ProvisionMCPAssets(context.Background(), stub, workspace, assets, nil)
	if err == nil {
		t.Fatal("the provision exec must fail with the stub's resource exhaustion")
	}
	var exhausted flowruntime.ErrSandboxResourcesExhausted
	if !errors.As(err, &exhausted) {
		t.Fatalf("typed resource exhaustion must survive the provision wrap: %v", err)
	}
	if got := runnerErrorRecoveryState(err); got != domain.RunRecoverySandboxResourcesExhausted {
		t.Fatalf("runnerErrorRecoveryState = %q, want sandbox_resources_exhausted", got)
	}
	if stub.execs.Load() != 1 {
		t.Fatalf("the install script exec must run once, got %d", stub.execs.Load())
	}
}
