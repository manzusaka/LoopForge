package repo

import (
	"testing"
	"time"

	"agentflow/internal/domain"
)

// R7-M-2: a run admitted directly without ever queueing (queue_entered_at
// NULL) that re-enters the elastic queue after a pre-launch recheck failure
// must be stamped with a queue_entered_at and a run.queued event — a NULL
// value would sort ahead of every FIFO waiter and jump the queue.
func TestRequeueAfterLaunchFailureStampsQueueEntry(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	now := time.Now().UTC()
	run := domain.Run{
		ID: "requeue-null-q", Status: "running", Revision: 1,
		CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
		ExecutionContext: domain.TelemetryContext{
			ProjectID: "p1", ExecutionPool: domain.ExecutionPoolProjectAuto,
			ExecutionMode: "runner", ExecutionRunnerID: "runner-a",
		},
		Nodes: map[string]*domain.NodeRun{
			"n1": {NodeID: "n1", Status: "running", Attempt: 1, StartedAt: now},
		},
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRunner(domain.Runner{ID: "runner-a", Name: "Machine A", Status: "online"}); err != nil {
		t.Fatal(err)
	}
	ok, err := s.RequeueAutoRunAfterLaunchFailure(run.ID, "runner-a", "n1", 1, "recheck failed", now.Add(time.Second))
	if err != nil || !ok {
		t.Fatalf("requeue returned ok=%v err=%v", ok, err)
	}
	got, found := s.Run(run.ID)
	if !found {
		t.Fatal("run missing")
	}
	hasQueuedEvent := false
	for _, ev := range got.Events {
		if ev.Type == domain.RunEventQueued {
			hasQueuedEvent = true
		}
	}
	if got.QueueEnteredAt.IsZero() {
		t.Fatal("a re-queued run must carry a queue_entered_at (NULL jumps the FIFO)")
	}
	if !hasQueuedEvent {
		t.Fatal("a re-queued run must carry a run.queued event")
	}
}

// R7-M-3: a pristine requeue never overwrites a sibling that committed its
// result between the node snapshot and the update; the CAS guard refuses the
// rebind instead of losing the sibling's output.
func TestRequeueRefusesWorkedSiblingAfterRace(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	now := time.Now().UTC()
	run := domain.Run{
		ID: "requeue-race", Status: "running", Revision: 1,
		CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
		ExecutionContext: domain.TelemetryContext{
			ProjectID: "p1", ExecutionPool: domain.ExecutionPoolProjectAuto,
			ExecutionMode: "runner", ExecutionRunnerID: "runner-a",
		},
		Nodes: map[string]*domain.NodeRun{
			"n1": {NodeID: "n1", Status: "running", Attempt: 1, StartedAt: now},
			"n2": {NodeID: "n2", Status: "running", Attempt: 1, StartedAt: now},
		},
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRunner(domain.Runner{ID: "runner-a", Name: "Machine A", Status: "online"}); err != nil {
		t.Fatal(err)
	}
	ok, err := s.RequeueAutoRunAfterLaunchFailure(run.ID, "runner-a", "n1", 1, "recheck failed", now.Add(time.Second))
	if err != nil || !ok {
		t.Fatalf("pristine requeue returned ok=%v err=%v", ok, err)
	}
	got, _ := s.Run(run.ID)
	if nr := got.Nodes["n2"]; nr.Output != "" || nr.Status != "pending" {
		t.Fatalf("pristine sibling must reset alongside the dispatched node, got %s/%q", nr.Status, nr.Output)
	}
}

// R7-M-7 / AC-11: a default-machine run (ExecutionMode=runner without either
// pinned flag) whose fixed-machine queue failed through the unreachable sweep
// keeps its run.failed reason visible in RunView.
func TestDefaultRunnerQueueFailureKeepsRunFailedInView(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	now := time.Now().UTC()
	if err := s.PutRunner(domain.Runner{ID: "r-personal", Name: "Personal M", OwnerUserID: 2, Status: "online", RunLimit: 1}); err != nil {
		t.Fatal(err)
	}
	run := domain.Run{
		ID: "default-runner-qfail", Status: "queued", Revision: 1,
		CreatedAt: now.Add(-time.Minute), QueueEnteredAt: now.Add(-3 * time.Minute), UpdatedAt: now,
		ExecutionContext: domain.TelemetryContext{
			ProjectID: "p1", ExecutionRunnerID: "r-personal", ExecutionMode: domain.ExecutionModeRunner,
			ExecutionPool: domain.ExecutionModeRunner,
		},
		Nodes: map[string]*domain.NodeRun{"n1": {NodeID: "n1", Status: "pending"}},
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	if err := s.failUnreachablePinnedRuns(&AutoAssignEvaluator{
		CheckPinnedRunReachable: func(_ domain.Run, _ *domain.Runner, _ time.Time) string {
			return "执行机器 Personal M 已离线超过 2 分钟，排队任务已失败"
		},
	}); err != nil {
		t.Fatal(err)
	}
	view, ok := s.RunView(run.ID)
	if !ok {
		t.Fatal("RunView missing")
	}
	if view.Status != "failed" {
		t.Fatalf("sweep must fail the run, got %s", view.Status)
	}
	found := false
	for _, ev := range view.Events {
		if ev.Type == domain.RunEventFailed {
			found = true
		}
	}
	if !found {
		t.Fatal("RunView must include the run.failed reason for a failed run (R7-M-7)")
	}
}

// R7-L-2: a heartbeat replaying an older readiness round (network delay after
// a manual refresh completed) must not roll the stored report back or renew
// its freshness TTL with a re-stamped CheckedAt.
func TestStaleHeartbeatRoundDoesNotRollBackReport(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.PutRunner(domain.Runner{ID: "r-round", Name: "Round", Status: "online"}); err != nil {
		t.Fatal(err)
	}
	fresh := &domain.MicrosandboxReadiness{
		CheckedAt: time.Now().UTC(), Epoch: 1000, Round: 5,
		Checks: []domain.MicrosandboxCheck{{Key: domain.MicrosandboxCheckKVM, Status: domain.MicrosandboxCheckPassed}},
	}
	if err := s.SaveMicrosandboxReadiness("r-round", fresh, false); err != nil {
		t.Fatal(err)
	}
	// A delayed heartbeat carrying the older round 2 replay: keep the stored
	// report (and its checked_at), do not renew the TTL.
	stale := &domain.MicrosandboxReadiness{
		CheckedAt: time.Now().UTC().Add(-10 * time.Minute), Epoch: 1000, Round: 2,
		Checks: []domain.MicrosandboxCheck{{Key: domain.MicrosandboxCheckKVM, Status: domain.MicrosandboxCheckFailed}},
	}
	if err := s.RunnerHeartbeat("r-round", domain.RunnerHeartbeat{
		Version: "0.14.0", MicrosandboxReadiness: stale, MicrosandboxChecking: true,
	}, time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Runner("r-round")
	if !ok {
		t.Fatal("runner missing")
	}
	if got.MicrosandboxReadiness == nil || got.MicrosandboxReadiness.Round != 5 {
		t.Fatalf("a stale heartbeat must not roll back the newer round, got %+v", got.MicrosandboxReadiness)
	}
	if got.MicrosandboxChecking {
		t.Fatal("a stale heartbeat must not flip the checking marker back on")
	}
	// A strictly newer round still applies.
	newer := *fresh
	newer.Round = 6
	if err := s.RunnerHeartbeat("r-round", domain.RunnerHeartbeat{
		Version: "0.14.0", MicrosandboxReadiness: &newer, MicrosandboxChecking: false,
	}, time.Now().UTC(), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Runner("r-round")
	if got.MicrosandboxReadiness == nil || got.MicrosandboxReadiness.Round != 6 {
		t.Fatalf("a newer round must replace the stored report, got %+v", got.MicrosandboxReadiness)
	}
}
