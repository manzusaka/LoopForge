package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
)

func TestCloudPoolPicksOnlyPlatformRunnersForListedProjects(t *testing.T) {
	t.Parallel()
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	e := New(s, runtime.NewManager(t.TempDir()))
	runners := []domain.Runner{
		{ID: "user-labelled", OwnerUserID: 7, Status: domain.RunnerStatusOnline, RunnerVersion: "0.4.0", Labels: []string{"pool=cloud"}},
		{ID: "old-builtin", Status: domain.RunnerStatusOnline, RunnerVersion: "0.3.0", Labels: []string{"pool=cloud"}},
		{ID: "offline-builtin", Status: domain.RunnerStatusOffline, RunnerVersion: "0.4.0", Labels: []string{"pool=cloud"}},
		{ID: "unlabelled", Status: domain.RunnerStatusOnline, RunnerVersion: "0.4.0"},
		{ID: "builtin", Status: domain.RunnerStatusOnline, RunnerVersion: "0.4.0", Labels: []string{"os=linux", "pool=cloud"}},
	}
	for _, r := range runners {
		if err := s.PutRunner(r); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := e.cloudPoolRunner("e2e"); ok {
		t.Fatal("pool routed a run before it was configured")
	}
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: "pool=cloud", Projects: ParseCloudRunnerProjects(" e2e , other ")})
	for i := 0; i < 20; i++ {
		runner, ok := e.cloudPoolRunner("e2e")
		if !ok || runner.ID != "builtin" {
			t.Fatalf("picked %q, %v; want the online platform runner", runner.ID, ok)
		}
	}
	if _, ok := e.cloudPoolRunner("platform"); ok {
		t.Fatal("pool served a project outside the rollout list")
	}
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: "pool=cloud", Projects: []string{"*"}})
	if _, ok := e.cloudPoolRunner("platform"); !ok {
		t.Fatal(`"*" did not cover every project`)
	}
}

func TestBindPoolRunnerDiscardsLocalSandbox(t *testing.T) {
	t.Parallel()
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	e := New(s, runtime.NewManager(t.TempDir()))
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: "pool=cloud", Projects: []string{"*"}, Required: true})
	if err := s.PutRunner(domain.Runner{ID: "builtin", Status: domain.RunnerStatusOnline, RunnerVersion: "0.4.0", Labels: []string{"pool=cloud"}}); err != nil {
		t.Fatal(err)
	}
	run := domain.Run{
		ID: "run-local", Status: "running",
		ExecutionContext: domain.TelemetryContext{ProjectID: "skillhub", ExecutionMode: domain.ExecutionModeCloud},
		Nodes:            map[string]*domain.NodeRun{"fix": {NodeID: "fix", Status: "running"}},
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	sandbox := &recordingSandbox{workspace: e.sandboxes.RunWorkspace(run.ID)}
	e.runEnvs[run.ID] = &runEnvironment{sandbox: sandbox}

	bound, err := e.bindPoolRunner(context.Background(), run, "fix")
	if err != nil {
		t.Fatal(err)
	}
	if bound.ExecutionContext.ExecutionRunnerID != "builtin" {
		t.Fatalf("runner=%q", bound.ExecutionContext.ExecutionRunnerID)
	}
	if !sandbox.closed {
		t.Fatal("moving a run onto the pool runner must remove the control-plane container")
	}
}

