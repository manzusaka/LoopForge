package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
)

func TestAutoAssignRanksRunningThenOccupiedWithRandomTies(t *testing.T) {
	platform := autoAssignCandidate{}
	owner := autoAssignCandidate{shared: true, runner: domain.Runner{ID: "owner", OwnerUserID: 1, RunLimit: 5}}
	other := autoAssignCandidate{shared: true, runner: domain.Runner{ID: "other", OwnerUserID: 2, RunLimit: 5}}
	queued := autoAssignCandidate{shared: true, runner: domain.Runner{ID: "queued", RunLimit: 5}}
	full := autoAssignCandidate{shared: true, runner: domain.Runner{ID: "full", RunLimit: 1}}
	loads := map[string]domain.RunnerLoad{
		platform.bucket(): {RunningRuns: 2, OccupiedRuns: 2},
		owner.bucket():    {RunningRuns: 1, OccupiedRuns: 4},
		other.bucket():    {RunningRuns: 1, OccupiedRuns: 2},
		queued.bucket():   {QueuedRuns: 1},
		full.bucket():     {OccupiedRuns: 1},
	}
	candidates := []autoAssignCandidate{platform, owner, other, queued, full}
	ranking := rankAutoAssignCandidates(candidates, loads, 5)
	if len(ranking) != 3 || ranking[0].bucket() != other.bucket() || ranking[1].bucket() != owner.bucket() || ranking[2].bucket() != platform.bucket() {
		t.Fatalf("ranking with full and queued machines: %+v", ranking)
	}
	for _, candidate := range candidates[:3] {
		loads[candidate.bucket()] = domain.RunnerLoad{RunningRuns: 1, OccupiedRuns: 1}
	}
	winners := map[string]bool{}
	for range 100 {
		winners[rankAutoAssignCandidates(candidates, loads, 5)[0].bucket()] = true
	}
	if len(winners) != 3 {
		t.Fatalf("equal machines did not share ties: %v", winners)
	}
	if got := rankAutoAssignCandidates([]autoAssignCandidate{platform}, loads, 0); len(got) != 1 {
		t.Fatal("unlimited platform lost its capacity")
	}
}

type autoAssignFixture struct {
	t  *testing.T
	e  *Engine
	s  *repo.Store
	ec domain.TelemetryContext
	wf domain.WorkflowDefinition
}

func newAutoAssignFixture(t *testing.T) autoAssignFixture {
	t.Helper()
	e, s := retryEngine(t)
	e.ConfigureExecution("auto-api", "auto-host", time.Minute, false)
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: "auto-pool", Projects: []string{"*"}, Required: true})
	f := autoAssignFixture{t: t, e: e, s: s, ec: domain.TelemetryContext{ProjectID: "auto-project", ResponsibleUserID: 1},
		wf: domain.WorkflowDefinition{ID: "auto-work", Name: "Auto work", SandboxProfileID: repo.DefaultSandboxProfileID,
			Nodes: []domain.WorkflowNode{{ID: "work", Name: "Work", Type: "script", Script: "printf test"}}}}
	f.project(f.ec.ProjectID)
	f.putWorkflow(f.wf)
	return f
}

func (f autoAssignFixture) project(id string) {
	f.t.Helper()
	if err := f.s.PutProject(domain.Project{ID: id, Name: id, OwnerID: 1,
		Members: []domain.ProjectMember{{UserID: 2, Role: domain.ProjectRoleMember}}}); err != nil {
		f.t.Fatal(err)
	}
	if err := f.s.SetProjectRunnerPreference(1, id, "", domain.RunnerSelectionModeAuto); err != nil {
		f.t.Fatal(err)
	}
}

func (f autoAssignFixture) putWorkflow(wf domain.WorkflowDefinition) {
	f.t.Helper()
	if err := f.s.PutWorkflow(wf); err != nil {
		f.t.Fatal(err)
	}
}

func (f autoAssignFixture) machine(id string, owner int64, native bool) domain.Runner {
	f.t.Helper()
	runner := domain.Runner{ID: id, Name: id, OwnerUserID: owner, RunnerVersion: "99.0.0",
		Status: domain.RunnerStatusOnline, OS: "linux", NativeSandboxAvailable: native,
		Runtimes: []domain.RunnerRuntime{
			{Provider: "terminal", Status: domain.RuntimeStatusOnline},
			{Provider: "codex", Status: domain.RuntimeStatusOnline, AuthMode: domain.RuntimeAuthLocal},
		}}
	if owner == 0 {
		runner.Labels = []string{"auto-pool"}
	}
	if err := f.s.PutRunner(runner); err != nil {
		f.t.Fatal(err)
	}
	if owner != 0 {
		if err := f.s.SetRunnerSharedProjects(runner.ID, owner, []string{f.ec.ProjectID}); err != nil {
			f.t.Fatal(err)
		}
	}
	return runner
}

func (f autoAssignFixture) limit(runnerID string, limit int) {
	f.t.Helper()
	if runnerID == "" {
		if err := f.s.SetPlatformRunnerRunLimit(limit, 1); err != nil {
			f.t.Fatal(err)
		}
	} else if err := f.s.SetRunnerRunLimit(runnerID, limit); err != nil {
		f.t.Fatal(err)
	}
}

func (f autoAssignFixture) start(wf string, ec domain.TelemetryContext) domain.Run {
	f.t.Helper()
	run, err := f.e.StartWithRepositoriesContext(wf, "test automatic execution", nil, ec)
	if err != nil {
		f.t.Fatal(err)
	}
	return run
}

func (f autoAssignFixture) fixed(id, runnerID string) {
	f.t.Helper()
	ec := f.ec
	ec.ExecutionRunnerID = runnerID
	if err := f.s.PutRun(domain.Run{ID: id, Status: "running", ExecutionContext: ec, CreatedAt: time.Now().UTC()}); err != nil {
		f.t.Fatal(err)
	}
}

func (f autoAssignFixture) state(id, want string) domain.Run {
	f.t.Helper()
	run, ok := f.s.RunState(id)
	if !ok || run.Status != want {
		f.t.Fatalf("run %s status = %s (found %v), want %s", id, run.Status, ok, want)
	}
	return run
}

func (f autoAssignFixture) release(id string) {
	f.t.Helper()
	run := f.state(id, "running")
	run.Status = "succeeded"
	if err := f.s.PutRun(run); err != nil {
		f.t.Fatal(err)
	}
}

func (f autoAssignFixture) heartbeat(runner domain.Runner, at time.Time) {
	f.t.Helper()
	if err := f.s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{Runtimes: runner.Runtimes, Version: runner.RunnerVersion, NativeSandboxAvailable: runner.NativeSandboxAvailable}, at, at.Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
}

func (f autoAssignFixture) setQueueEnteredAt(id string, at time.Time) {
	f.t.Helper()
	if err := f.s.DB.Table("runs").Where("id = ?", id).Update("queue_entered_at", at).Error; err != nil {
		f.t.Fatal(err)
	}
}

func (f autoAssignFixture) sweepAt(at time.Time) {
	f.t.Helper()
	eval := f.e.autoAssignEvaluator()
	eval.CheckAutoRunReachable = func(run domain.Run, _ time.Time) string {
		return f.e.checkAutoRunReachable(run, at)
	}
	if _, err := f.s.PromoteQueuedRunsWithAuto(eval); err != nil {
		f.t.Fatal(err)
	}
}

