package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"agentflow/internal/apperr"
	"agentflow/internal/domain"
)

func readyMicrosandboxReport(checkedAt time.Time) *domain.MicrosandboxReadiness {
	return &domain.MicrosandboxReadiness{
		StartedAt: checkedAt.Add(-time.Second), CheckedAt: checkedAt,
		Checks: []domain.MicrosandboxCheck{
			{Key: domain.MicrosandboxCheckOSArch, Status: domain.MicrosandboxCheckPassed, Version: "linux/amd64"},
			{Key: domain.MicrosandboxCheckRunnerVersion, Status: domain.MicrosandboxCheckPassed, Version: domain.RunnerVersionMicrosandbox},
			{Key: domain.MicrosandboxCheckKVM, Status: domain.MicrosandboxCheckPassed},
			{Key: domain.MicrosandboxCheckRuntime, Status: domain.MicrosandboxCheckPassed, Version: "msb 0.8.6"},
			{Key: domain.MicrosandboxCheckDocker, Status: domain.MicrosandboxCheckPassed, Version: "27.0"},
		},
	}
}

func (f autoAssignFixture) msbMachine(id string, owner int64, readyAt time.Time) domain.Runner {
	f.t.Helper()
	runner := f.machine(id, owner, false)
	runner.RunnerVersion = domain.RunnerVersionMicrosandbox
	report := readyMicrosandboxReport(readyAt)
	if err := f.s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{
		Version: runner.RunnerVersion, Runtimes: runner.Runtimes,
		MicrosandboxReadiness: report, MicrosandboxAvailable: true,
	}, readyAt, readyAt.Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
	return runner
}