func TestBindPoolRunnerWaitsForOriginalWorkspace(t *testing.T) {
	t.Parallel()
	for _, shared := range []bool{false, true} {
		name := "own workspace"
		if shared {
			name = "parent workspace"
		}
		t.Run(name, func(t *testing.T) {
			e, s := retryEngine(t)
			e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: "pool=cloud", Projects: []string{"*"}})
			original := domain.Runner{ID: "original", Name: "builtin-a", Status: domain.RunnerStatusOffline, RunnerVersion: "0.4.0", Labels: []string{"pool=cloud"}}
			for _, runner := range []domain.Runner{
				original,
				{ID: "replacement", Status: domain.RunnerStatusOnline, RunnerVersion: "0.4.0", Labels: []string{"pool=cloud"}},
			} {
				if err := s.PutRunner(runner); err != nil {
					t.Fatal(err)
				}
			}
			run := domain.Run{
				ID: "run-offline", Status: "running",
				ExecutionContext: domain.TelemetryContext{ExecutionMode: domain.ExecutionModeRunner, ExecutionPool: domain.ExecutionModeCloud, ExecutionRunnerID: original.ID},
				Repository:       domain.RepositoryContext{RepositoryID: "repo"},
				Nodes: map[string]*domain.NodeRun{
					"implement": {NodeID: "implement", Status: "succeeded", Attempt: 1},
					"verify":    {NodeID: "verify", Status: "running", Attempt: 1},
				},
			}
			if shared {
				run.ExecutionContext.WorkspaceRunID = "parent"
				run.Repository = domain.RepositoryContext{}
				delete(run.Nodes, "implement")
			}
			if err := s.PutRun(run); err != nil {
				t.Fatal(err)
			}
			sandbox := &recordingSandbox{workspace: e.sandboxes.RunWorkspace(run.ID)}
			e.runEnvs[run.ID] = &runEnvironment{sandbox: sandbox}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			type result struct {
				run domain.Run
				err error
			}
			done := make(chan result, 1)
			go func() {
				bound, err := e.bindPoolRunner(ctx, run, "verify")
				done <- result{bound, err}
			}()
			select {
			case got := <-done:
				t.Fatalf("must wait for the original runner, got %q, %v", got.run.ExecutionContext.ExecutionRunnerID, got.err)
			case <-time.After(100 * time.Millisecond):
			}
			waiting, _ := s.Run(run.ID)
			if len(waiting.Events) != 1 || waiting.Events[0].Type != "execution.waiting" || !strings.Contains(waiting.Events[0].Message, original.Name) {
				t.Fatalf("missing original runner wait event: %+v", waiting.Events)
			}
			original.Status = domain.RunnerStatusOnline
			if err := s.PutRunner(original); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-done:
				if got.err != nil || got.run.ExecutionContext.ExecutionRunnerID != original.ID || sandbox.closed {
					t.Fatalf("must retain original workspace: runner=%q closed=%v err=%v", got.run.ExecutionContext.ExecutionRunnerID, sandbox.closed, got.err)
				}
				if got.run.Nodes["verify"].Attempt != 1 || !shared && got.run.Nodes["implement"].Status != "succeeded" {
					t.Fatalf("waiting changed node progress: %+v", got.run.Nodes)
				}
				resumed, _ := s.Run(run.ID)
				if len(resumed.Events) != 2 || resumed.Events[1].Type != "execution.resumed" {
					t.Fatalf("missing runner recovery event: %+v", resumed.Events)
				}
			case <-ctx.Done():
				t.Fatal("did not resume after original runner recovered")
			}
		})
	}
}