func TestAutoAssignUnlimitedPlatformAndScope(t *testing.T) {
	f := newAutoAssignFixture(t)
	pool := f.machine("cloud-pool", 0, false)
	f.limit("", 0)
	if !f.e.PlatformRunnerOnline(f.ec.ProjectID) {
		t.Fatal("platform cloud pool should be online")
	}
	f.project("another")
	for i := range 12 {
		ec := f.ec
		if i%2 == 0 {
			ec.ProjectID = "another"
		}
		run := f.start(f.wf.ID, ec)
		if run.Status != "running" || run.ConcurrencyExempt || run.ExecutionContext.ExecutionRunnerID != pool.ID ||
			run.ExecutionContext.ExecutionPool != domain.ExecutionPoolProjectAuto || run.AdmissionState != "held" {
			t.Fatalf("unexpected platform assignment: %s %+v", run.Status, run.ExecutionContext)
		}
	}
	conversationEC := f.ec
	conversationEC.ExecutionPinned = true
	workspace, err := f.e.StartConversationWorkspace("Borrow a workspace", conversationEC, repo.TestNativeSandboxID)
	if err != nil || !workspace.IsWorkspace() || workspace.ExecutionContext.ExecutionPool == domain.ExecutionPoolProjectAuto {
		t.Fatalf("project auto mode changed conversations: %+v, %v", workspace, err)
	}
	ec := f.ec
	ec.WorkspaceRunID = workspace.ID
	borrowed := f.start(f.wf.ID, ec)
	if !borrowed.UsesConversationWorkspace() || borrowed.ExecutionContext.ExecutionPool == domain.ExecutionPoolProjectAuto ||
		borrowed.ExecutionContext.ExecutionRunnerID != "" || !borrowed.ExecutionContext.ExecutionPinned {
		t.Fatalf("borrowed workspace was reassigned: %+v", borrowed.ExecutionContext)
	}
	ec = f.ec
	ec.ProjectID = ""
	if personal := f.start(f.wf.ID, ec); personal.ExecutionContext.ExecutionPool == domain.ExecutionPoolProjectAuto {
		t.Fatalf("unscoped SOP was auto-assigned: %+v", personal.ExecutionContext)
	}
	loads, err := f.s.LoadSnapshots(nil)
	if err != nil || loads[repo.PlatformAdmissionBucketKey] != (domain.RunnerLoad{RunningRuns: 14, OccupiedRuns: 14}) {
		t.Fatalf("load counts workspaces or misses a project: %+v, %v", loads, err)
	}
}

func TestAutoAssignElasticPromotionMergesFixedFIFO(t *testing.T) {
	for _, target := range []string{"platform", "shared"} {
		t.Run(target, func(t *testing.T) {
			f := newAutoAssignFixture(t)
			var fixedRunner, wantRunner string
			if target == "shared" {
				runner := f.machine("shared-only", 2, false)
				fixedRunner, wantRunner = runner.ID, runner.ID
			} else {
				wantRunner = f.machine("pool-only", 0, false).ID
			}
			f.limit(fixedRunner, 1)
			f.fixed("holder", fixedRunner)
			f.fixed("fixed-first", fixedRunner)
			auto := f.start(f.wf.ID, f.ec)
			f.fixed("fixed-last", fixedRunner)
			if auto.Status != "queued" || auto.AdmissionState != "queued" || auto.OwnerInstanceID != "" ||
				auto.ExecutionContext.ExecutionRunnerID != "" || auto.ExecutionContext.ExecutionMode != "" ||
				auto.WorkflowSnapshot.SandboxSnapshot == nil || len(auto.Events) != 1 || auto.Events[0].Type != "run.queued" {
				t.Fatalf("elastic queue persisted a binding or lost its sandbox: %+v", auto)
			}
			f.release("holder")
			f.e.promoteQueuedRuns()
			f.state("fixed-first", "running")
			f.state(auto.ID, "queued")
			f.release("fixed-first")
			f.e.promoteQueuedRuns()
			bound := f.state(auto.ID, "running")
			f.state("fixed-last", "queued")
			if bound.ExecutionContext.ExecutionRunnerID != wantRunner || bound.ConcurrencyExempt != (target == "shared") ||
				len(bound.Events) != 3 || bound.Events[1].Type != "execution.bound" || bound.Events[2].Type != "run.started" {
				t.Fatalf("bound run: %+v", bound)
			}
			f.release(auto.ID)
			f.e.promoteQueuedRuns()
			f.state("fixed-last", "running")
		})
	}
}

func TestAutoAssignFreezesAutomaticSandboxAndSkipsIncompatibleHead(t *testing.T) {
	f := newAutoAssignFixture(t)
	pool := f.machine("docker-platform", 0, false)
	shared := f.machine("native-shared", 2, true)
	f.limit("", 1)
	f.limit(shared.ID, 1)
	f.fixed("pool-holder", "")
	f.fixed("native-holder", shared.ID)

	wf := f.wf
	wf.ID, wf.AutoSelectSandbox = "auto-sandbox", true
	f.putWorkflow(wf)
	calls := 0
	f.e.SelectSOPSandbox = func(_ context.Context, sel SOPSandboxSelection) string {
		calls++
		has := func(id string) bool {
			return slices.ContainsFunc(sel.Candidates, func(c SOPSandboxCandidate) bool { return c.ID == id })
		}
		if !has(repo.TestNativeSandboxID) || !has(repo.DefaultSandboxProfileID) {
			t.Fatalf("selector did not see the union of supported drivers: %+v", sel.Candidates)
		}
		return repo.TestNativeSandboxID
	}
	head := f.start(wf.ID, f.ec)
	tail := f.start(f.wf.ID, f.ec)
	if head.Status != "queued" || tail.Status != "queued" || calls != 1 ||
		head.WorkflowSnapshot.SandboxProfileID != repo.TestNativeSandboxID ||
		!slices.ContainsFunc(head.Events, func(e domain.RunEvent) bool { return e.Type == domain.RunEventSandboxSelected }) {
		t.Fatalf("no frozen automatic selection: head=%+v, tail=%s, calls=%d", head, tail.Status, calls)
	}
	f.release("pool-holder")
	f.e.promoteQueuedRuns()
	f.state(head.ID, "queued")
	if got := f.state(tail.ID, "running"); got.ExecutionContext.ExecutionRunnerID != pool.ID {
		t.Fatalf("tail bound to %s", got.ExecutionContext.ExecutionRunnerID)
	}
	f.release("native-holder")
	f.e.promoteQueuedRuns()
	if got := f.state(head.ID, "running"); got.ExecutionContext.ExecutionRunnerID != shared.ID ||
		got.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverNative || calls != 1 {
		t.Fatalf("promotion recalculated auto sandbox: %+v, calls=%d", got, calls)
	}
}

func TestAutoAssignFreezesGeneratedWorkBranchAndSkipsOlderRunners(t *testing.T) {
	f := newAutoAssignFixture(t)
	older := f.machine("older-pool", 0, false)
	older.RunnerVersion = domain.RunnerVersionDefaultSelection
	if err := f.s.PutRunner(older); err != nil {
		t.Fatal(err)
	}
	compatible := f.machine("compatible-owner", f.ec.ResponsibleUserID, false)
	f.limit(compatible.ID, 1)
	f.fixed("holder", compatible.ID)

	repository := domain.Repository{
		ID: "auto-branch", ProjectID: f.ec.ProjectID, Name: "Auto branch", DefaultBranch: "main", LocalPath: t.TempDir(),
		WorkBranchNaming: &domain.WorkBranchNaming{Mode: domain.WorkBranchNamingAI, ExecutorID: "codex", Model: "branch-model"},
	}
	if err := f.s.PutRepository(repository); err != nil {
		t.Fatal(err)
	}
	calls := 0
	f.e.GenerateSOPWorkBranch = func(_ context.Context, req SOPWorkBranchRequest) (string, error) {
		calls++
		if req.Execution.ExecutionRunnerID != compatible.ID || req.Executor.Executor != "codex" || req.Executor.Model != "branch-model" {
			t.Fatalf("branch naming lost the requested executor, model or eligible machine: %+v", req)
		}
		return "topic/approved-branch", nil
	}
	run, err := f.e.StartWithRepositoriesContext(f.wf.ID, "Name the task branch", []domain.RepositoryContext{
		{RepositoryID: repository.ID, Name: repository.Name, BaseBranch: repository.DefaultBranch, LocalPath: repository.LocalPath},
	}, f.ec)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "queued" || run.ExecutionContext.ExecutionRunnerID != "" ||
		run.Repository.WorkBranch != "topic/approved-branch" || !run.Repository.CreateNewWorkBranch {
		t.Fatalf("expected an unbound run with its generated branch: %+v", run)
	}
	f.release("holder")
	f.e.promoteQueuedRuns()
	bound := f.state(run.ID, "running")
	if bound.ExecutionContext.ExecutionRunnerID != compatible.ID || bound.Repository != run.Repository || calls != 1 {
		t.Fatalf("promotion changed the selected branch or ran on an incompatible machine: runner=%s repo=%+v calls=%d",
			bound.ExecutionContext.ExecutionRunnerID, bound.Repository, calls)
	}
}