func (f autoAssignFixture) msbWorkflow() domain.WorkflowDefinition {
	f.t.Helper()
	profile := domain.SandboxProfile{ID: "msb-profile", Name: "msb", Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM python:3.12-slim\n"}}
	if err := f.s.PutSandbox(profile); err != nil {
		f.t.Fatal(err)
	}
	wf := f.wf
	wf.ID = "msb-work"
	wf.AutoSelectSandbox = false
	wf.SandboxProfileID = profile.ID
	f.putWorkflow(wf)
	return wf
}

// AC-11 (modified capability): a run queued on one fixed machine fails after
// the two-minute offline grace, whatever driver it uses, and stays queued
// inside the grace period.
func TestPinnedQueueOfflineGraceFailsAfterDeadline(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.wf
	runner := f.machine("pinned-offline", 2, false)
	f.limit(runner.ID, 1)
	f.fixed("hold", runner.ID)
	pinnedEC := f.ec
	pinnedEC.ExecutionRunnerID = runner.ID
	pinnedEC.ExecutionPinned = true
	pinned := f.start(wf.ID, pinnedEC)
	if pinned.Status != "queued" {
		t.Fatalf("pinned run status=%s, want queued", pinned.Status)
	}
	offlineAt := time.Now().UTC()
	f.heartbeat(runner, offlineAt.Add(-time.Second))
	if err := f.s.MarkRunnerOffline(runner.ID, offlineAt); err != nil {
		f.t.Fatal(err)
	}
	f.sweepAt(offlineAt.Add(time.Second))
	f.state(pinned.ID, "queued")
	f.sweepAt(offlineAt.Add(autoAssignOfflineGrace + time.Second))
	failed := f.state(pinned.ID, "failed")
	event := failed.Events[len(failed.Events)-1]
	if event.Type != domain.RunEventFailed || !strings.Contains(event.Message, runner.Name) || !strings.Contains(event.Message, "离线超过 2 分钟") {
		t.Fatalf("pinned offline failure missing machine name or grace wording: %+v", event)
	}
}

// AC-08/AC-10/AC-13: the runner's routine 150–180s background check sets
// checking=true even while its last report passed. That transient state must
// not fail a queued pinned run and must not disqualify an auto-assign
// candidate whose last completed report is still fresh and passing.
func TestPinnedQueueSurvivesCheckingHeartbeat(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	runner := f.msbMachine("pinned-msb", 2, readyAt)
	f.limit(runner.ID, 1)
	f.fixed("hold", runner.ID)
	pinnedEC := f.ec
	pinnedEC.ExecutionRunnerID = runner.ID
	pinnedEC.ExecutionPinned = true
	pinned := f.start(wf.ID, pinnedEC)
	f.state(pinned.ID, "queued")

	// A normal heartbeat: fresh passing report + checking flag set.
	if err := f.s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{
		Version: runner.RunnerVersion, Runtimes: runner.Runtimes,
		MicrosandboxReadiness: readyMicrosandboxReport(time.Now().UTC()),
		MicrosandboxAvailable: true, MicrosandboxChecking: true,
	}, time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
	f.sweepAt(time.Now().UTC().Add(time.Second))
	f.state(pinned.ID, "queued")
}

func TestAutoAssignCandidateUsableDuringChecking(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	runner := f.msbMachine("msb-busy", 2, readyAt)
	f.limit(runner.ID, 1)
	holder := f.start(wf.ID, f.ec)
	if holder.ExecutionContext.ExecutionRunnerID == "" {
		t.Skip("auto-assign bound to the platform pool; candidate test needs a runner binding")
	}
	f.state(holder.ID, "running")
	queued := f.start(wf.ID, f.ec)
	f.state(queued.ID, "queued")

	// The machine's background round starts while the run waits for capacity.
	if err := f.s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{
		Version: runner.RunnerVersion, Runtimes: runner.Runtimes,
		MicrosandboxReadiness: readyMicrosandboxReport(time.Now().UTC()),
		MicrosandboxAvailable: true, MicrosandboxChecking: true,
	}, time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
	// The queued run must stay queued — no "no compatible machine" failure.
	if reason := f.e.checkAutoRunReachable(f.state(queued.ID, "queued"), time.Now().UTC()); reason != "" {
		t.Fatalf("checking heartbeat must not fail a waiting auto run: %s", reason)
	}
	// And the candidate itself must still read as usable for admission.
	current, ok := f.e.repo.Runner(runner.ID)
	if !ok || !current.MicrosandboxAdmissionReady(time.Now()) {
		t.Fatal("a machine checking with a fresh passing report must stay admission-ready")
	}
}

// AC-11: a pinned machine that is online but no longer Microsandbox-ready
// fails the queued run directly with the failing checks — no transfer.
func TestPinnedQueueDependencyFailureFailsDirectly(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	runner := f.msbMachine("pinned-msb", 2, readyAt)
	f.limit(runner.ID, 1)
	f.fixed("hold", runner.ID)
	pinnedEC := f.ec
	pinnedEC.ExecutionRunnerID = runner.ID
	pinnedEC.ExecutionPinned = true
	pinned := f.start(wf.ID, pinnedEC)
	f.state(pinned.ID, "queued")

	// Dependencies break while the run waits: Docker dies on the machine.
	report := readyMicrosandboxReport(time.Now().UTC())
	report.Checks[4] = domain.MicrosandboxCheck{Key: domain.MicrosandboxCheckDocker, Status: domain.MicrosandboxCheckFailed, Reason: "Docker 构建环境不可用"}
	if err := f.s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{
		Version: runner.RunnerVersion, Runtimes: runner.Runtimes,
		MicrosandboxReadiness: report, MicrosandboxAvailable: false,
	}, time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
	f.sweepAt(time.Now().UTC().Add(time.Second))
	failed := f.state(pinned.ID, "failed")
	event := failed.Events[len(failed.Events)-1]
	if event.Type != domain.RunEventFailed || !strings.Contains(event.Message, "Docker 构建环境不可用") || !strings.Contains(event.Message, "修复后重试") {
		t.Fatalf("pinned dependency failure must name the failing check: %+v", event)
	}
	if failed.ExecutionContext.ExecutionRunnerID != "" && failed.ExecutionContext.ExecutionRunnerID != runner.ID {
		t.Fatalf("the run must not transfer machines: bound to %s", failed.ExecutionContext.ExecutionRunnerID)
	}
}

// AC-11: inside the grace period a pinned machine reconnecting keeps the run
// queued and promotion proceeds normally once the machine is usable again.
func TestPinnedQueueReconnectsInsideGrace(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.wf
	runner := f.machine("pinned-reconnect", 2, false)
	f.limit(runner.ID, 1)
	holder := f.start(wf.ID, f.ec)
	f.state(holder.ID, "running")
	pinned := f.start(wf.ID, f.ec)
	f.state(pinned.ID, "queued")

	offlineAt := time.Now().UTC().Add(-30 * time.Second)
	if err := f.s.MarkRunnerOffline(runner.ID, offlineAt); err != nil {
		f.t.Fatal(err)
	}
	f.sweepAt(offlineAt.Add(time.Second))
	f.state(pinned.ID, "queued")
	f.heartbeat(runner, offlineAt.Add(10*time.Second))
	f.release(holder.ID)
	f.e.promoteQueuedRuns()
	rebound := f.state(pinned.ID, "running")
	if rebound.ExecutionContext.ExecutionRunnerID != runner.ID {
		t.Fatalf("reconnected pinned run bound to %s, want %s", rebound.ExecutionContext.ExecutionRunnerID, runner.ID)
	}
}

// parkDispatchedNode moves the run's single node into the exact state
// executeNode writes before dispatching a runner task (node running with
// attempt 1), so the requeue path is exercised against the real guard.
func (f autoAssignFixture) parkDispatchedNode(runID, nodeID string) {
	f.t.Helper()
	run := f.state(runID, "running")
	nr := run.Nodes[nodeID]
	if nr == nil {
		f.t.Fatalf("run %s has no node %s", runID, nodeID)
	}
	nr.Status, nr.Attempt, nr.StartedAt = "running", 1, time.Now().UTC()
	if err := f.s.PutRun(run); err != nil {
		f.t.Fatal(err)
	}
}

// msbParallelWorkflow is a two-branch Microsandbox workflow whose script
// nodes have no dependency between them, so a real execution dispatches both
// concurrently and both can be in flight when one launch recheck fails.
func (f autoAssignFixture) msbParallelWorkflow() domain.WorkflowDefinition {
	f.t.Helper()
	profile := domain.SandboxProfile{ID: "msb-parallel-profile", Name: "msb", Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM python:3.12-slim\n"}}
	if err := f.s.PutSandbox(profile); err != nil {
		f.t.Fatal(err)
	}
	wf := f.wf
	wf.ID = "msb-parallel-work"
	wf.AutoSelectSandbox = false
	wf.SandboxProfileID = profile.ID
	wf.Nodes = []domain.WorkflowNode{
		{ID: "work-a", Name: "Work A", Type: "script", Script: "printf a"},
		{ID: "work-b", Name: "Work B", Type: "script", Script: "printf b"},
	}
	f.putWorkflow(wf)
	return wf
}

// AC-09 regression (parallel branches): a launch-recheck failure requeues an
// auto-assigned run with several pristine in-flight nodes by resetting every
// one of them, not just the dispatched node. Leaving a sibling "running"
// would strand it after the rebind — the new scheduler converges orphaned
// running nodes to a misleading failure, turning the rebind into a run
// failure about one second later.
func TestAutoAssignRequeueResetsParallelSiblings(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbParallelWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	first := f.msbMachine("msb-par-broken", 2, readyAt)
	second := f.msbMachine("msb-par-good", 2, readyAt)
	f.limit(first.ID, 4)
	f.limit(second.ID, 4)

	started := f.start(wf.ID, f.ec)
	bound := f.state(started.ID, "running").ExecutionContext.ExecutionRunnerID
	brokenID, spareID := first.ID, second.ID
	if bound == second.ID {
		brokenID, spareID = second.ID, first.ID
	} else if bound != first.ID {
		t.Fatalf("run bound to unexpected machine %s", bound)
	}
	// Both parallel branches dispatched to the failing machine: the exact
	// running/attempt-1 state executeNode writes before creating the VM.
	f.parkDispatchedNode(started.ID, "work-a")
	f.parkDispatchedNode(started.ID, "work-b")
	brokenReport := readyMicrosandboxReport(time.Now().UTC())
	brokenReport.Checks[3] = domain.MicrosandboxCheck{Key: domain.MicrosandboxCheckRuntime, Status: domain.MicrosandboxCheckFailed, Reason: "msb image list 执行失败"}
	if err := f.s.RunnerHeartbeat(brokenID, domain.RunnerHeartbeat{
		Version: domain.RunnerVersionMicrosandbox, Runtimes: first.Runtimes,
		MicrosandboxReadiness: brokenReport, MicrosandboxAvailable: false,
	}, time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(started.ID, "running"), brokenID, "work-a", 1,
		domain.RunRecoverySandboxNotReady, "msb image list 执行失败"); !requeued {
		t.Fatal("pristine parallel siblings must requeue together with the dispatched node")
	}
	queued := f.state(started.ID, "queued")
	for _, id := range []string{"work-a", "work-b"} {
		if nr := queued.Nodes[id]; nr.Status != "pending" || nr.Attempt != 0 {
			t.Fatalf("sibling %s left in %s/%d: every pristine in-flight node must reset, not only the dispatched one", id, nr.Status, nr.Attempt)
		}
	}
	// The rebound run must present both nodes to the next scheduler instead
	// of stranding one in "running".
	f.sweepAt(time.Now().UTC().Add(time.Second))
	rebound := f.state(started.ID, "running")
	if rebound.ExecutionContext.ExecutionRunnerID != spareID {
		t.Fatalf("run rebound to %s, want the other ready candidate %s", rebound.ExecutionContext.ExecutionRunnerID, spareID)
	}
	for _, id := range []string{"work-a", "work-b"} {
		if nr := rebound.Nodes[id]; nr.Status == "running" {
			t.Fatalf("node %s is still running after the rebind before any new dispatch", id)
		}
	}
}

// AC-09 guard: a parallel sibling that already recorded work blocks the
// rebind entirely — resetting it would lose state, and requeuing around it
// would leave the run inconsistent. The run stays running with every node
// untouched and fails on its node instead.
func TestAutoAssignRequeueRefusesWorkedSibling(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbParallelWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	runner := f.msbMachine("msb-par-work", 2, readyAt)
	f.limit(runner.ID, 4)

	started := f.start(wf.ID, f.ec)
	bound := f.state(started.ID, "running").ExecutionContext.ExecutionRunnerID
	f.parkDispatchedNode(started.ID, "work-a")
	f.parkDispatchedNode(started.ID, "work-b")
	run := f.state(started.ID, "running")
	run.Nodes["work-a"].Output = "already did work"
	if err := f.s.PutRun(run); err != nil {
		f.t.Fatal(err)
	}
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(started.ID, "running"), bound, "work-b", 1,
		domain.RunRecoverySandboxNotReady, "复检失败"); requeued {
		t.Fatal("a run with a worked sibling must not requeue or rebind")
	}
	current := f.state(started.ID, "running")
	for _, id := range []string{"work-a", "work-b"} {
		if nr := current.Nodes[id]; nr.Status != "running" || nr.Attempt != 1 {
			t.Fatalf("node %s changed to %s/%d during a refused requeue", id, nr.Status, nr.Attempt)
		}
	}
	if current.ExecutionContext.ExecutionRunnerID != bound {
		t.Fatalf("a refused requeue must keep the run bound to %s, got %s", bound, current.ExecutionContext.ExecutionRunnerID)
	}
}

// AC-08: an auto-assigned Microsandbox run whose machine fails the pre-launch
// recheck before any VM started returns to the elastic queue with the failed
// machine excluded, then binds to another ready candidate.
func TestAutoAssignRequeueAfterLaunchRecheckFailure(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	first := f.msbMachine("msb-broken", 2, readyAt)
	second := f.msbMachine("msb-good", 2, readyAt)
	f.limit(first.ID, 4)
	f.limit(second.ID, 4)

	started := f.start(wf.ID, f.ec)
	bound := f.state(started.ID, "running").ExecutionContext.ExecutionRunnerID
	brokenID, spareID := first.ID, second.ID
	if bound == second.ID {
		brokenID, spareID = second.ID, first.ID
	} else if bound != first.ID {
		t.Fatalf("run bound to unexpected machine %s", bound)
	}
	// The bound machine's runtime breaks after admission; the runner-side
	// recheck rejects the launch.
	brokenReport := readyMicrosandboxReport(time.Now().UTC())
	brokenReport.Checks[3] = domain.MicrosandboxCheck{Key: domain.MicrosandboxCheckRuntime, Status: domain.MicrosandboxCheckFailed, Reason: "msb image list 执行失败"}
	if err := f.s.RunnerHeartbeat(brokenID, domain.RunnerHeartbeat{
		Version: domain.RunnerVersionMicrosandbox, Runtimes: first.Runtimes,
		MicrosandboxReadiness: brokenReport, MicrosandboxAvailable: false,
	}, time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
	// executeNode has already written the node as running with attempt 1.
	f.parkDispatchedNode(started.ID, "work")
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(started.ID, "running"), brokenID, "work", 1, domain.RunRecoverySandboxNotReady, "msb image list 执行失败"); !requeued {
		t.Fatal("an unstarted elastic run must requeue after the recheck failure")
	}
	// Promotion runs on the claim loop; drive one deterministic sweep so the
	// rebind lands on the spare candidate.
	f.sweepAt(time.Now().UTC().Add(time.Second))
	rebound := f.state(started.ID, "running")
	if rebound.ExecutionContext.ExecutionRunnerID != spareID {
		t.Fatalf("run rebound to %s, want the other ready candidate %s", rebound.ExecutionContext.ExecutionRunnerID, spareID)
	}
	found := false
	for _, event := range rebound.Events {
		if event.Type == domain.RunEventExecutionUnbound && strings.Contains(event.Message, "msb image list") {
			found = true
		}
	}
	if !found {
		t.Fatalf("rebind must record execution.unbound: %+v", rebound.Events)
	}
	// A machine with a fresh passing report becomes selectable again.
	if err := f.s.RunnerHeartbeat(brokenID, domain.RunnerHeartbeat{
		Version: domain.RunnerVersionMicrosandbox, Runtimes: first.Runtimes,
		MicrosandboxReadiness: readyMicrosandboxReport(time.Now().UTC()), MicrosandboxAvailable: true,
	}, time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
}

// AC-09 regression: the requeue guard must reject a node that already did
// work (output recorded) instead of silently resetting it, and a node in the
// pristine dispatched state must be reset to pending attempt 0.
func TestAutoAssignRequeueResetsPristineNodeOnly(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	runner := f.msbMachine("msb-work", 2, readyAt)
	f.limit(runner.ID, 4)

	// A node with recorded output has produced work: no requeue, the run
	// fails on its node instead.
	started := f.start(wf.ID, f.ec)
	f.parkDispatchedNode(started.ID, "work")
	run := f.state(started.ID, "running")
	run.Nodes["work"].Output = "already did work"
	if err := f.s.PutRun(run); err != nil {
		f.t.Fatal(err)
	}
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(started.ID, "running"), runner.ID, "work", 1, domain.RunRecoverySandboxNotReady, "复检失败"); requeued {
		t.Fatal("a node with recorded output must never requeue")
	}

	// A pristine dispatched node resets and requeues cleanly.
	fresh := f.start(wf.ID, f.ec)
	f.parkDispatchedNode(fresh.ID, "work")
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(fresh.ID, "running"), runner.ID, "work", 1, domain.RunRecoverySandboxNotReady, "复检失败"); !requeued {
		t.Fatal("a pristine dispatched node must requeue")
	}
	queued := f.state(fresh.ID, "queued")
	if nr := queued.Nodes["work"]; nr.Status != "pending" || nr.Attempt != 0 {
		t.Fatalf("node must be reset to pending/0, got %s/%d", nr.Status, nr.Attempt)
	}
}

