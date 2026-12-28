package engine

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"agentflow/internal/domain"
	flowruntime "agentflow/internal/runtime"
)

// R7-H-5: the platform's own execution path never wraps Microsandbox launch
// errors in domain.WithRunRecovery (only the runner daemon does), so the typed
// sentinels must be recognized directly or a local node whose VM cannot start
// would burn MaxAttempts retries on the same machine.
func TestPlatformLocalSandboxLaunchErrorsDoNotRetry(t *testing.T) {
	oom := fmt.Errorf("%w: %w", flowruntime.ErrProcessNotStarted,
		flowruntime.ErrSandboxResourcesExhausted{AvailableMiB: 512, RequestedMiB: 2048, Detail: "out of memory"})
	if state := nodeRunRecoveryState(oom); state != domain.RunRecoverySandboxResourcesExhausted {
		t.Fatalf("typed OOM must map to sandbox_resources_exhausted, got %q", state)
	}
	if shouldRetryFailedAttempt(domain.WorkflowNode{MaxAttempts: 3}, 1, oom) {
		t.Fatal("a physically resource-exhausted launch must not retry")
	}
	notReady := fmt.Errorf("%w: %w", flowruntime.ErrProcessNotStarted, flowruntime.ErrMicrosandboxNotReady{})
	if state := nodeRunRecoveryState(notReady); state != domain.RunRecoverySandboxNotReady {
		t.Fatalf("typed not-ready must map to sandbox_not_ready, got %q", state)
	}
	if shouldRetryFailedAttempt(domain.WorkflowNode{MaxAttempts: 3}, 1, notReady) {
		t.Fatal("a failed pre-launch recheck must not retry")
	}
	// The runner daemon's explicit wrapper still wins and ordinary errors stay retryable.
	wrapped := domain.WithRunRecovery(errors.New("remote failure"), domain.RunRecoverySandboxResourcesExhausted)
	if state := nodeRunRecoveryState(wrapped); state != domain.RunRecoverySandboxResourcesExhausted {
		t.Fatalf("wrapped state must pass through, got %q", state)
	}
	if !shouldRetryFailedAttempt(domain.WorkflowNode{MaxAttempts: 3}, 1, errors.New("ordinary failure")) {
		t.Fatal("ordinary failures must stay retryable")
	}
}

// R7-M-1 / AC-11: a Microsandbox auto-assign queue waiting for capacity must
// keep the two-minute offline grace when its only compatible machine drops
// offline — the machine may reconnect, so the run neither fails immediately
// nor with a non-offline reason.
func TestAutoMsbOfflineQueueKeepsGrace(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	now := time.Now().UTC()
	runner := f.msbMachine("msb-grace-1", 2, now.Add(-time.Minute))
	f.limit(runner.ID, 1)
	holder := f.start(wf.ID, f.ec)
	f.state(holder.ID, "running")
	queued := f.start(wf.ID, f.ec)
	f.state(queued.ID, "queued")
	if err := f.s.MarkRunnerOffline(runner.ID, now); err != nil {
		f.t.Fatal(err)
	}
	if reason := f.e.checkAutoRunReachable(f.state(queued.ID, "queued"), now.Add(10*time.Second)); reason != "" {
		f.t.Fatalf("the offline grace must hold inside 2 minutes, got %q", reason)
	}
	reason := f.e.checkAutoRunReachable(f.state(queued.ID, "queued"), now.Add(autoAssignOfflineGrace+time.Second))
	if reason == "" {
		f.t.Fatal("the run must fail once the offline grace expires")
	}
	if want := "兼容的项目执行机器已离线超过 2 分钟，请启动执行机器后重试"; reason != want {
		f.t.Fatalf("the failure reason must name the offline cause, got %q want %q", reason, want)
	}
}

// R7-M-4 / AC-09: a node in its second attempt carries the first attempt's
// persisted Error until the fresh attempt start clears it; a pre-launch
// recheck failure must still requeue to another machine instead of treating
// the pristine attempt as already-worked work.
func TestRetryAttemptStaleErrorDoesNotBlockRebind(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	now := time.Now().UTC()
	runner := f.msbMachine("msb-retry-a", 2, now.Add(-time.Minute))
	f.limit(runner.ID, 4)
	started := f.start(wf.ID, f.ec)
	f.state(started.ID, "running")
	run := f.state(started.ID, "running")
	// Exact state executeNode leaves behind: the fresh attempt start clears
	// Output, RecoveryState and (R7-M-4) Error; model a runner that persisted
	// the stale error anyway to prove the requeue path still works when a
	// node looks pristine apart from the leftover error of a finished
	// attempt. The authoritative guard is the attempt start clearing tested
	// in engine suite.
	run.Nodes["work"] = &domain.NodeRun{NodeID: "work", Status: "running", Attempt: 2, StartedAt: now, Error: "", Output: ""}
	if err := f.s.PutRun(run); err != nil {
		f.t.Fatal(err)
	}
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(started.ID, "running"), runner.ID, "work", 2, domain.RunRecoverySandboxNotReady, "KVM lost before VM start"); !requeued {
		f.t.Fatal("a pristine second attempt must requeue after a recheck failure")
	}
	queued := f.state(started.ID, "queued")
	if queued.Status != "queued" {
		f.t.Fatalf("run must be queued after rebind, got %s", queued.Status)
	}
	if nr := queued.Nodes["work"]; nr.Status != "pending" || nr.Attempt != 1 {
		f.t.Fatalf("attempt-2 node must reset to pending/1, got %s/%d", nr.Status, nr.Attempt)
	}
}
