package engine

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
)

// reportingMicrosandboxRunner marks a runner as fully Microsandbox-capable:
// admission reads the structured readiness report and the runner version, not
// the legacy boolean bit.
func reportingMicrosandboxRunner(runner domain.Runner) domain.Runner {
	runner.RunnerVersion = domain.RunnerVersionMicrosandbox
	runner.MicrosandboxReadiness = readyMicrosandboxReport(time.Now().UTC())
	runner.MicrosandboxAvailable = true
	return runner
}

// brokenMicrosandboxRunner revokes capability the way a real runner does: its
// latest completed readiness round fails.
func brokenMicrosandboxRunner(runner domain.Runner) domain.Runner {
	runner.MicrosandboxReadiness = readyMicrosandboxReport(time.Now().UTC())
	runner.MicrosandboxReadiness.Checks[4] = domain.MicrosandboxCheck{Key: domain.MicrosandboxCheckDocker, Status: domain.MicrosandboxCheckFailed, Reason: "Docker 构建环境不可用"}
	runner.MicrosandboxAvailable = false
	return runner
}

func TestAutomaticSOPSandboxFiltersMicrosandboxBeforeAgentSelection(t *testing.T) {
	e, store := retryEngine(t)
	micro := domain.SandboxProfile{ID: "micro-candidate", Name: "Micro", ProjectID: "platform", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	if err := store.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		runner     domain.Runner
		compatible bool
	}{
		{name: "online capable", runner: reportingMicrosandboxRunner(domain.Runner{Status: "online", OS: "linux"}), compatible: true},
		{name: "online unreported", runner: domain.Runner{Status: "online", OS: "linux"}, compatible: false},
		{name: "offline", runner: domain.Runner{Status: "offline", OS: "linux", MicrosandboxAvailable: true}, compatible: false},
		{name: "non Linux", runner: domain.Runner{Status: "online", OS: "darwin", MicrosandboxAvailable: true}, compatible: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := tc.runner
			runner.ID = "micro-selector-runner"
			if err := store.PutRunner(runner); err != nil {
				t.Fatal(err)
			}
			e.SelectSOPSandbox = func(_ context.Context, selection SOPSandboxSelection) string {
				offered := slices.ContainsFunc(selection.Candidates, func(candidate SOPSandboxCandidate) bool { return candidate.ID == micro.ID })
				if offered != tc.compatible {
					t.Fatalf("Microsandbox offered=%v, want %v: %+v", offered, tc.compatible, selection.Candidates)
				}
				return micro.ID
			}
			ec := domain.TelemetryContext{ProjectID: "platform", ExecutionRunnerID: runner.ID, ExecutionPinned: true}
			selected, _, err := e.selectSOPSandbox(context.Background(), domain.WorkflowDefinition{ProjectID: "platform", AutoSelectSandbox: true}, &ec, nil, "", "", false)
			if err != nil {
				t.Fatal(err)
			}
			want := repo.DefaultSandboxProfileID
			if tc.compatible {
				want = micro.ID
			}
			if selected.ID != want {
				t.Fatalf("selected %q, want %q", selected.ID, want)
			}
		})
	}
}

func TestCloudPoolRebindUsesMicrosandboxCompatibility(t *testing.T) {
	e, store := retryEngine(t)
	const label = "pool=micro-rebind"
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: label, Projects: []string{"platform"}, Required: true})
	runner := reportingMicrosandboxRunner(domain.Runner{ID: "micro-rebind-runner", Status: "online", OS: "linux", Labels: []string{label}})
	if err := store.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	profile := domain.SandboxProfile{ID: "rebind-micro", Name: "Rebind Micro", ProjectID: "platform", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	run := domain.Run{
		ID: "micro-rebind-run", Status: "running", Nodes: map[string]*domain.NodeRun{},
		WorkflowSnapshot: domain.WorkflowDefinition{ProjectID: "platform", AutoSelectSandbox: true, SandboxSnapshot: domain.RunnerSandbox(profile)},
		ExecutionContext: domain.TelemetryContext{ProjectID: "platform", ExecutionPool: domain.ExecutionModeCloud, ExecutionMode: domain.ExecutionModeCloud},
	}
	if err := store.PutRun(run); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	bound, err := e.bindPoolRunner(ctx, run, "work")
	if err != nil || bound.ExecutionContext.ExecutionRunnerID != runner.ID {
		t.Fatalf("Microsandbox pool rebind = %+v, err=%v", bound.ExecutionContext, err)
	}
}