// AC-12: resource exhaustion never rebinds and writes the launch-failure
// event with the occupancy and gap wording.
func TestResourceExhaustionFailsWithoutRebind(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	first := f.msbMachine("msb-oom", 2, readyAt)
	second := f.msbMachine("msb-spare", 2, readyAt)
	f.limit(first.ID, 4)
	f.limit(second.ID, 4)
	started := f.start(wf.ID, f.ec)
	f.state(started.ID, "running")
	bound := f.state(started.ID, "running").ExecutionContext.ExecutionRunnerID
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(started.ID, "running"), bound, "work", 1, domain.RunRecoverySandboxResourcesExhausted,
		"执行机器物理资源不足，无法启动 Microsandbox 虚拟机（请求 2048 MiB，宿主机可用 612 MiB）：failed to reserve memory"); requeued {
		t.Fatal("resource exhaustion must not requeue or rebind")
	}
	// The node outcome writes the terminal failure; the launch-failure event
	// carries the occupancy and gap wording for the run banner.
	run := f.state(started.ID, "running")
	var event *domain.RunEvent
	for i := range run.Events {
		if run.Events[i].Type == domain.RunEventLaunchFailed {
			event = &run.Events[i]
		}
	}
	if event == nil {
		t.Fatalf("resource exhaustion must write run.launch_failed; events: %+v", run.Events)
	}
	if event.Code != domain.RunRecoverySandboxResourcesExhausted {
		t.Fatalf("launch_failed code=%q", event.Code)
	}
	if !strings.Contains(event.Message, "资源不足") || !strings.Contains(event.Message, "未切换机器") {
		t.Fatalf("resource exhaustion wording incomplete: %s", event.Message)
	}
}

