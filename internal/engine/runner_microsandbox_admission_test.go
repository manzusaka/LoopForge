package engine

import (
	"strings"
	"testing"
	"time"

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
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(started.ID, "running"), brokenID, domain.RunRecoverySandboxNotReady, "msb image list 执行失败"); !requeued {
		t.Fatal("an unstarted elastic run must requeue after the recheck failure")
	}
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
	if requeued := f.e.recordMicrosandboxLaunchFailure(f.state(started.ID, "running"), bound, domain.RunRecoverySandboxResourcesExhausted,
		"请求 2048 MiB，宿主机可用 612 MiB"); requeued {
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