func TestAutoAssignRequiresResponsibleUsersCredentials(t *testing.T) {
	f := newAutoAssignFixture(t)
	pool := f.machine("pool-local-login", 0, false)
	other := f.machine("shared-local-login", 2, false)
	if err := f.s.PutAgent(domain.AgentDefinition{ID: "auto-agent", Name: "Auto role", ProjectID: f.ec.ProjectID}); err != nil {
		t.Fatal(err)
	}
	wf := f.wf
	wf.ID, wf.ProjectID = "auto-with-agent", f.ec.ProjectID
	wf.Nodes = []domain.WorkflowNode{{ID: "work", Name: "Agent work", Type: "agent", AgentID: "auto-agent"}}
	f.putWorkflow(wf)
	if _, err := f.e.StartWithRepositoriesContext(wf.ID, "", nil, f.ec); err == nil || !strings.Contains(err.Error(), "执行器凭据") {
		t.Fatalf("another machine's CLI login qualified: %v", err)
	}
	if _, err := f.s.UpdateUserCredentials(1, repo.UserCredentialUpdate{CodexAPIKey: "auto-assign-fixture-key"}); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []autoAssignCandidate{{runner: pool}, {runner: other, shared: true}} {
		if err := f.e.planAutoAssignCandidate(&candidate, wf, f.ec, nil); err != nil ||
			candidate.executorDefaults["work"].Executor != "codex" || sopRunnerAuthMode(candidate.bind(f.ec), candidate.runner, "codex") != domain.RuntimeAuthPersonal {
			t.Fatalf("personal credential unavailable for %s: %+v, %v", candidate.runner.ID, candidate.executorDefaults, err)
		}
	}
	if run := f.start(wf.ID, f.ec); run.WorkflowSnapshot.ExecutorDefaults["work"].Executor != "codex" {
		t.Fatalf("executor defaults not frozen: %+v", run.WorkflowSnapshot.ExecutorDefaults)
	}
	requirements, err := f.e.SOPExecutorRequirements(wf, 1, f.ec.ProjectID)
	if err != nil || len(requirements) != 1 || !requirements[0].Configured {
		t.Fatalf("auto-assign preflight = %+v, %v", requirements, err)
	}
}

func TestAutoAssignOfflineGraceAndRevocation(t *testing.T) {
	f := newAutoAssignFixture(t)
	runner := f.machine("only-shared", 2, false)
	f.limit(runner.ID, 1)
	f.fixed("hold", runner.ID)
	older := f.start(f.wf.ID, f.ec)
	offlineAt := time.Now().UTC().Add(-autoAssignOfflineGrace - time.Second)
	f.setQueueEnteredAt(older.ID, offlineAt.Add(-time.Minute))
	f.heartbeat(runner, offlineAt.Add(-time.Second))
	if err := f.s.MarkRunnerOffline(runner.ID, offlineAt); err != nil {
		t.Fatal(err)
	}

	owned := f.machine("owner-shared", f.ec.ResponsibleUserID, false)
	f.limit(owned.ID, 1)
	f.fixed("owner-hold", owned.ID)
	recent := f.start(f.wf.ID, f.ec)
	if err := f.s.SetRunnerSharedProjects(owned.ID, owned.OwnerUserID, nil); err != nil {
		t.Fatal(err)
	}
	f.e.promoteQueuedRuns()
	f.state(recent.ID, "queued")
	if got := f.state(older.ID, "failed"); got.AdmissionState != "unstarted" || !strings.Contains(got.Events[len(got.Events)-1].Message, "2 分钟") {
		t.Fatalf("offline queue did not explain the timeout: %+v", got)
	}
	if err := f.s.SetRunnerSharedProjects(runner.ID, runner.OwnerUserID, nil); err != nil {
		t.Fatal(err)
	}
	f.e.promoteQueuedRuns()
	if got := f.state(recent.ID, "failed"); !strings.Contains(got.Events[len(got.Events)-1].Message, "已无兼容") {
		t.Fatalf("revoked queue did not fail immediately: %+v", got)
	}
	if f.s.ResolveRunnerDefaults(f.ec.ResponsibleUserID, f.ec.ProjectID).ProjectRunnerMode != domain.RunnerSelectionModeAuto {
		t.Fatal("revocation removed auto mode")
	}
}

func TestAutoAssignOfflineGraceStartsWhenBusyRunnerDisconnects(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		reconnects bool
	}{
		{name: "reconnects", reconnects: true},
		{name: "stays-offline"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newAutoAssignFixture(t)
			runner := f.machine("busy-shared", 2, false)
			f.limit(runner.ID, 1)
			holder := f.start(f.wf.ID, f.ec)
			waiting := f.start(f.wf.ID, f.ec)
			f.state(holder.ID, "running")
			f.state(waiting.ID, "queued")

			disconnectedAt := time.Now().UTC().Truncate(time.Second).Add(-autoAssignOfflineGrace - time.Second)
			queuedAt := disconnectedAt.Add(-3 * time.Minute)
			f.setQueueEnteredAt(waiting.ID, queuedAt)
			other := f.machine("long-offline", 2, false)
			if err := f.s.MarkRunnerOffline(other.ID, queuedAt.Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			f.heartbeat(runner, disconnectedAt.Add(-time.Second))
			f.sweepAt(disconnectedAt.Add(-time.Second))
			f.state(waiting.ID, "queued")

			if err := f.s.MarkRunnerOffline(runner.ID, disconnectedAt); err != nil {
				t.Fatal(err)
			}
			f.sweepAt(disconnectedAt.Add(time.Second))
			f.state(waiting.ID, "queued")

			if scenario.reconnects {
				f.heartbeat(runner, disconnectedAt.Add(10*time.Second))
				f.release(holder.ID)
				f.e.promoteQueuedRuns()
				if got := f.state(waiting.ID, "running"); got.ExecutionContext.ExecutionRunnerID != runner.ID {
					t.Fatalf("promoted run bound to %s, want %s", got.ExecutionContext.ExecutionRunnerID, runner.ID)
				}
				return
			}
			f.sweepAt(disconnectedAt.Add(autoAssignOfflineGrace))
			f.state(waiting.ID, "queued")
			f.sweepAt(disconnectedAt.Add(autoAssignOfflineGrace + time.Second))
			failed := f.state(waiting.ID, "failed")
			event := failed.Events[len(failed.Events)-1]
			if event.Type != domain.RunEventFailed || !strings.Contains(event.Message, "离线超过 2 分钟") {
				t.Fatalf("unexpected failure event: %+v", event)
			}
		})
	}
}

func TestAutoAssignPlatformPoolBindingAndCompatibility(t *testing.T) {
	f := newAutoAssignFixture(t)
	older := f.machine("older-pool", 0, false)
	older.RunnerVersion = domain.RunnerVersionDefaultSelection
	if err := f.s.PutRunner(older); err != nil {
		t.Fatal(err)
	}
	repositories := []domain.RepositoryContext{{RepositoryID: "origin", Provider: domain.RepositoryProviderSSH}}
	if _, err := f.e.StartWithRepositoriesContext(f.wf.ID, "", repositories, f.ec); err == nil || !strings.Contains(err.Error(), "Git SSH") {
		t.Fatalf("platform accepted a runner without the required Git transport: %v", err)
	}
	compatible := f.machine("compatible-pool", 0, false)
	run, err := f.e.StartWithRepositoriesContext(f.wf.ID, "", repositories, f.ec)
	if err != nil || run.ExecutionContext.ExecutionRunnerID != compatible.ID {
		t.Fatalf("run did not choose a compatible pool backend: %+v, %v", run.ExecutionContext, err)
	}
	compatible.Status = domain.RunnerStatusOffline
	if err := f.s.PutRunner(compatible); err != nil {
		t.Fatal(err)
	}
	f.machine("replacement-pool", 0, false)
	if got, err := f.e.bindPoolRunner(context.Background(), run, "work"); err == nil || got.ExecutionContext.ExecutionRunnerID != compatible.ID {
		t.Fatalf("offline auto-assigned platform run switched machines: %+v, %v", got.ExecutionContext, err)
	}
}

