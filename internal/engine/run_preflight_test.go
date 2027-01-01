package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/locale"
	"agentflow/internal/repo"
)

func TestSOPPreflightChecksSelectedRunnerBeforeStarting(t *testing.T) {
	store, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	workflow := domain.WorkflowDefinition{
		ID: "runner-preflight", Name: "Runner preflight", ProjectID: "platform", SandboxProfileID: repo.TestNativeSandboxID,
		Nodes: []domain.WorkflowNode{{ID: "gate", Name: "Confirm", Type: "approval"}},
	}
	if err := store.PutWorkflow(workflow); err != nil {
		t.Fatal(err)
	}
	e := New(store, nil)
	runner := domain.Runner{ID: "preflight-runner", Name: "Build machine", Status: domain.RunnerStatusOffline, OS: "linux", RunnerVersion: domain.RunnerVersionGitSSH}
	project, ok := store.Project(workflow.ProjectID)
	if !ok || project.OwnerID == 0 {
		t.Fatal("test project has no owner")
	}
	execution := domain.TelemetryContext{ProjectID: project.ID, ResponsibleUserID: project.OwnerID, ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	repositories := []domain.RepositoryContext{{
		RepositoryID: "preflight-code", Name: "Private code", Provider: domain.RepositoryProviderSSH, CloneURL: "git@git.example.test:repos/code.git",
	}}
	for _, tc := range []struct {
		status         string
		supportsNative bool
		blocker        string
	}{
		{domain.RunnerStatusOffline, false, "当前离线"},
		{domain.RunnerStatusOnline, false, "不支持沙箱"},
		{domain.RunnerStatusOnline, true, ""},
	} {
		runner.Status, runner.NativeSandboxAvailable = tc.status, tc.supportsNative
		if err := store.PutRunner(runner); err != nil {
			t.Fatal(err)
		}
		check, err := e.PreflightSOPRun(t.Context(), workflow.ID, repositories, execution)
		if tc.blocker != "" {
			if err == nil || !strings.Contains(err.Error(), tc.blocker) {
				t.Fatalf("runner status %s, native=%v: got %v, want %q", tc.status, tc.supportsNative, err, tc.blocker)
			}
			continue
		}
		if err != nil || check.Target != "runner" || check.Machine != runner.Name {
			t.Fatalf("ready runner check = %+v, err=%v", check, err)
		}
		if len(check.Warnings) != 1 || !strings.Contains(check.Warnings[0], "SSH 密钥") {
			t.Fatalf("expected an SSH credential warning, got %v", check.Warnings)
		}
	}
	if err := store.SaveGitSSHKey(project.OwnerID, "", "git.example.test", "Fixture key", "key-material-for-test"); err != nil {
		t.Fatal(err)
	}
	check, err := e.PreflightSOPRun(t.Context(), workflow.ID, repositories, execution)
	if err != nil || len(check.Warnings) != 0 {
		t.Fatalf("ready runner with a matching key = %+v, err=%v", check, err)
	}
	if len(store.Runs()) != 0 {
		t.Fatal("preflight created a run")
	}
}

func TestSOPPreflightUnconditionalRepositorySteps(t *testing.T) {
	wf := domain.WorkflowDefinition{
		Nodes: []domain.WorkflowNode{
			{ID: "route", DefaultTarget: "fallback"}, {ID: "optional"}, {ID: "fallback"},
			{ID: "always"}, {ID: "join-all"}, {ID: "join-any", JoinRule: "none_failed_min_one_success"},
		},
		Edges: []domain.WorkflowEdge{
			{Source: "route", Target: "optional", Condition: &domain.WorkflowCondition{Type: "route"}},
			{Source: "route", Target: "fallback"},
			{Source: "route", Target: "always"},
			{Source: "always", Target: "join-all"}, {Source: "optional", Target: "join-all"},
			{Source: "always", Target: "join-any"}, {Source: "optional", Target: "join-any"},
		},
	}
	results := unconditionalSOPSteps(wf)
	for _, id := range []string{"route", "always", "join-any"} {
		if !results[id] {
			t.Errorf("%s is an unconditional step", id)
		}
	}
	for _, id := range []string{"optional", "fallback", "join-all"} {
		if results[id] {
			t.Errorf("%s is a conditional step", id)
		}
	}
}

func TestDescribeSOPRepositoryBranchWithConversationCheckout(t *testing.T) {
	repository := domain.RepositoryContext{DefaultBranch: "master"}
	branch := DescribeSOPRepositoryBranch(repository, true, locale.Chinese)
	if !branch.ReuseCheckout || branch.Continue || branch.StartBranch != "master" || branch.TargetBranch != "master" {
		t.Fatalf("conversation HEAD with a master fallback and MR target: %+v", branch)
	}
	repository.RequireExistingWorkBranch = true
	repository.WorkBranch = "feature/continue"
	branch = DescribeSOPRepositoryBranch(repository, true, locale.Chinese)
	if branch.ReuseCheckout || !branch.Continue || branch.StartBranch != repository.WorkBranch || branch.TargetBranch != "master" {
		t.Fatalf("explicit continuation branch: %+v", branch)
	}
}

func putPreflightMSBSandbox(t *testing.T, s *repo.Store, id, projectID string) domain.SandboxProfile {
	t.Helper()
	p := domain.SandboxProfile{
		ID: id, Name: id + "-name", ProjectID: projectID, Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	}
	if err := s.PutSandbox(p); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Sandbox(id)
	if !ok {
		t.Fatalf("sandbox %s missing", id)
	}
	return got
}

func TestPreflightSandboxClassifierDetermination(t *testing.T) {
	e, s := retryEngine(t)
	projectID := "msb-cls-proj"
	if err := s.PutProject(domain.Project{ID: projectID, Key: "MSBCLS", Name: "cls", OwnerID: 1}); err != nil {
		t.Fatal(err)
	}
	msbA := putPreflightMSBSandbox(t, s, "msb-cls-a", projectID)
	msbB := putPreflightMSBSandbox(t, s, "msb-cls-b", projectID)

	onlyMSB := func(p domain.SandboxProfile) bool { return p.ID == msbA.ID }
	wfExplicit := domain.WorkflowDefinition{ProjectID: projectID, AutoSelectSandbox: false, SandboxProfileID: msbA.ID}
	if got := e.classifyPreflightSandbox(wfExplicit, projectID, nil, msbA, onlyMSB); !got.determined || !got.msbSelected {
		t.Fatalf("explicit MSB must be determined: %+v", got)
	}

	wfAuto := domain.WorkflowDefinition{ProjectID: projectID, AutoSelectSandbox: true}
	// Single supported candidate -> determined even with AutoSelectSandbox.
	if got := e.classifyPreflightSandbox(wfAuto, projectID, nil, msbA, onlyMSB); !got.determined || !got.msbSelected {
		t.Fatalf("single candidate MSB must be determined: %+v", got)
	}
	// Multiple choices -> NOT determined even when MSB is the preview/rank-0 profile.
	twoChoices := func(p domain.SandboxProfile) bool { return p.ID == msbA.ID || p.ID == msbB.ID }
	if got := e.classifyPreflightSandbox(wfAuto, projectID, nil, msbA, twoChoices); got.determined || !got.msbCandidate {
		t.Fatalf("two candidates with MSB preview must stay pending Agent: %+v", got)
	}
	// Repository preference -> determined MSB.
	if err := s.PutRepository(domain.Repository{ID: "msb-cls-repo", ProjectID: projectID, Name: "r", PreferredSandboxID: msbB.ID}); err != nil {
		t.Fatal(err)
	}
	repos := []domain.RepositoryContext{{RepositoryID: "msb-cls-repo"}}
	if got := e.classifyPreflightSandbox(wfAuto, projectID, repos, msbB, twoChoices); !got.determined || !got.msbSelected {
		t.Fatalf("valid repository preference must be determined: %+v", got)
	}
}

func TestPreflightMicrosandboxFixedRunnerBlockerAndRecovery(t *testing.T) {
	e, s := retryEngine(t)
	projectID := "msb-pf-fixed"
	if err := s.PutProject(domain.Project{ID: projectID, Key: "MSBPF", Name: "pf", OwnerID: 1}); err != nil {
		t.Fatal(err)
	}
	msb := putPreflightMSBSandbox(t, s, "msb-pf-fixed-box", projectID)
	runner := putAdmissionRunner(t, s, "msb-pf-fixed-runner", "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 1)
	if err := s.SetRunnerSharedProjects(runner.ID, 1, []string{projectID}); err != nil {
		t.Fatal(err)
	}
	reportAdmissionRunner(t, s, runner.ID, false, true, true) // doctor fails

	wf := domain.WorkflowDefinition{
		ID: "msb-pf-fixed-wf", Name: "fixed", ProjectID: projectID, Version: 1, Status: "published",
		AutoSelectSandbox: false, SandboxProfileID: msb.ID,
		Nodes: []domain.WorkflowNode{{ID: "step1", Name: "Run", Type: "script", Script: "true"}},
	}
	if err := s.PutWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	ec := domain.TelemetryContext{ProjectID: projectID, ResponsibleUserID: 1, ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	calls := 0
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { calls++; return msb.ID }
	runsBefore := len(s.Runs())
	loadsBefore, err := s.LoadSnapshots([]string{runner.ID})
	if err != nil {
		t.Fatal(err)
	}

	check, err := e.PreflightSOPRun(t.Context(), wf.ID, nil, ec)
	if err == nil || check.Blocker == "" || !strings.Contains(check.Blocker, "msb doctor") || check.Sandbox != msb.Name {
		t.Fatalf("AC-10 explicit unready preflight must return Blocker while keeping MSB: check=%+v err=%v", check, err)
	}
	if calls != 0 || len(s.Runs()) != runsBefore {
		t.Fatalf("preflight called model (%d) or created runs (%d)", calls, len(s.Runs())-runsBefore)
	}
	loadsAfter, _ := s.LoadSnapshots([]string{runner.ID})
	if loadsAfter["runner:"+runner.ID] != loadsBefore["runner:"+runner.ID] {
		t.Fatalf("preflight changed loads: %+v -> %+v", loadsBefore, loadsAfter)
	}

	// Docker failure hint.
	reportAdmissionRunner(t, s, runner.ID, true, false, true)
	if _, err := e.PreflightSOPRun(t.Context(), wf.ID, nil, ec); err == nil || !strings.Contains(err.Error(), "Docker 服务") {
		t.Fatalf("expected docker guidance in blocker, got %v", err)
	}
	// Stale epoch hint.
	setRunnerMSBReadiness(t, s, runner.ID, "stale")
	if _, err := e.PreflightSOPRun(t.Context(), wf.ID, nil, ec); err == nil || !strings.Contains(err.Error(), "本次上线周期") {
		t.Fatalf("expected current-epoch hint, got %v", err)
	}
	// Recover -> recheck with unchanged params passes.
	setRunnerMSBReadiness(t, s, runner.ID, "ready")
	check, err = e.PreflightSOPRun(t.Context(), wf.ID, nil, ec)
	if err != nil || check.Blocker != "" {
		t.Fatalf("expected recovered preflight to pass, check=%+v err=%v", check, err)
	}
}

func TestPreflightMicrosandboxPreferredAndMultiCandidateWarning(t *testing.T) {
	e, s := retryEngine(t)
	projectID := "msb-pf-auto"
	if err := s.PutProject(domain.Project{ID: projectID, Key: "MSBPA", Name: "pa", OwnerID: 1}); err != nil {
		t.Fatal(err)
	}
	msb := putPreflightMSBSandbox(t, s, "a-msb-pf-preferred", projectID)
	runner := putAdmissionRunner(t, s, "msb-pf-auto-runner", "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 1)
	reportAdmissionRunner(t, s, runner.ID, false, false, true)
	if err := s.SetRunnerSharedProjects(runner.ID, 1, []string{projectID}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRepository(domain.Repository{ID: "msb-pf-repo", ProjectID: projectID, Name: "repo", PreferredSandboxID: msb.ID}); err != nil {
		t.Fatal(err)
	}
	wf := domain.WorkflowDefinition{
		ID: "msb-pf-auto-wf", Name: "auto", ProjectID: projectID, Version: 1, Status: "published",
		AutoSelectSandbox: true,
		Nodes:             []domain.WorkflowNode{{ID: "step1", Name: "Run", Type: "script", Script: "true"}},
	}
	if err := s.PutWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	ec := domain.TelemetryContext{ProjectID: projectID, ResponsibleUserID: 1, ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	repos := []domain.RepositoryContext{{RepositoryID: "msb-pf-repo"}}
	calls := 0
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { calls++; return msb.ID }

	// AC-10 unique valid repository preference -> Blocker on unready.
	preferredCheck, err := e.PreflightSOPRun(t.Context(), wf.ID, repos, ec)
	if err == nil || preferredCheck.Blocker == "" || preferredCheck.Sandbox != msb.Name || calls != 0 {
		t.Fatalf("preferred MSB unready preflight must block without model: %+v err=%v calls=%d", preferredCheck, err, calls)
	}

	// AC-11 no preferred, multiple candidates with MSB first -> Warning only, no Blocker.
	preferredRepo, _ := s.Repository("msb-pf-repo")
	preferredRepo.PreferredSandboxID = ""
	if err := s.PutRepository(preferredRepo); err != nil {
		t.Fatal(err)
	}
	multiCheck, err := e.PreflightSOPRun(t.Context(), wf.ID, nil, ec)
	if err != nil || multiCheck.Blocker != "" {
		t.Fatalf("AC-11 multi-candidate preflight must not block: %+v err=%v", multiCheck, err)
	}
	foundRisk := false
	for _, w := range multiCheck.Warnings {
		if strings.Contains(w, "潜在风险") && strings.Contains(w, "Microsandbox") {
			foundRisk = true
		}
	}
	if !foundRisk || calls != 0 {
		t.Fatalf("expected potential-risk warning and 0 model calls, got %+v calls=%d", multiCheck.Warnings, calls)
	}
}

func TestPreflightMicrosandboxAutoAssignAndPool(t *testing.T) {
	f := newAutoAssignFixture(t)
	msb := putMicrosandboxAsset(t, f.s, "msb-pf-auto-box", f.ec.ProjectID, false, "JDK 21")
	wf, _ := f.s.Workflow(f.wf.ID)
	wf.AutoSelectSandbox = false
	wf.SandboxProfileID = msb.ID
	f.putWorkflow(wf)

	mkRunner := func(id string, owner int64, labels []string) domain.Runner {
		r := domain.Runner{ID: id, Name: id, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0",
			Status: domain.RunnerStatusOnline, OwnerUserID: owner, Labels: labels,
			Runtimes: []domain.RunnerRuntime{
				{Provider: "terminal", Status: domain.RuntimeStatusOnline},
				{Provider: "codex", Status: domain.RuntimeStatusOnline, AuthMode: domain.RuntimeAuthLocal},
			}}
		if err := f.s.RegisterRunner(r, false); err != nil {
			t.Fatal(err)
		}
		if owner > 0 {
			if err := f.s.SetRunnerSharedProjects(id, owner, []string{f.ec.ProjectID}); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.s.SetRunnerRunLimit(id, 1); err != nil {
			t.Fatal(err)
		}
		return r
	}
	sharedA := mkRunner("msb-pf-aa-a", 1, nil)
	poolA := mkRunner("msb-pf-aa-pool", 0, []string{"auto-pool"})
	reportAdmissionRunner(t, f.s, sharedA.ID, false, true, true)
	reportAdmissionRunner(t, f.s, poolA.ID, false, true, true)

	// AC-10 autoAssign all candidates unready -> Blocker, runs unchanged.
	ec := f.ec // project runner preference is auto
	runsBefore := len(f.s.Runs())
	check, err := f.e.PreflightSOPRun(t.Context(), wf.ID, nil, ec)
	if err == nil || check.Blocker == "" || !strings.Contains(check.Blocker, "Microsandbox") {
		t.Fatalf("AC-10 autoAssign all-unready must block: %+v err=%v", check, err)
	}
	if len(f.s.Runs()) != runsBefore {
		t.Fatal("autoAssign preflight created runs")
	}

	// AC-12 pool ready with free capacity -> no blocker, no queue warning.
	reportAdmissionRunner(t, f.s, poolA.ID, true, true, true)
	check, err = f.e.PreflightSOPRun(t.Context(), wf.ID, nil, ec)
	if err != nil || check.Blocker != "" {
		t.Fatalf("expected ready pool candidate to pass: %+v err=%v", check, err)
	}
	for _, w := range check.Warnings {
		if strings.Contains(w, "排队") {
			t.Fatalf("unexpected queue warning when capacity free: %v", check.Warnings)
		}
	}

	// Occupy platform bucket (poolA owner 0 shares platform bucket) at limit 1 -> queue warning.
	f.s.SetPlatformRunnerRunLimit(1, 1)
	if err := f.s.PutRun(domain.Run{ID: "msb-pf-plat-occupy", Status: "running", AdmissionState: "held",
		ExecutionContext: domain.TelemetryContext{ProjectID: f.ec.ProjectID, ResponsibleUserID: 1, ExecutionPool: domain.ExecutionModeCloud, ExecutionRunnerID: poolA.ID},
		CreatedAt:        time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	loadsBefore, _ := f.s.LoadSnapshots(nil)
	check, err = f.e.PreflightSOPRun(t.Context(), wf.ID, nil, ec)
	if err != nil || check.Blocker != "" {
		t.Fatalf("AC-12 queueing must be warning not blocker: %+v err=%v", check, err)
	}
	hasQueueWarn := false
	for _, w := range check.Warnings {
		if strings.Contains(w, "排队") {
			hasQueueWarn = true
		}
	}
	loadsAfter, _ := f.s.LoadSnapshots(nil)
	if !hasQueueWarn || loadsAfter[repo.PlatformAdmissionBucketKey] != loadsBefore[repo.PlatformAdmissionBucketKey] {
		t.Fatalf("expected queue warning and unchanged platform load, warnings=%+v loads=%+v/%+v", check.Warnings, loadsBefore, loadsAfter)
	}

	// Pool target preflight: pool unready blocks with summary not naming pool node IDs; one ready passes.
}

func TestPreflightMicrosandboxPoolTargetSummary(t *testing.T) {
	f := newAutoAssignFixture(t)
	msb := putMicrosandboxAsset(t, f.s, "msb-pf-pool-box", f.ec.ProjectID, false, "JDK 21")
	wf, _ := f.s.Workflow(f.wf.ID)
	wf.AutoSelectSandbox = false
	wf.SandboxProfileID = msb.ID
	f.putWorkflow(wf)
	// Disable auto runner preference for this project so ExecutionPool stays cloud.
	if err := f.s.SetProjectRunnerPreference(1, f.ec.ProjectID, "", domain.RunnerSelectionModePlatform); err != nil {
		t.Fatal(err)
	}
	mkPool := func(id string) domain.Runner {
		r := domain.Runner{ID: id, Name: id + "-secret-name", OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0",
			Status: domain.RunnerStatusOnline, Labels: []string{"auto-pool"}}
		if err := f.s.RegisterRunner(r, false); err != nil {
			t.Fatal(err)
		}
		return r
	}
	p1 := mkPool("msb-pf-pool-node-1")
	p2 := mkPool("msb-pf-pool-node-2")
	reportAdmissionRunner(t, f.s, p1.ID, false, true, true)

	ec := domain.TelemetryContext{ProjectID: f.ec.ProjectID, ResponsibleUserID: 1, ExecutionPool: domain.ExecutionModeCloud}
	// AC-16 / AC-10: pool with one unready and zero ready blocks without naming node IDs/names.
	check, err := f.e.PreflightSOPRun(t.Context(), wf.ID, nil, ec)
	if err == nil || check.Blocker == "" || strings.Contains(check.Blocker, p1.ID) || strings.Contains(check.Blocker, p1.Name) {
		t.Fatalf("pool all-unready must block with summary only: %+v err=%v", check, err)
	}
	// Second pool node becomes ready -> unblocked without excluding pool for first node's failure.
	reportAdmissionRunner(t, f.s, p2.ID, true, true, true)
	check, err = f.e.PreflightSOPRun(t.Context(), wf.ID, nil, ec)
	if err != nil || check.Blocker != "" {
		t.Fatalf("pool with one ready node should pass preflight: %+v err=%v", check, err)
	}
}