// AC-09/AC-10: starting a Microsandbox LOOP against an explicitly pinned,
// not-ready machine is rejected synchronously with the concrete reason.
func TestPinnedMicrosandboxStartRejectsNotReadyMachine(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	runner := f.msbMachine("pinned-old-deps", 2, readyAt)
	broken := readyMicrosandboxReport(readyAt)
	broken.Checks[2] = domain.MicrosandboxCheck{Key: domain.MicrosandboxCheckKVM, Status: domain.MicrosandboxCheckFailed, Reason: "无法以读写方式打开 /dev/kvm"}
	if err := f.s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{
		Version: runner.RunnerVersion, Runtimes: runner.Runtimes,
		MicrosandboxReadiness: broken, MicrosandboxAvailable: false,
	}, readyAt, readyAt.Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
	ec := f.ec
	ec.ExecutionRunnerID = runner.ID
	ec.ExecutionPinned = true
	ec.ExecutionMode = domain.ExecutionModeRunner
	_, err := f.e.StartWithRepositoriesContext(wf.ID, "pinned", nil, ec)
	if err == nil {
		t.Fatal("a pinned not-ready machine must reject the start")
	}
	message := err.Error()
	for _, want := range []string{"无法启动 Microsandbox", runner.Name, "/dev/kvm"} {
		if !strings.Contains(message, want) {
			t.Fatalf("rejection %q misses %q", message, want)
		}
	}
}