func TestAutoAssignCanRunOnLocalPlatform(t *testing.T) {
	if !runtime.NativeSandboxAvailable(domain.SandboxDriverNative) {
		t.Skip("native sandbox unavailable")
	}
	f := newAutoAssignFixture(t)
	f.e.ConfigureCloudRunnerPool(CloudRunnerPool{})
	f.e.ConfigureExecution("auto-worker", "auto-host", time.Minute, true)
	t.Cleanup(func() { _ = f.e.Drain(context.Background()) })
	wf := f.wf
	wf.ID, wf.SandboxProfileID = "local-auto", repo.TestNativeSandboxID
	wf.Nodes = []domain.WorkflowNode{{ID: "gate", Name: "Gate", Type: "approval"}}
	f.putWorkflow(wf)
	run := f.start(wf.ID, f.ec)
	if run.ExecutionContext.ExecutionMode != domain.ExecutionModeCloud || run.ExecutionContext.ExecutionRunnerID != "" ||
		run.ExecutionContext.ExecutionPool != domain.ExecutionPoolProjectAuto || run.ConcurrencyExempt {
		t.Fatalf("local platform was not bound: %+v", run.ExecutionContext)
	}
	waitRun(t, f.s, run.ID, 5*time.Second, func(run domain.Run) bool { return run.Status == "waiting" })
}

func TestAutoAssignPromotionWakeAcrossProcesses(t *testing.T) {
	f := newAutoAssignFixture(t)
	worker := New(f.s, runtime.NewManager(t.TempDir()))
	const token = "promotion-fixture-token"
	worker.ConfigureControl(ControlConfig{Token: token})
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+queuedRunPromotionPath, worker.HandleQueuedRunPromotion)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	req := httptest.NewRequest(http.MethodPost, queuedRunPromotionPath, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated promotion wake: %d", rec.Code)
	}
	f.e.ConfigureControl(ControlConfig{Token: token, FallbackURL: srv.URL})
	f.e.PromoteQueuedRunsAsync()
	select {
	case <-worker.claimKick:
	case <-time.After(time.Second):
		t.Fatal("API-only process did not wake the worker")
	}
}