func TestAutomaticSOPSandboxPoolRequiresOneCompatibleMicrosandboxRunner(t *testing.T) {
	e, store := retryEngine(t)
	const label = "pool=micro"
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: label, Projects: []string{"platform"}, Required: true})
	micro := domain.SandboxProfile{ID: "pool-micro", Name: "Pool Micro", ProjectID: "platform", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	if err := store.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	compatible := reportingMicrosandboxRunner(domain.Runner{ID: "pool-micro-compatible", Status: "online", OS: "linux", Labels: []string{label}})
	incompatible := domain.Runner{ID: "pool-micro-incompatible", Status: "online", OS: "linux", RunnerVersion: domain.RunnerVersionGitSSH, Labels: []string{label}}
	for _, runner := range []domain.Runner{incompatible, compatible} {
		if err := store.PutRunner(runner); err != nil {
			t.Fatal(err)
		}
	}
	ec := domain.TelemetryContext{ProjectID: "platform", ExecutionPool: domain.ExecutionModeCloud}
	e.SelectSOPSandbox = func(_ context.Context, selection SOPSandboxSelection) string {
		if !slices.ContainsFunc(selection.Candidates, func(candidate SOPSandboxCandidate) bool { return candidate.ID == micro.ID }) {
			t.Fatalf("compatible target pool hid Microsandbox: %+v", selection.Candidates)
		}
		return micro.ID
	}
	selected, _, err := e.selectSOPSandbox(context.Background(), domain.WorkflowDefinition{ProjectID: "platform", AutoSelectSandbox: true}, &ec, nil, "", "", false)
	if err != nil || selected.ID != micro.ID || ec.ExecutionRunnerID != compatible.ID {
		t.Fatalf("pool selection = %q on %q, err=%v", selected.ID, ec.ExecutionRunnerID, err)
	}

	compatible.Status = "offline"
	if err := store.PutRunner(compatible); err != nil {
		t.Fatal(err)
	}
	ec.ExecutionRunnerID = ""
	e.SelectSOPSandbox = func(_ context.Context, selection SOPSandboxSelection) string {
		if slices.ContainsFunc(selection.Candidates, func(candidate SOPSandboxCandidate) bool { return candidate.ID == micro.ID }) {
			t.Fatalf("offline target pool offered Microsandbox: %+v", selection.Candidates)
		}
		return micro.ID
	}
	selected, _, err = e.selectSOPSandbox(context.Background(), domain.WorkflowDefinition{ProjectID: "platform", AutoSelectSandbox: true}, &ec, nil, "", "", false)
	if err != nil || selected.ID != repo.DefaultSandboxProfileID {
		t.Fatalf("offline pool fallback = %q, err=%v", selected.ID, err)
	}
}