func TestBindPoolRunnerWaitCanBeCanceled(t *testing.T) {
	t.Parallel()
	e, s := retryEngine(t)
	run := domain.Run{
		ID: "cancel-wait", Status: "running",
		ExecutionContext: domain.TelemetryContext{ExecutionMode: domain.ExecutionModeRunner, ExecutionPool: domain.ExecutionModeCloud, ExecutionRunnerID: "offline", WorkspaceRunID: "parent"},
		Nodes:            map[string]*domain.NodeRun{"verify": {NodeID: "verify", Status: "running"}},
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := e.bindPoolRunner(ctx, run, "verify"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting must honor cancellation: %v", err)
	}
}

func TestMicrosandboxCloudPoolAdmissionOnlyReadyInScope(t *testing.T) {
	e, s := retryEngine(t)
	e.ConfigureExecution("msb-pool-inst", "host", time.Minute, false)
	projectID := "msb-pool-proj"
	if err := s.PutProject(domain.Project{ID: projectID, Key: "MSBPP", Name: "p", OwnerID: 1}); err != nil {
		t.Fatal(err)
	}
	const label = "msb-ready-pool"
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: label, Projects: []string{projectID}, Required: true})
	mkPoolNode := func(id string) domain.Runner {
		r := domain.Runner{ID: id, Name: id, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0",
			Status: domain.RunnerStatusOnline, Labels: []string{label}, NativeSandboxAvailable: false}
		if err := s.RegisterRunner(r, false); err != nil {
			t.Fatal(err)
		}
		return r
	}
	pA := mkPoolNode("msb-pool-node-a") // in pool, unready
	pB := mkPoolNode("msb-pool-node-b") // in pool, ready
	outC := domain.Runner{ID: "msb-pool-outside", Name: "outside", OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0",
		Status: domain.RunnerStatusOnline, Labels: []string{"other-pool"}}
	if err := s.RegisterRunner(outC, false); err != nil {
		t.Fatal(err)
	}
	setRunnerMSBReadiness(t, s, pA.ID, "unready")
	setRunnerMSBReadiness(t, s, pB.ID, "ready")
	setRunnerMSBReadiness(t, s, outC.ID, "ready")

	msb := putMicrosandboxAsset(t, s, "msb-pool-start-box", projectID, false, "JDK 21")
	wf := domain.WorkflowDefinition{ID: "msb-pool-start-wf", Name: "MSB pool wf", ProjectID: projectID, Version: 1, Status: "published",
		AutoSelectSandbox: false, SandboxProfileID: msb.ID, Nodes: []domain.WorkflowNode{{ID: "n1", Name: "Run", Type: "script", Script: "true"}}}
	if err := s.PutWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProjectRunnerPreference(1, projectID, "", domain.RunnerSelectionModePlatform); err != nil {
		t.Fatal(err)
	}
	limitBefore := s.PlatformRunnerRunLimit()

	// AC-16 pool start with A unready B ready -> only B can serve, never out-of-pool C.
	run, err := e.StartWithRepositoriesContext(wf.ID, "pool start", nil, domain.TelemetryContext{ProjectID: projectID, ResponsibleUserID: 1})
	if err != nil || run.ExecutionContext.ExecutionRunnerID != pB.ID {
		t.Fatalf("AC-16 initial pool target should be ready pool node B: runner=%q err=%v", run.ExecutionContext.ExecutionRunnerID, err)
	}
	if s.PlatformRunnerRunLimit() != limitBefore {
		t.Fatal("AC-16 platform pool limit changed")
	}

	// bindPoolRunner with unready A and no previous binding picks B.
	poolRun := run
	poolRun.ExecutionContext.ExecutionRunnerID = ""
	poolRun.ExecutionContext.ExecutionPool = domain.ExecutionModeCloud
	bound, err := e.bindPoolRunner(t.Context(), poolRun, "n1")
	if err != nil || bound.ExecutionContext.ExecutionRunnerID != pB.ID {
		t.Fatalf("AC-16 bindPoolRunner must bind ready pool node B: runner=%q err=%v", bound.ExecutionContext.ExecutionRunnerID, err)
	}

	// B becomes unready while A unready -> bindPoolRunner does NOT bind to unready A/B (short timeout ctx cancels quickly).
	setRunnerMSBReadiness(t, s, pB.ID, "unready")
	oldWait := poolBindWait
	poolBindWait = 50 * time.Millisecond
	t.Cleanup(func() { poolBindWait = oldWait })
	setRunnerMSBReadiness(t, s, pA.ID, "unready")
	bindRow := domain.Run{ID: "run-msb-pool-bind-unready", Status: "waiting",
		ExecutionContext: domain.TelemetryContext{ProjectID: projectID, ExecutionMode: domain.ExecutionModeCloud, ExecutionPool: domain.ExecutionModeCloud},
		WorkflowSnapshot: domain.WorkflowDefinition{AutoSelectSandbox: false, SandboxProfileID: msb.ID, SandboxSnapshot: &domain.RunnerSandboxSpec{Profile: msb}},
		Nodes:            map[string]*domain.NodeRun{"n1": {NodeID: "n1", Status: "pending"}}}
	if err := s.PutRun(bindRow); err != nil {
		t.Fatal(err)
	}
	if _, err := e.bindPoolRunner(t.Context(), bindRow, "n1"); err == nil {
		t.Fatal("expected bindPoolRunner error when no MSB-ready pool node exists")
	}

	// Previous bound node A is online but unready without progress -> rebind to ready B.
	setRunnerMSBReadiness(t, s, pB.ID, "ready")
	bindRow2 := bindRow
	bindRow2.ID = "run-msb-pool-rebind"
	bindRow2.ExecutionContext.ExecutionRunnerID = pA.ID
	if err := s.PutRun(bindRow2); err != nil {
		t.Fatal(err)
	}
	rebound, err := e.bindPoolRunner(t.Context(), bindRow2, "n1")
	if err != nil || rebound.ExecutionContext.ExecutionRunnerID != pB.ID {
		t.Fatalf("previous unready pool node A without progress must rebind to ready B: runner=%q err=%v", rebound.ExecutionContext.ExecutionRunnerID, err)
	}

	// First-start rejection when whole pool unready (no new run).
	setRunnerMSBReadiness(t, s, pB.ID, "unready")
	runsBefore := len(s.Runs())
	if _, err := e.StartWithRepositoriesContext(wf.ID, "pool all unready", nil, domain.TelemetryContext{ProjectID: projectID, ResponsibleUserID: 1}); err == nil {
		t.Fatal("AC-16/AC-23 expected rejection when pool has no MSB-ready node")
	}
	if len(s.Runs()) != runsBefore {
		t.Fatal("pool start without ready node created a run")
	}
}