func TestAutoAssignSOPIdleReclaimPromotesAndRetryKeepsMachine(t *testing.T) {
	f := newAutoAssignFixture(t)
	runner := f.machine("first-machine", 1, false)
	f.limit(runner.ID, 1)
	parent := f.start(f.wf.ID, f.ec)
	if parent.ExecutionContext.ExecutionRunnerID != runner.ID || !parent.ConcurrencyExempt {
		t.Fatalf("parent target = %+v", parent.ExecutionContext)
	}
	childEC := f.ec
	childEC.ParentRunID, childEC.WorkspaceRunID = parent.ID, parent.ID
	child := f.start(f.wf.ID, childEC)
	if child.Status != "running" || child.ExecutionContext.ExecutionRunnerID != runner.ID || !child.ConcurrencyExempt {
		t.Fatalf("child did not inherit its parent's slot and machine: %+v", child)
	}
	f.release(child.ID)
	parent.Status, parent.Nodes["work"].Status = "failed", "failed"
	if err := f.s.PutRun(parent); err != nil {
		t.Fatal(err)
	}
	waiting := f.start(f.wf.ID, f.ec)
	f.state(waiting.ID, "queued")
	root := filepath.Join(t.TempDir(), "target-checkout")
	writeSOPIdleFile(t, root)
	transfers := &runtime.CheckpointTransfers{}
	t.Cleanup(transfers.Close)
	f.e.WorkspaceCheckpointTransport = func(ctx context.Context, run domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
		if run.ExecutionContext.ExecutionRunnerID != runner.ID {
			return domain.RunnerWorkspaceResponse{}, fmt.Errorf("checkpoint was routed to %s", run.ExecutionContext.ExecutionRunnerID)
		}
		return transfers.Handle(ctx, root, req), nil
	}
	now := time.Now().UTC()
	parent = setSOPIdleTime(t, f.s, parent, now.Add(-ConversationWorkspaceIdleTTL-time.Minute))
	f.e.cleanupWorkspace(parent, now)
	assertSOPReclaimed(t, f.s, parent.ID)
	f.e.promoteQueuedRuns()
	f.state(waiting.ID, "running")

	other := f.machine("new-default", 1, false)
	if err := f.s.SetProjectDefaultRunner(f.ec.ResponsibleUserID, f.ec.ProjectID, other.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.e.Retry(parent.ID, "", "", ""); err != nil {
		t.Fatal(err)
	}
	queued := f.state(parent.ID, "queued")
	if queued.ExecutionContext.ExecutionRunnerID != runner.ID || !queued.ConcurrencyExempt || queued.WorkspaceCleanedAt.IsZero() {
		t.Fatalf("retry changed the machine or restored before admission: %+v", queued)
	}
	f.e.promoteQueuedRuns()
	f.state(parent.ID, "queued")
	f.release(waiting.ID)
	f.e.promoteQueuedRuns()
	got := f.state(parent.ID, "running")
	if got.ExecutionContext.ExecutionRunnerID != runner.ID || got.ExecutionContext.ExecutionPool != domain.ExecutionPoolProjectAuto ||
		got.WorkspaceCleanedAt.IsZero() || !got.ConcurrencyExempt {
		t.Fatalf("retry moved to another machine: %+v", got)
	}
}

func TestAutoAssignSplitAPIWorkerSeesPlatformOnline(t *testing.T) {
	f := newAutoAssignFixture(t)
	f.e.ConfigureCloudRunnerPool(CloudRunnerPool{})
	if f.e.PlatformRunnerOnline(f.ec.ProjectID) {
		t.Fatal("api-only process with no worker heartbeat should report platform offline")
	}
	if err := f.s.HeartbeatEngineInstance(repo.EngineInstance{
		InstanceID: "worker-live", Role: "worker", WorkspaceHost: "worker-host", ControlURL: "http://127.0.0.1:18081",
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if !f.e.PlatformRunnerOnline(f.ec.ProjectID) {
		t.Fatal("api-only process with live worker heartbeat should report platform online")
	}
	run := f.start(f.wf.ID, f.ec)
	if run.Status != "running" || run.ConcurrencyExempt || run.ExecutionContext.ExecutionMode != domain.ExecutionModeCloud ||
		run.ExecutionContext.ExecutionRunnerID != "" || run.ExecutionContext.ExecutionPool != domain.ExecutionPoolProjectAuto {
		t.Fatalf("expected platform assignment via split api+worker, got %s %+v", run.Status, run.ExecutionContext)
	}
	if err := f.s.DeleteEngineInstance("worker-live"); err != nil {
		t.Fatal(err)
	}
	if f.e.PlatformRunnerOnline(f.ec.ProjectID) {
		t.Fatal("platform should return offline once last worker expires")
	}
}

func TestAutoAssignOfflineCloudPoolGracePublishesFailureAndRetries(t *testing.T) {
	f := newAutoAssignFixture(t)
	pool := f.machine("pool-only", 0, false)
	f.limit("", 1)
	holder := f.start(f.wf.ID, f.ec)
	f.state(holder.ID, "running")
	waiting := f.start(f.wf.ID, f.ec)
	f.state(waiting.ID, "queued")

	ch, unsub, err := f.e.Subscribe(waiting.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()
	select {
	case <-ch: // drain initial queued snapshot
	default:
	}

	offlineAt := time.Now().UTC().Truncate(time.Second).Add(-autoAssignOfflineGrace - time.Second)
	const heartbeatTimeout = 90 * time.Second
	f.setQueueEnteredAt(waiting.ID, offlineAt.Add(-2*time.Minute))
	f.heartbeat(pool, offlineAt.Add(-heartbeatTimeout-time.Second))
	f.s.MarkOfflineRunners(heartbeatTimeout, offlineAt)
	f.sweepAt(offlineAt.Add(30 * time.Second))
	f.state(waiting.ID, "queued")

	f.sweepAt(offlineAt.Add(autoAssignOfflineGrace + time.Second))
	failed := f.state(waiting.ID, "failed")
	if failed.AdmissionState != "unstarted" {
		t.Fatalf("failed elastic run should be unstarted, got %q", failed.AdmissionState)
	}
	select {
	case published := <-ch:
		if published.Status != "failed" {
			t.Fatalf("expected published failed event, got %s", published.Status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected SSE publish when unreachable auto-assign run fails")
	}

	f.heartbeat(pool, time.Now().UTC())
	f.release(holder.ID)
	if err := f.e.Retry(waiting.ID, "", "", ""); err != nil {
		t.Fatalf("retry unbound failed auto-assign run: %v", err)
	}
	f.state(waiting.ID, "queued")
	f.e.promoteQueuedRuns()
	got := f.state(waiting.ID, "running")
	if got.ExecutionContext.ExecutionRunnerID != pool.ID || got.ConcurrencyExempt {
		t.Fatalf("retried auto-assign run did not bind to recovered pool runner: %+v", got)
	}
}

func putStartMSBRunner(t *testing.T, s *repo.Store, id string, owner int64, sharedProjects []string) domain.Runner {
	t.Helper()
	r := domain.Runner{
		ID: id, Name: id, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0",
		Status: domain.RunnerStatusOnline, OwnerUserID: owner,
	}
	if err := s.RegisterRunner(r, false); err != nil {
		t.Fatal(err)
	}
	if owner > 0 && len(sharedProjects) > 0 {
		if err := s.SetRunnerSharedProjects(id, owner, sharedProjects); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestMicrosandboxStartFixedRunnerNeverSwitchesMachine(t *testing.T) {
	e, s := retryEngine(t)
	e.ConfigureExecution("msb-start-fixed", "host", time.Minute, false)
	projectID := "msb-start-p"
	if err := s.PutProject(domain.Project{ID: projectID, Key: "MSBSP", Name: "p", OwnerID: 1}); err != nil {
		t.Fatal(err)
	}
	msb := putMicrosandboxAsset(t, s, "msb-start-fixed-box", projectID, false, "JDK 21")
	a := putStartMSBRunner(t, s, "msb-start-a", 1, []string{projectID})
	b := putStartMSBRunner(t, s, "msb-start-b", 1, []string{projectID})
	setRunnerMSBReadiness(t, s, a.ID, "unready")
	setRunnerMSBReadiness(t, s, b.ID, "ready")

	wf := domain.WorkflowDefinition{
		ID: "msb-start-fixed-wf", Name: "MSB fixed", ProjectID: projectID, Version: 1, Status: "published",
		AutoSelectSandbox: false, SandboxProfileID: msb.ID,
		Nodes: []domain.WorkflowNode{{ID: "n1", Name: "Run", Type: "script", Script: "true"}},
	}
	if err := s.PutWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	runsBefore := len(s.Runs())
	ecManual := domain.TelemetryContext{ProjectID: projectID, ResponsibleUserID: 1, ExecutionRunnerID: a.ID, ExecutionPinned: true}

	// AC-14 manual fixed A unready while B ready -> reject, no new run, no switch to B.
	if _, err := e.StartWithRepositoriesContext(wf.ID, "run", nil, ecManual); err == nil {
		t.Fatal("AC-14 expected error for unready fixed runner A")
	}
	if len(s.Runs()) != runsBefore {
		t.Fatal("AC-14 created a run for unready fixed A")
	}

	// Workflow/issue runner binding pinned to A (WorkflowRunnerPinned via IssueRunnerID).
	ecIssue := domain.TelemetryContext{ProjectID: projectID, ResponsibleUserID: 1, IssueRunnerID: a.ID}
	if _, err := e.StartWithRepositoriesContext(wf.ID, "dispatch", nil, ecIssue); err == nil {
		t.Fatal("AC-14 expected error for issue-pinned unready A")
	}
	if len(s.Runs()) != runsBefore {
		t.Fatal("AC-14 issue binding queued/created run on unready A")
	}

	// A ready -> uses A only (both manual and pinned).
	setRunnerMSBReadiness(t, s, a.ID, "ready")
	run, err := e.StartWithRepositoriesContext(wf.ID, "run", nil, ecManual)
	if err != nil || run.ExecutionContext.ExecutionRunnerID != a.ID || run.WorkflowSnapshot.SandboxSnapshot == nil ||
		run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatalf("AC-14 ready A should start on A: runner=%q status=%q err=%v", run.ExecutionContext.ExecutionRunnerID, run.Status, err)
	}
	pinnedRun, err := e.StartWithRepositoriesContext(wf.ID, "dispatch", nil, ecIssue)
	if err != nil || pinnedRun.ExecutionContext.ExecutionRunnerID != a.ID {
		t.Fatalf("AC-14 ready issue-pinned A should bind A: runner=%q err=%v", pinnedRun.ExecutionContext.ExecutionRunnerID, err)
	}
}

func TestMicrosandboxStartAutoAssignOnlyReadyAuthorizedCapacity(t *testing.T) {
	f := newAutoAssignFixture(t)
	msb := putMicrosandboxAsset(t, f.s, "msb-aa-start-box", f.ec.ProjectID, false, "JDK 21")
	wf, _ := f.s.Workflow(f.wf.ID)
	wf.AutoSelectSandbox = true
	f.putWorkflow(wf)

	mkShared := func(id string, owner int64, shared bool) domain.Runner {
		r := domain.Runner{ID: id, Name: id, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0",
			Status: domain.RunnerStatusOnline, OwnerUserID: owner,
			Runtimes: []domain.RunnerRuntime{
				{Provider: "terminal", Status: domain.RuntimeStatusOnline},
				{Provider: "codex", Status: domain.RuntimeStatusOnline, AuthMode: domain.RuntimeAuthLocal},
			}}
		if err := f.s.RegisterRunner(r, false); err != nil {
			t.Fatal(err)
		}
		if shared {
			if err := f.s.SetRunnerSharedProjects(id, owner, []string{f.ec.ProjectID}); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	// A: idle unready; B: ready free; C: ready full (RunLimit 1); D: ready but not shared to project.
	a := mkShared("msb-aa-a", 1, true)
	b := mkShared("msb-aa-b", 1, true)
	c := mkShared("msb-aa-c", 1, true)
	d := mkShared("msb-aa-d", 99, false)
	for _, r := range []domain.Runner{a, b, c} {
		setRunnerMSBReadiness(t, f.s, r.ID, "ready")
	}
	setRunnerMSBReadiness(t, f.s, a.ID, "unready")
	setRunnerMSBReadiness(t, f.s, d.ID, "ready")
	f.limit(c.ID, 1)
	if err := f.s.PutRun(domain.Run{ID: "msb-aa-c-busy", Status: "running", AdmissionState: "held",
		ExecutionContext: domain.TelemetryContext{ProjectID: f.ec.ProjectID, ResponsibleUserID: 1, ExecutionRunnerID: c.ID}, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}

	f.e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { return msb.ID }
	ec := f.ec // auto runner mode
	run, err := f.e.StartWithRepositoriesContext(f.wf.ID, "auto", nil, ec)
	if err != nil || run.ExecutionContext.ExecutionRunnerID != b.ID {
		t.Fatalf("AC-15 only ready authorized machine B with capacity should take run: got %q err=%v", run.ExecutionContext.ExecutionRunnerID, err)
	}

	// AC-18 b unready, only C ready but full -> first submission enters project-auto queue (not rejected, not bound to A/B).
	setRunnerMSBReadiness(t, f.s, b.ID, "unready")
	qrun, qerr := f.e.StartWithRepositoriesContext(f.wf.ID, "auto queue", nil, ec)
	if qerr != nil || qrun.Status != "queued" {
		t.Fatalf("AC-18 ready-but-full autoAssign should queue first submission: status=%q err=%v", qrun.Status, qerr)
	}
	if err := f.e.Cancel(qrun.ID); err != nil {
		t.Fatal(err)
	}

	// AC-23 autoAssign with ALL candidates unready -> reject even though Docker available, no downgrade, no queue.
	setRunnerMSBReadiness(t, f.s, c.ID, "unready")
	runsBefore := len(f.s.Runs())
	if _, err := f.e.StartWithRepositoriesContext(f.wf.ID, "auto again", nil, ec); err == nil {
		t.Fatal("AC-23 expected autoAssign start rejection when no ready MSB candidates")
	}
	if len(f.s.Runs()) != runsBefore {
		t.Fatal("AC-23 autoAssign created a run when no ready candidates")
	}

	// AC-24: selection returns MSB while unready, admission gets current-epoch ready -> proceed on MSB.
	f.e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string {
		setRunnerMSBReadiness(t, f.s, a.ID, "ready")
		return msb.ID
	}
	run2, err := f.e.StartWithRepositoriesContext(f.wf.ID, "auto recovered", nil, ec)
	if err != nil || run2.ExecutionContext.ExecutionRunnerID != a.ID ||
		run2.WorkflowSnapshot.SandboxSnapshot == nil || run2.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatalf("AC-24 start after readiness recovered during selection must proceed on A with MSB: runner=%q err=%v", run2.ExecutionContext.ExecutionRunnerID, err)
	}
}

func TestMicrosandboxStartAC23NoFallbackAcrossThreeSources(t *testing.T) {
	for _, source := range []string{"explicit", "preferred", "agent"} {
		t.Run(source, func(t *testing.T) {
			e, s := retryEngine(t)
			e.ConfigureExecution("msb-ac23", "host", time.Minute, false)
			projectID := "msb-ac23-p"
			if err := s.PutProject(domain.Project{ID: projectID, Key: "AC23", Name: "p", OwnerID: 1}); err != nil {
				t.Fatal(err)
			}
			msb := putMicrosandboxAsset(t, s, "msb-ac23-"+source, projectID, false, "JDK 21")
			// Default docker profile exists from OpenTest; ensure a project docker candidate too.
			dockerBox := domain.SandboxProfile{ID: "docker-ac23-" + source, Name: "docker", ProjectID: projectID, Driver: domain.SandboxDriverDocker, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine\n"}}
			if err := s.PutSandbox(dockerBox); err != nil {
				t.Fatal(err)
			}
			runner := putStartMSBRunner(t, s, "msb-ac23-r-"+source, 1, []string{projectID})
			setRunnerMSBReadiness(t, s, runner.ID, "unready")
			if err := s.PutRepository(domain.Repository{ID: "msb-ac23-repo-" + source, Name: "r", ProjectID: projectID, PreferredSandboxID: ""}); err != nil {
				t.Fatal(err)
			}
			wf := domain.WorkflowDefinition{
				ID: "msb-ac23-wf-" + source, Name: "wf", ProjectID: projectID, Version: 1, Status: "published",
				AutoSelectSandbox: true, SandboxProfileID: msb.ID,
				Nodes: []domain.WorkflowNode{{ID: "n1", Name: "Run", Type: "script", Script: "true"}},
			}
			var repos []domain.RepositoryContext
			switch source {
			case "explicit":
				wf.AutoSelectSandbox = false
			case "preferred":
				if err := s.PutRepository(domain.Repository{ID: "msb-ac23-repo-" + source, Name: "r", ProjectID: projectID, PreferredSandboxID: msb.ID}); err != nil {
					t.Fatal(err)
				}
				repos = []domain.RepositoryContext{{RepositoryID: "msb-ac23-repo-" + source}}
			}
			if err := s.PutWorkflow(wf); err != nil {
				t.Fatal(err)
			}
			modelCalls := 0
			e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { modelCalls++; return msb.ID }
			if err := s.SetProjectRunnerPreference(1, projectID, runner.ID, ""); err != nil {
				t.Fatal(err)
			}
			runsBefore := len(s.Runs())
			if _, err := e.StartWithRepositoriesContext(wf.ID, "go", repos, domain.TelemetryContext{ProjectID: projectID, ResponsibleUserID: 1}); err == nil {
				t.Fatalf("AC-23 %s source must reject unready MSB even with Docker available", source)
			}
			if len(s.Runs()) != runsBefore {
				t.Fatal("AC-23 rejection left a run row or queued fallback")
			}
			if source == "preferred" && modelCalls != 0 {
				t.Fatalf("preferred MSB must skip model, got %d calls", modelCalls)
			}
			if source == "agent" && modelCalls != 1 {
				t.Fatalf("agent selection must keep model call once (got %d)", modelCalls)
			}
			// Preferences and repository preferred sandbox remain unmodified.
			rd, _ := s.Repository("msb-ac23-repo-" + source)
			if source == "preferred" && rd.PreferredSandboxID != msb.ID {
				t.Fatalf("AC-23 repository preference changed: %q", rd.PreferredSandboxID)
			}
			// Restore ready: same selection continues on original MSB asset (AC-24 for fixed).
			setRunnerMSBReadiness(t, s, runner.ID, "ready")
			r, err := e.StartWithRepositoriesContext(wf.ID, "go", repos, domain.TelemetryContext{ProjectID: projectID, ResponsibleUserID: 1})
			if err != nil || r.WorkflowSnapshot.SandboxProfileID != msb.ID || r.ExecutionContext.ExecutionRunnerID != runner.ID {
				t.Fatalf("AC-24 expected ready recovery on original MSB and runner A: profile=%s runner=%s err=%v", r.WorkflowSnapshot.SandboxProfileID, r.ExecutionContext.ExecutionRunnerID, err)
			}
		})
	}
}

func TestMicrosandboxCheckAutoRunReachableGraceAndOnlineUnready(t *testing.T) {
	f := newAutoAssignFixture(t)
	msb := putMicrosandboxAsset(t, f.s, "msb-reach-box", f.ec.ProjectID, false, "JDK 21")
	f.s.SetPlatformRunnerRunLimit(5, 1)

	mkRunner := func(id string, owner int64, labels []string) domain.Runner {
		r := domain.Runner{ID: id, Name: id, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0",
			Status: domain.RunnerStatusOnline, OwnerUserID: owner, Labels: labels,
			Runtimes: []domain.RunnerRuntime{{Provider: "terminal", Status: domain.RuntimeStatusOnline}, {Provider: "codex", Status: domain.RuntimeStatusOnline, AuthMode: domain.RuntimeAuthLocal}}}
		if err := f.s.RegisterRunner(r, false); err != nil {
			t.Fatal(err)
		}
		if owner > 0 {
			if err := f.s.SetRunnerSharedProjects(id, owner, []string{f.ec.ProjectID}); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	markOfflineAt := func(id string, at time.Time) {
		if err := f.s.DB.Table("runners").Where("id = ?", id).Updates(map[string]any{"status": domain.RunnerStatusOffline, "last_seen_at": at, "updated_at": at}).Error; err != nil {
			t.Fatal(err)
		}
	}

	// Scenario 1: A last ready goes offline at t0, B went offline earlier at t0-30m; QueueEnteredAt even earlier (t0-20m).
	a := mkRunner("msb-reach-a", 0, []string{"auto-pool"})
	b := mkRunner("msb-reach-b", 1, nil)
	nowBase := time.Now().UTC()
	offlineA := nowBase.Add(-30 * time.Second)
	setRunnerMSBReadiness(t, f.s, a.ID, "ready") // report written while online, then A went offline -> must not count
	markOfflineAt(b.ID, offlineA.Add(-10*time.Minute))
	markOfflineAt(a.ID, offlineA)
	// force A offline status again since setRunnerMSBReadiness doesn't touch status, verify runner record:
	ar, _ := f.s.Runner(a.ID)
	if ar.Status != domain.RunnerStatusOffline {
		t.Fatalf("A should be offline, got %s", ar.Status)
	}

	run := domain.Run{ID: "reach-run", Status: "queued", QueueEnteredAt: offlineA.Add(-20 * time.Minute),
		ExecutionContext: domain.TelemetryContext{ProjectID: f.ec.ProjectID, ResponsibleUserID: 1, ExecutionPool: domain.ExecutionPoolProjectAuto},
		WorkflowSnapshot: domain.WorkflowDefinition{SandboxSnapshot: &domain.RunnerSandboxSpec{Profile: msb}}}

	gotSince := runnerOfflineSince(ar)
	if diff := gotSince.Sub(offlineA).Abs(); diff > 2*time.Second {
		t.Fatalf("runnerOfflineSince %v far from offlineA %v (ar updated=%v lastSeen=%v)", gotSince, offlineA, ar.UpdatedAt, ar.LastSeenAt)
	}
	graceStart := gotSince // >= QueueEnteredAt
	// Exactly 2m inside grace, +1ms fails.
	if msg := f.e.checkAutoRunReachable(run, graceStart.Add(2*time.Minute)); msg != "" {
		t.Fatalf("exactly 2m must still be within grace: %s", msg)
	}
	if msg := f.e.checkAutoRunReachable(run, graceStart.Add(2*time.Minute+time.Millisecond)); msg == "" {
		t.Fatal("over 2m must return failure reason")
	}

	// Scenario 2: B online but unready (with heartbeats) must NOT block/reset/extend the timer.
	setRunnerMSBReadiness(t, f.s, b.ID, "unready")
	if err := f.s.DB.Table("runners").Where("id = ?", b.ID).Updates(map[string]any{"status": domain.RunnerStatusOnline, "last_seen_at": time.Now().UTC(), "updated_at": time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	if msg := f.e.checkAutoRunReachable(run, graceStart.Add(2*time.Minute)); msg != "" {
		t.Fatalf("B online unready must not break grace at 2m: %s", msg)
	}
	if msg := f.e.checkAutoRunReachable(run, graceStart.Add(2*time.Minute+time.Millisecond)); msg == "" {
		t.Fatal("B online unready must not prevent failing after 2m")
	}

	// Within grace B recovers effective readiness -> reachable "" even while still full of capacity waits.
	setRunnerMSBReadiness(t, f.s, b.ID, "ready")
	if msg := f.e.checkAutoRunReachable(run, graceStart.Add(3*time.Minute)); msg != "" {
		t.Fatalf("other candidate B recovered effective ready must make run reachable regardless of grace: %s", msg)
	}
}

func TestMicrosandboxAutoRunReachableAllOnlineUnreadyFailsImmediatelyAndDequeueSkipsUnready(t *testing.T) {
	f := newAutoAssignFixture(t)
	msb := putMicrosandboxAsset(t, f.s, "msb-aa-q-box", f.ec.ProjectID, false, "JDK 21")
	wf, _ := f.s.Workflow(f.wf.ID)
	wf.AutoSelectSandbox = false
	wf.SandboxProfileID = msb.ID
	f.putWorkflow(wf)

	mkShared := func(id string) domain.Runner {
		r := domain.Runner{ID: id, Name: id, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0",
			Status: domain.RunnerStatusOnline, OwnerUserID: 1,
			Runtimes: []domain.RunnerRuntime{{Provider: "terminal", Status: domain.RuntimeStatusOnline}, {Provider: "codex", Status: domain.RuntimeStatusOnline, AuthMode: domain.RuntimeAuthLocal}}}
		if err := f.s.RegisterRunner(r, false); err != nil {
			t.Fatal(err)
		}
		if err := f.s.SetRunnerSharedProjects(id, 1, []string{f.ec.ProjectID}); err != nil {
			t.Fatal(err)
		}
		if err := f.s.SetRunnerRunLimit(id, 1); err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := mkShared("msb-q-a")
	b := mkShared("msb-q-b")
	setRunnerMSBReadiness(t, f.s, a.ID, "ready")
	setRunnerMSBReadiness(t, f.s, b.ID, "ready")
	// Occupy both so first submit queues on project-auto.
	for i, id := range []string{a.ID, b.ID} {
		run := domain.Run{ID: []string{"msb-q-occ-a", "msb-q-occ-b"}[i], Status: "running", AdmissionState: "held",
			ExecutionContext: domain.TelemetryContext{ProjectID: f.ec.ProjectID, ResponsibleUserID: 1, ExecutionRunnerID: id}, CreatedAt: time.Now().UTC()}
		if err := f.s.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
	ec := f.ec
	r1, err := f.e.StartWithRepositoriesContext(wf.ID, "q1", nil, ec)
	if err != nil || r1.Status != "queued" {
		t.Fatalf("expected first MSB auto run queued when all ready full: status=%q err=%v", r1.Status, err)
	}
	hasQueueEvent := false
	for _, ev := range r1.Events {
		if ev.Type == "run.queued" {
			hasQueueEvent = true
		}
	}
	if !hasQueueEvent {
		t.Fatalf("expected run.queued reason event on first queued run: %+v", r1.Events)
	}

	// Release A's slot while A becomes unready -> unready A release must NOT trigger assignment to A or failure (B still ready full).
	setRunnerMSBReadiness(t, f.s, a.ID, "unready")
	occA, _ := f.s.RunState("msb-q-occ-a")
	occA.Status = "succeeded"
	if err := f.s.PutRun(occA); err != nil {
		t.Fatal(err)
	}
	f.e.promoteQueuedRuns()
	r1After, _ := f.s.RunState(r1.ID)
	if r1After.Status != "queued" || r1After.ExecutionContext.ExecutionRunnerID != "" {
		t.Fatalf("unready A slot release must neither assign to A nor fail run: status=%s runner=%q", r1After.Status, r1After.ExecutionContext.ExecutionRunnerID)
	}

	// AC-20: all candidates online but unready -> next promotion pass fails run immediately (no 2m wait).
	setRunnerMSBReadiness(t, f.s, b.ID, "unready")
	f.e.promoteQueuedRuns()
	r1Failed, _ := f.s.RunState(r1.ID)
	if r1Failed.Status != "failed" || r1Failed.AdmissionState != "unstarted" {
		t.Fatalf("AC-20 all-online unready must fail immediately on schedule check: status=%s admission=%s", r1Failed.Status, r1Failed.AdmissionState)
	}
	if r1Failed.WorkflowSnapshot.SandboxSnapshot == nil || r1Failed.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatal("AC-20 failure must not change frozen sandbox snapshot driver")
	}
	hasFailedEvent := slices.ContainsFunc(r1Failed.Events, func(ev domain.RunEvent) bool { return ev.Type == domain.RunEventFailed })
	if !hasFailedEvent {
		t.Fatalf("expected RunEventFailed reason event, got %+v", r1Failed.Events)
	}
}

func TestMicrosandboxAutoRunOfflineGraceIntegrationInDB(t *testing.T) {
	f := newAutoAssignFixture(t)
	msb := putMicrosandboxAsset(t, f.s, "msb-grace-db-box", f.ec.ProjectID, false, "JDK 21")
	wf, _ := f.s.Workflow(f.wf.ID)
	wf.AutoSelectSandbox = false
	wf.SandboxProfileID = msb.ID
	f.putWorkflow(wf)

	poolRunner := domain.Runner{ID: "msb-grace-pool-a", Name: "pool", OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0",
		Status: domain.RunnerStatusOnline, Labels: []string{"auto-pool"}}
	if err := f.s.RegisterRunner(poolRunner, false); err != nil {
		t.Fatal(err)
	}
	setRunnerMSBReadiness(t, f.s, poolRunner.ID, "ready")
	// Pool runner on platform bucket: limit 1 occupied by a platform run -> autoAssign elastic queue.
	f.s.SetPlatformRunnerRunLimit(1, 1)
	if err := f.s.PutRun(domain.Run{ID: "msb-grace-occ", Status: "running", AdmissionState: "held",
		ExecutionContext: domain.TelemetryContext{ProjectID: f.ec.ProjectID, ResponsibleUserID: 1, ExecutionPool: domain.ExecutionModeCloud, ExecutionRunnerID: poolRunner.ID}, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	run, err := f.e.StartWithRepositoriesContext(wf.ID, "grace", nil, f.ec)
	if err != nil || run.Status != "queued" {
		t.Fatalf("expected queued run: status=%q err=%v", run.Status, err)
	}
	// Move offline timestamp after QueueEnteredAt to t0 = now-30s (still inside grace).
	t0 := time.Now().UTC().Add(-30 * time.Second)
	f.s.DB.Table("runs").Where("id = ?", run.ID).Update("queue_entered_at", t0.Add(-10*time.Minute))
	f.s.DB.Table("runners").Where("id = ?", poolRunner.ID).Updates(map[string]any{"status": domain.RunnerStatusOffline, "last_seen_at": t0, "updated_at": t0})
	// Re-read queued run so QueueEnteredAt is preserved from DB (set before offline).
	_, err = f.s.PromoteQueuedRunsWithAuto(f.e.autoAssignEvaluator())
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := f.s.RunState(run.ID)
	if stored.Status != "queued" {
		t.Fatalf("within 2m offline grace run must stay queued, got %s", stored.Status)
	}
	// Now push offline timestamp past 2m -> scheduler check marks failed/unstarted.
	past := time.Now().UTC().Add(-2*time.Minute - 5*time.Second)
	f.s.DB.Table("runners").Where("id = ?", poolRunner.ID).Updates(map[string]any{"last_seen_at": past, "updated_at": past})
	if _, err := f.s.PromoteQueuedRunsWithAuto(f.e.autoAssignEvaluator()); err != nil {
		t.Fatal(err)
	}
	stored, _ = f.s.RunState(run.ID)
	if stored.Status != "failed" || stored.AdmissionState != "unstarted" {
		t.Fatalf("over 2m offline grace must fail run to failed/unstarted, got %s/%s", stored.Status, stored.AdmissionState)
	}
	if stored.WorkflowSnapshot.SandboxSnapshot == nil || stored.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatal("timeout failure changed frozen sandbox snapshot")
	}
	if !slices.ContainsFunc(stored.Events, func(ev domain.RunEvent) bool { return ev.Type == domain.RunEventFailed }) {
		t.Fatal("missing failure reason event")
	}
}

func TestMicrosandboxAutoAssignReconnectStaleEpochNotAdmitted(t *testing.T) {
	f := newAutoAssignFixture(t)
	msb := putMicrosandboxAsset(t, f.s, "msb-stale-epoch-box", f.ec.ProjectID, false, "JDK 21")
	r := domain.Runner{ID: "msb-stale-pool", Name: "stale", OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0", Status: domain.RunnerStatusOnline, Labels: []string{"auto-pool"}}
	if err := f.s.RegisterRunner(r, false); err != nil {
		t.Fatal(err)
	}
	setRunnerMSBReadiness(t, f.s, r.ID, "ready")
	// Simulate reconnect: new online_seq without a new current-epoch report.
	if err := f.s.RegisterRunner(domain.Runner{ID: r.ID, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0", Status: domain.RunnerStatusOnline, Labels: []string{"auto-pool"}}, true); err != nil {
		t.Fatal(err)
	}
	got, _ := f.s.Runner(r.ID)
	if domain.MicrosandboxEffectiveReady(got, &got.Microsandbox.MicrosandboxStatus) {
		t.Fatal("precondition: reconnected runner with old report must not be effective ready")
	}
	planRun := domain.Run{ID: "stale-plan-run", WorkflowSnapshot: domain.WorkflowDefinition{SandboxSnapshot: &domain.RunnerSandboxSpec{Profile: msb}}, ExecutionContext: domain.TelemetryContext{ProjectID: f.ec.ProjectID, ResponsibleUserID: 1, ExecutionPool: domain.ExecutionPoolProjectAuto}}
	_, ok := f.e.autoAssignPlan(planRun, repo.PlatformAdmissionBucketKey, nil)
	if ok {
		t.Fatal("autoAssignPlan must not bind reconnected MSB run to runner without current-epoch report")
	}
}

func TestMicrosandboxElasticCancelVsPromoteConcurrency(t *testing.T) {
	f := newAutoAssignFixture(t)
	msb := putMicrosandboxAsset(t, f.s, "msb-elastic-cancel-box", f.ec.ProjectID, false, "JDK 21")
	for i := 0; i < 8; i++ {
		run := domain.Run{ID: fmt.Sprintf("msb-el-cancel-%d", i), Status: "running",
			ExecutionContext: domain.TelemetryContext{ProjectID: f.ec.ProjectID, ResponsibleUserID: 1, ExecutionPool: domain.ExecutionPoolProjectAuto},
			WorkflowSnapshot: domain.WorkflowDefinition{SandboxSnapshot: &domain.RunnerSandboxSpec{Profile: msb}}}
		if err := f.s.EnqueueProjectAutoRun(run); err != nil {
			t.Fatal(err)
		}
		eval := &repo.AutoAssignEvaluator{
			EvaluateAutoRun: func(r domain.Run, target string, _ *domain.Runner) (repo.AutoAssignPlan, bool) {
				return repo.AutoAssignPlan{ExecutionContext: r.ExecutionContext}, false
			},
		}
		// Use permissive plan callback for platform bucket to race promotion with cancel.
		eval.EvaluateAutoRun = func(r domain.Run, target string, _ *domain.Runner) (repo.AutoAssignPlan, bool) {
			if target != repo.PlatformAdmissionBucketKey {
				return repo.AutoAssignPlan{}, false
			}
			ec := r.ExecutionContext
			ec.ExecutionRunnerID = ""
			ec.ExecutionPool = domain.ExecutionPoolProjectAuto
			ec.ExecutionMode = domain.ExecutionModeCloud
			return repo.AutoAssignPlan{ExecutionContext: ec, EventMessage: "test"}, true
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _ = f.e.Cancel(run.ID) }()
		go func() { defer wg.Done(); _, _ = f.s.PromoteQueuedRunsWithAuto(eval) }()
		wg.Wait()
		got, _ := f.s.RunState(run.ID)
		if got.Status == "cancelled" && got.AdmissionState != "unstarted" {
			t.Fatalf("cancelled run admission_state=%s", got.AdmissionState)
		}
		// Now ensure runner doesn't stay online holding it: set target platform limit to 0 then re-promote after cancellation.
		if got.Status != "cancelled" {
			if err := f.e.Cancel(run.ID); err != nil {
				t.Fatal(err)
			}
		}
		_, err := f.s.PromoteQueuedRunsWithAuto(eval)
		if err != nil {
			t.Fatal(err)
		}
		final, _ := f.s.RunState(run.ID)
		if final.Status != "cancelled" {
			t.Fatalf("cancelled elastic run later promoted: status=%s", final.Status)
		}
	}
}

func TestMicrosandboxAutoAssignPoolNodesNotCollapsedBeforeReadiness(t *testing.T) {
	f := newAutoAssignFixture(t)
	msb := putMicrosandboxAsset(t, f.s, "msb-pool-collapse-box", f.ec.ProjectID, false, "JDK 21")
	wf, _ := f.s.Workflow(f.wf.ID)
	wf.AutoSelectSandbox = false
	wf.SandboxProfileID = msb.ID
	f.putWorkflow(wf)

	p1 := domain.Runner{ID: "msb-collapse-p1", Name: "p1", OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0", Status: domain.RunnerStatusOnline, Labels: []string{"auto-pool"}}
	p2 := domain.Runner{ID: "msb-collapse-p2", Name: "p2", OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0", Status: domain.RunnerStatusOnline, Labels: []string{"auto-pool"}}
	for _, r := range []domain.Runner{p1, p2} {
		if err := f.s.RegisterRunner(r, false); err != nil {
			t.Fatal(err)
		}
	}
	setRunnerMSBReadiness(t, f.s, p1.ID, "unready")
	setRunnerMSBReadiness(t, f.s, p2.ID, "ready")
	f.s.SetPlatformRunnerRunLimit(5, 1)

	// Run 30 times: random platform dedup before readiness must never cause false rejection or bind to unready p1.
	for i := 0; i < 30; i++ {
		run, err := f.e.StartWithRepositoriesContext(wf.ID, "pool auto", nil, f.ec)
		if err != nil {
			t.Fatalf("iteration %d falsely rejected when pool node p2 is MSB-ready: %v", i, err)
		}
		if run.ExecutionContext.ExecutionRunnerID != p2.ID {
			t.Fatalf("iteration %d expected ready pool node p2, got runner=%q status=%s", i, run.ExecutionContext.ExecutionRunnerID, run.Status)
		}
		if err := f.s.PutRun(func() domain.Run { r, _ := f.s.RunState(run.ID); r.Status = "succeeded"; return r }()); err != nil {
			t.Fatal(err)
		}
	}

	// When p2 (only ready pool node) is full (platform bucket full at limit 1), first submit must QUEUE rather than reject.
	f.s.SetPlatformRunnerRunLimit(1, 1)
	if err := f.s.PutRun(domain.Run{ID: "msb-collapse-plat-occ", Status: "running", AdmissionState: "held",
		ExecutionContext: domain.TelemetryContext{ProjectID: f.ec.ProjectID, ResponsibleUserID: 1, ExecutionPool: domain.ExecutionModeCloud, ExecutionRunnerID: p2.ID}, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	queuedRun, err := f.e.StartWithRepositoriesContext(wf.ID, "pool full", nil, f.ec)
	if err != nil || queuedRun.Status != "queued" {
		t.Fatalf("AC-18 platform bucket full with ready p2 should queue: status=%s err=%v", queuedRun.Status, err)
	}
}