func TestRepositoryMicrosandboxPreferenceFallsBackOnlyForCompatibility(t *testing.T) {
	e, store := retryEngine(t)
	micro := domain.SandboxProfile{ID: "preferred-micro", Name: "Preferred Micro", ProjectID: "platform", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	if err := store.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	repository := domain.Repository{ID: "repo-preferred-micro", Name: "Repository", ProjectID: "platform", PreferredSandboxID: micro.ID}
	if err := store.PutRepository(repository); err != nil {
		t.Fatal(err)
	}
	repositories := []domain.RepositoryContext{{RepositoryID: repository.ID}}
	wf := domain.WorkflowDefinition{ProjectID: "platform", AutoSelectSandbox: true}
	ec := domain.TelemetryContext{ProjectID: "platform"}

	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string {
		t.Fatal("compatible repository preference must bypass Agent selection")
		return ""
	}
	selected, source, err := e.selectSOPSandboxForTargets(context.Background(), wf, ec, repositories, "", "", func(domain.SandboxProfile) bool { return true }, nil, false)
	if err != nil || selected.ID != micro.ID || !strings.Contains(source, "仓库首选") || !strings.Contains(source, domain.SandboxDriverMicrosandbox) {
		t.Fatalf("compatible preference = %q, %q, %v", selected.ID, source, err)
	}

	e.SelectSOPSandbox = func(_ context.Context, selection SOPSandboxSelection) string {
		if slices.ContainsFunc(selection.Candidates, func(candidate SOPSandboxCandidate) bool { return candidate.ID == micro.ID }) {
			t.Fatalf("incompatible preference entered Agent candidates: %+v", selection.Candidates)
		}
		return ""
	}
	supportedWithoutMicro := func(profile domain.SandboxProfile) bool { return profile.Driver != domain.SandboxDriverMicrosandbox }
	selected, source, err = e.selectSOPSandboxForTargets(context.Background(), wf, ec, repositories, "", "", supportedWithoutMicro, nil, false)
	if err != nil || selected.ID != repo.DefaultSandboxProfileID || !strings.Contains(source, "不兼容当前执行机器，已回退") {
		t.Fatalf("compatibility fallback = %q, %q, %v", selected.ID, source, err)
	}
	if saved, _ := store.Repository(repository.ID); saved.PreferredSandboxID != micro.ID {
		t.Fatalf("fallback rewrote repository preference: %+v", saved)
	}

	repository.PreferredSandboxID = "deleted-micro"
	if err := store.PutRepository(repository); err != nil {
		t.Fatal(err)
	}
	if _, source, err := e.selectSOPSandboxForTargets(context.Background(), wf, ec, repositories, "", "", func(domain.SandboxProfile) bool { return true }, nil, false); err == nil || strings.Contains(source, "已回退") {
		t.Fatalf("deleted preference must retain reference error semantics: source=%q err=%v", source, err)
	}
}

func TestSOPSelectionRechecksLiveMicrosandboxRunnerCapability(t *testing.T) {
	e, store := retryEngine(t)
	micro := domain.SandboxProfile{ID: "live-recheck-micro", Name: "Live Recheck Micro", ProjectID: "platform", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	if err := store.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	runner := reportingMicrosandboxRunner(domain.Runner{ID: "live-recheck-runner", Status: "online", OS: "linux"})
	if err := store.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string {
		if err := store.PutRunner(brokenMicrosandboxRunner(runner)); err != nil {
			t.Fatal(err)
		}
		return micro.ID
	}
	ec := domain.TelemetryContext{ProjectID: "platform", ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	selected, _, err := e.selectSOPSandbox(context.Background(), domain.WorkflowDefinition{ProjectID: "platform", AutoSelectSandbox: true}, &ec, nil, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if selected.ID != repo.DefaultSandboxProfileID {
		t.Fatalf("selection used a capability revoked during Agent selection: %+v", selected)
	}
}

func TestSOPPreflightUsesMicrosandboxRunnerCapability(t *testing.T) {
	e, store := retryEngine(t)
	micro := domain.SandboxProfile{ID: "preflight-micro", Name: "Preflight Micro", ProjectID: "platform", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	if err := store.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	wf := domain.WorkflowDefinition{ID: "preflight-micro-wf", Name: "Preflight Micro", ProjectID: "platform", SandboxProfileID: micro.ID, Nodes: []domain.WorkflowNode{{ID: "gate", Type: "approval"}}}
	if err := store.PutWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	runner := reportingMicrosandboxRunner(domain.Runner{ID: "preflight-micro-runner", Name: "KVM", Status: "online", OS: "linux"})
	if err := store.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	ec := domain.TelemetryContext{ProjectID: "platform", ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	if _, err := e.PreflightSOPRun(t.Context(), wf.ID, nil, ec); err != nil {
		t.Fatalf("compatible Microsandbox runner was rejected: %v", err)
	}
	if err := store.PutRunner(brokenMicrosandboxRunner(runner)); err != nil {
		t.Fatal(err)
	}
	// A pinned Microsandbox machine that lost readiness is preflight output
	// (HTTP 200 with a blocker + per-machine issue), not a preflight error.
	out, err := e.PreflightSOPRun(t.Context(), wf.ID, nil, ec)
	if err != nil {
		t.Fatalf("incompatible Microsandbox runner must be a blocker, not an error: %v", err)
	}
	if out.Blocker == "" || !strings.Contains(out.Blocker, "无法运行 Microsandbox") {
		t.Fatalf("incompatible Microsandbox runner blocker = %q", out.Blocker)
	}
	if len(out.Issues) == 0 || out.Issues[0].MachineID != runner.ID {
		t.Fatalf("incompatible Microsandbox runner issues = %+v", out.Issues)
	}
}

func TestScheduledMicrosandboxOverrideFreezesRunSnapshot(t *testing.T) {
	e, store := retryEngine(t)
	e.ConfigureExecution("api-only", "test", time.Minute, false)
	micro := domain.SandboxProfile{
		ID: "scheduled-micro", Name: "Scheduled Micro", ProjectID: "platform", Driver: domain.SandboxDriverMicrosandbox,
		Environment: map[string]string{"VERSION": "one", "SECRET": "not-for-selector"},
		Dockerfile:  &domain.SandboxDockerfile{Content: "FROM alpine:3.20", Files: map[string]string{"version.txt": "one"}},
	}
	if err := store.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	job := domain.ScheduleJob{ID: "scheduled-micro-job", ProjectID: "platform", WorkflowID: "scheduled-micro-wf", SandboxProfileID: micro.ID}
	if err := store.PutScheduleJob(job); err != nil {
		t.Fatal(err)
	}
	wf := domain.WorkflowDefinition{ID: job.WorkflowID, Name: "Scheduled Micro", ProjectID: "platform", AutoSelectSandbox: true, Nodes: []domain.WorkflowNode{{ID: "gate", Type: "approval"}}}
	if err := store.PutWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string {
		t.Fatal("an explicit schedule override must skip Agent selection")
		return ""
	}
	first, err := e.StartWithRepositoriesContext(wf.ID, "first", nil, domain.TelemetryContext{ProjectID: "platform", ScheduleJobID: job.ID, ScheduleSandboxProfileID: micro.ID})
	if err != nil {
		t.Fatal(err)
	}
	if first.WorkflowSnapshot.SandboxProfileID != micro.ID || first.WorkflowSnapshot.SandboxSnapshot == nil ||
		first.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox ||
		first.WorkflowSnapshot.SandboxSnapshot.Dockerfile.Files["version.txt"] != "one" {
		t.Fatalf("scheduled snapshot = %+v", first.WorkflowSnapshot)
	}

	micro.Environment["VERSION"] = "two"
	micro.Dockerfile.Content = "FROM alpine:3.21"
	micro.Dockerfile.Files["version.txt"] = "two"
	if err := store.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	second, err := e.StartWithRepositoriesContext(wf.ID, "second", nil, domain.TelemetryContext{ProjectID: "platform", ScheduleJobID: job.ID, ScheduleSandboxProfileID: micro.ID})
	if err != nil {
		t.Fatal(err)
	}
	frozen, _ := store.RunState(first.ID)
	if frozen.WorkflowSnapshot.SandboxSnapshot.Profile.Environment["VERSION"] != "one" ||
		frozen.WorkflowSnapshot.SandboxSnapshot.Dockerfile.Content != "FROM alpine:3.20" ||
		frozen.WorkflowSnapshot.SandboxSnapshot.Dockerfile.Files["version.txt"] != "one" {
		t.Fatalf("source update polluted historical snapshot: %+v", frozen.WorkflowSnapshot.SandboxSnapshot)
	}
	if second.WorkflowSnapshot.SandboxSnapshot.Profile.Environment["VERSION"] != "two" ||
		second.WorkflowSnapshot.SandboxSnapshot.Dockerfile.Files["version.txt"] != "two" {
		t.Fatalf("new run did not read the new source version: %+v", second.WorkflowSnapshot.SandboxSnapshot)
	}
}

func TestCandidateMicrosandboxCompatibilityUsesLatestRunnerReport(t *testing.T) {
	e, store := retryEngine(t)
	runner := reportingMicrosandboxRunner(domain.Runner{ID: "candidate-live-runner", Status: "online", OS: "linux"})
	if err := store.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	candidate := autoAssignCandidate{runner: runner}
	if err := store.PutRunner(brokenMicrosandboxRunner(runner)); err != nil {
		t.Fatal(err)
	}
	if e.candidateSupportsSandbox(candidate, domain.SandboxDriverMicrosandbox) {
		t.Fatal("auto assignment reused a stale Microsandbox capability report")
	}
	if err := store.PutRunner(reportingMicrosandboxRunner(runner)); err != nil {
		t.Fatal(err)
	}
	if !e.candidateSupportsSandbox(candidate, domain.SandboxDriverMicrosandbox) {
		t.Fatal("auto assignment did not observe the restored capability report")
	}
}

func TestCandidateSupportsMicrosandboxOnlyOnCompatibleTargets(t *testing.T) {
	e, store := retryEngine(t)
	for _, tc := range []struct {
		name   string
		runner domain.Runner
		want   bool
	}{
		{name: "online Linux capable", runner: reportingMicrosandboxRunner(domain.Runner{ID: "runner", Status: "online", OS: "linux"}), want: true},
		{name: "online Linux unreported", runner: domain.Runner{ID: "runner", Status: "online", OS: "linux"}, want: false},
		{name: "online Linux false", runner: brokenMicrosandboxRunner(domain.Runner{ID: "runner", Status: "online", OS: "linux"}), want: false},
		{name: "offline", runner: reportingMicrosandboxRunner(domain.Runner{ID: "runner", Status: "offline", OS: "linux"}), want: false},
		{name: "non Linux", runner: reportingMicrosandboxRunner(domain.Runner{ID: "runner", Status: "online", OS: "darwin"}), want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := store.PutRunner(tc.runner); err != nil {
				t.Fatal(err)
			}
			if got := e.candidateSupportsSandbox(autoAssignCandidate{runner: tc.runner}, domain.SandboxDriverMicrosandbox); got != tc.want {
				t.Fatalf("candidateSupportsSandbox() = %v, want %v", got, tc.want)
			}
		})
	}

	oldProbe := microsandboxPlatformAvailable
	t.Cleanup(func() { microsandboxPlatformAvailable = oldProbe })
	microsandboxPlatformAvailable = func() bool { return true }
	e.executeRuns = true
	if !e.candidateSupportsSandbox(autoAssignCandidate{}, domain.SandboxDriverMicrosandbox) {
		t.Fatal("enabled local execution with a successful probe should support Microsandbox")
	}
	microsandboxPlatformAvailable = func() bool { return false }
	if e.candidateSupportsSandbox(autoAssignCandidate{}, domain.SandboxDriverMicrosandbox) {
		t.Fatal("a failed local probe must conservatively reject Microsandbox")
	}
	microsandboxPlatformAvailable = func() bool { return true }
	e.executeRuns = false
	if e.candidateSupportsSandbox(autoAssignCandidate{}, domain.SandboxDriverMicrosandbox) {
		t.Fatal("disabled local execution must reject Microsandbox")
	}
}