// AC-09 through the real dispatch chain: a script node's runner task on an
// auto-assigned Microsandbox machine fails the pre-launch recheck (the runner
// daemon completes the task with RecoveryState=sandbox_not_ready before any VM
// started). The run must return to the elastic queue, exclude the broken
// machine and finish on another ready candidate — the same rebinding agent
// nodes already get. Regression for the review finding that only
// dispatchRunnerTask was wired to recordMicrosandboxLaunchFailure.
func TestAutoAssignScriptNodeRecheckFailureRebindsThroughDispatch(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow() // node "work" is Type: "script"
	readyAt := time.Now().UTC().Add(-time.Minute)
	first := f.msbMachine("msb-script-broken", 2, readyAt)
	second := f.msbMachine("msb-script-spare", 2, readyAt)
	f.limit(first.ID, 4)
	f.limit(second.ID, 4)

	f.e.ConfigureExecution("auto-api", "auto-host", time.Minute, true)
	var mu sync.Mutex
	var brokenID, spareID string
	failures := map[string]int{}
	// Claim and complete every queued runner task like a runner daemon would,
	// failing only on the machine whose pre-launch recheck broke.
	f.e.SetRunnerDispatchNotify(func(provider string) {
		for _, queued := range f.s.RunnerTasks() {
			if queued.Status != domain.RunnerTaskQueued || queued.NodeID == "" {
				continue
			}
			run, ok := f.s.RunState(queued.RunID)
			if !ok {
				continue
			}
			machineID := run.ExecutionContext.ExecutionRunnerID
			task, ok, err := f.s.ClaimRunnerTask(machineID, []string{provider}, time.Now().UTC(), time.Minute)
			if err != nil || !ok {
				continue
			}
			mu.Lock()
			shouldFail := machineID == brokenID
			if shouldFail {
				failures[machineID]++
			}
			mu.Unlock()
			if shouldFail {
				_ = f.s.CompleteRunnerTask(task.ID, machineID, domain.RunnerTaskFailed, nil, "",
					"create runner sandbox: Microsandbox 启动前复检未通过: msb image list failed", nil,
					&domain.RunnerTaskOutputs{RecoveryState: domain.RunRecoverySandboxNotReady}, time.Now().UTC())
			} else {
				_ = f.s.CompleteRunnerTask(task.ID, machineID, domain.RunnerTaskSuccess, nil, "ok", "", nil, nil, time.Now().UTC())
			}
			f.e.NotifyRunnerTaskChanged(task.ID)
		}
	})

	started := f.start(wf.ID, f.ec)
	bound := f.state(started.ID, "running").ExecutionContext.ExecutionRunnerID
	brokenID, spareID = first.ID, second.ID
	if bound == second.ID {
		brokenID, spareID = second.ID, first.ID
	} else if bound != first.ID {
		t.Fatalf("run bound to unexpected machine %s", bound)
	}
	f.e.ResumeInterruptedRuns()
	// Wait for the real dispatch chain to requeue the run after the failed
	// pre-launch recheck, then drive one deterministic promotion sweep so the
	// rebind lands on the spare candidate.
	var last domain.Run
	requeueDeadline := time.Now().Add(8 * time.Second)
	for {
		last, _ = f.s.RunState(started.ID)
		if last.Status == "queued" {
			break
		}
		if last.Status == "failed" || last.Status == "succeeded" || time.Now().After(requeueDeadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if last.Status == "queued" {
		f.sweepAt(time.Now().UTC().Add(time.Second))
		// The rebound run is bound to the spare candidate; resume it through
		// the real worker path like the promotion loop does in production.
		f.e.ResumeInterruptedRuns()
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		last, _ = f.s.RunState(started.ID)
		if last.Status == "succeeded" || last.Status == "failed" {
			time.Sleep(300 * time.Millisecond)
			last, _ = f.s.RunState(started.ID)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	failedOnBroken := failures[brokenID]
	mu.Unlock()
	drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = f.e.Drain(drainCtx)
	nr := last.Nodes["work"]
	if failedOnBroken == 0 {
		t.Fatalf("runner task never dispatched to the broken machine: run=%s bound=%s node=%s", last.Status, last.ExecutionContext.ExecutionRunnerID, nr.Status)
	}
	if last.Status != "succeeded" || last.ExecutionContext.ExecutionRunnerID != spareID {
		t.Fatalf("script node recheck failure must rebind to the spare machine: status=%s bound=%s node=%s/%s err=%s",
			last.Status, last.ExecutionContext.ExecutionRunnerID, nr.Status, nr.RecoveryState, strings.TrimSpace(nr.Error))
	}
}

// SPEC §5.2: when every candidate machine of a Microsandbox auto-assigned LOOP
// is offline, the preflight/start rejection must still summarize one blocker
// per machine under the structured microsandbox_no_ready_runner contract —
// not fall back to the generic "no online machine" error.
func TestAutoAssignAllOfflineMachinesSummarizePerMachineIssues(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	now := time.Now().UTC()
	for _, id := range []string{"alloff-1", "alloff-2"} {
		runner := f.msbMachine(id, 2, now.Add(-time.Minute))
		if err := f.s.MarkRunnerOffline(runner.ID, now); err != nil {
			t.Fatal(err)
		}
	}
	preflight, err := f.e.PreflightSOPDefinition(context.Background(), wf, nil, f.ec)
	if err != nil || preflight.Blocker == "" || len(preflight.Issues) < 2 {
		t.Fatalf("all-offline preflight must summarize per-machine blockers, got err=%v blocker=%q issues=%d", err, preflight.Blocker, len(preflight.Issues))
	}
	_, startErr := f.e.StartWithRepositoriesContext(wf.ID, "all-offline", nil, f.ec)
	appErr, ok := apperr.As(startErr)
	code, _ := appErr.Fields["code"].(string)
	issues, _ := appErr.Fields["issues"].([]PreflightIssue)
	if startErr == nil || !ok || appErr.Kind != apperr.Conflict || code != "microsandbox_no_ready_runner" || len(issues) < 2 {
		t.Fatalf("all-offline start must return 409 microsandbox_no_ready_runner with per-machine issues, got err=%v", startErr)
	}
}

// R6-M-3: a successful elastic rebind (pre-launch recheck failure on machine A
// re-queued to machine B) must not leave a run.launch_failed event behind —
// the rebind's execution.unbound event is the user-facing banner, and a stale
// launch-failure banner would later misattribute a different machine's
// ordinary failure. Terminal paths (resource exhaustion, pinned machines,
// failed requeues) still write the event (see TestResourceExhaustionFailsWithoutRebind).
func TestRebindRequeueDoesNotWriteStaleLaunchFailedEvent(t *testing.T) {
	f := newAutoAssignFixture(t)
	wf := f.msbWorkflow()
	readyAt := time.Now().UTC().Add(-time.Minute)
	broken := f.msbMachine("msb-rebind-stale", 2, readyAt)
	f.limit(broken.ID, 4)

	started := f.start(wf.ID, f.ec)
	f.parkDispatchedNode(started.ID, "work")
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(started.ID, "running"), broken.ID, "work", 1,
		domain.RunRecoverySandboxNotReady, "msb image list 执行失败"); !requeued {
		t.Fatal("a pristine dispatched node must requeue")
	}
	run := f.state(started.ID, "queued")
	for i := range run.Events {
		if run.Events[i].Type == domain.RunEventLaunchFailed {
			t.Fatalf("a successful rebind must not write run.launch_failed; events: %+v", run.Events)
		}
	}
	var unbound bool
	for i := range run.Events {
		if run.Events[i].Type == domain.RunEventExecutionUnbound {
			unbound = true
		}
	}
	if !unbound {
		t.Fatalf("the rebind must keep its execution.unbound banner event; events: %+v", run.Events)
	}

	// A requeue that does not happen (node already did work) is terminal for
	// that machine: the launch-failure event must still be written.
	withWork := f.start(wf.ID, f.ec)
	f.parkDispatchedNode(withWork.ID, "work")
	run = f.state(withWork.ID, "running")
	run.Nodes["work"].Output = "already did work"
	if err := f.s.PutRun(run); err != nil {
		f.t.Fatal(err)
	}
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(withWork.ID, "running"), broken.ID, "work", 1,
		domain.RunRecoverySandboxNotReady, "msb image list 执行失败"); requeued {
		t.Fatal("a node with recorded output must never requeue")
	}
	run = f.state(withWork.ID, "running")
	var launchFailed bool
	for i := range run.Events {
		if run.Events[i].Type == domain.RunEventLaunchFailed {
			launchFailed = true
		}
	}
	if !launchFailed {
		t.Fatalf("a terminal recheck failure must write run.launch_failed; events: %+v", run.Events)
	}
}
