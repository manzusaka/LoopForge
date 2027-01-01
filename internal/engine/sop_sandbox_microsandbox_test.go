package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
)

const msbSelectProject = "msb-select-proj"

func newMicrosandboxSelectEngine(t *testing.T) (*Engine, *repo.Store, domain.Runner) {
	t.Helper()
	e, s := retryEngine(t)
	e.ConfigureExecution("msb-select-instance", "msb-select-host", time.Minute, false)
	if err := s.PutProject(domain.Project{ID: msbSelectProject, Key: "MSBP", Name: "Microsandbox selection", OwnerID: 1}); err != nil {
		t.Fatal(err)
	}
	runner := domain.Runner{
		ID: "msb-select-runner", Name: "MSB selection host", OS: "linux", Arch: "amd64",
		Status: domain.RunnerStatusOnline, RunnerVersion: "99.0.0", NativeSandboxAvailable: false,
	}
	if err := s.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	return e, s, runner
}

func putMicrosandboxAsset(t *testing.T, s *repo.Store, id, projectID string, shared bool, toolchain string) domain.SandboxProfile {
	t.Helper()
	profile := domain.SandboxProfile{
		ID: id, Name: "MSB " + id, ProjectID: projectID, Shared: shared,
		Driver: domain.SandboxDriverMicrosandbox, Toolchain: toolchain,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM eclipse-temurin:21-jdk\n"},
	}
	if err := s.PutSandbox(profile); err != nil {
		t.Fatalf("PutSandbox %s: %v", id, err)
	}
	got, ok := s.Sandbox(id)
	if !ok {
		t.Fatalf("sandbox %s missing after PutSandbox", id)
	}
	return got
}

// setRunnerMSBReadiness switches the persisted Microsandbox probe report only.
// Selection must ignore all four states: ready, unready, stale, and missing.
func setRunnerMSBReadiness(t *testing.T, s *repo.Store, runnerID, state string) {
	t.Helper()
	if err := s.DB.Table("runner_microsandbox").Where("runner_id = ?", runnerID).Delete(map[string]any{}).Error; err != nil {
		t.Fatal(err)
	}
	if state == "missing" {
		got, _ := s.Runner(runnerID)
		if got.Microsandbox != nil && got.Microsandbox.CheckedAt != nil || got.Microsandbox != nil && got.Microsandbox.CountedReady {
			t.Fatalf("expected missing microsandbox report, got %+v", got.Microsandbox)
		}
		return
	}
	r, ok := s.Runner(runnerID)
	if !ok {
		t.Fatalf("runner %s not found", runnerID)
	}
	now := time.Now().UTC()
	checkedAt := now
	okFlag := state != "unready"
	version := "0.10.0"
	report := domain.MicrosandboxReport{
		OnlineSeq: r.OnlineSeq, DoctorReady: &okFlag, DockerReady: &okFlag,
		CheckedAt: &checkedAt, MSBVersion: &version,
	}
	if err := s.ApplyRunnerMicrosandboxReport(runnerID, report); err != nil {
		t.Fatal(err)
	}
	if state == "stale" {
		// Runner reconnect advances online_seq: the persisted ready report now belongs
		// to an old epoch (stale/expired) even though DoctorReady/DockerReady remain true.
		if err := s.DB.Exec("UPDATE runners SET online_seq = online_seq + 1 WHERE id = ?", runnerID).Error; err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.Runner(runnerID)
	if got.Microsandbox == nil {
		t.Fatalf("expected persisted microsandbox status for state %s", state)
	}
	switch state {
	case "ready":
		if !domain.MicrosandboxEffectiveReady(got, &got.Microsandbox.MicrosandboxStatus) || !got.Microsandbox.CountedReady {
			t.Fatalf("ready state not effective-ready: %+v", got.Microsandbox)
		}
	case "unready":
		if got.Microsandbox.CheckedAt == nil || got.Microsandbox.OnlineSeq != got.OnlineSeq || domain.MicrosandboxEffectiveReady(got, &got.Microsandbox.MicrosandboxStatus) {
			t.Fatalf("unready state precondition broken: %+v", got.Microsandbox)
		}
	case "stale":
		if got.Microsandbox.CheckedAt == nil || got.Microsandbox.OnlineSeq == got.OnlineSeq || domain.MicrosandboxEffectiveReady(got, &got.Microsandbox.MicrosandboxStatus) {
			t.Fatalf("stale state not expired (must be non-nil CheckedAt and epoch mismatch, effective-ready false): runnerSeq=%d status=%+v", got.OnlineSeq, got.Microsandbox)
		}
	}
}

func candidateIDs(candidates []SOPSandboxCandidate) []string {
	ids := make([]string, 0, len(candidates))
	for _, c := range candidates {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestSOPSandboxMicrosandboxReadinessDoesNotAffectCandidatesOrOrder(t *testing.T) {
	e, s, runner := newMicrosandboxSelectEngine(t)
	msbA := putMicrosandboxAsset(t, s, "msb-jdk21", msbSelectProject, false, "JDK 21")
	msbShared := putMicrosandboxAsset(t, s, "msb-shared-go", "other-project", true, "Go 1.24")
	wf := domain.WorkflowDefinition{ID: "msb-auto", Name: "Auto", ProjectID: msbSelectProject, AutoSelectSandbox: true,
		Nodes: []domain.WorkflowNode{{ID: "n1", Name: "Run", Type: "script", Script: "true"}}}
	ec := domain.TelemetryContext{ProjectID: msbSelectProject, ResponsibleUserID: 1, ExecutionRunnerID: runner.ID, ExecutionPinned: true}

	for _, modelPick := range []string{msbShared.ID, ""} {
		var baselineCandidates []string
		var baselinePicked, baselineDriver string
		for _, state := range []string{"ready", "unready", "missing", "stale"} {
			setRunnerMSBReadiness(t, s, runner.ID, state)
			picks := 0
			var offered []string
			e.SelectSOPSandbox = func(_ context.Context, selection SOPSandboxSelection) string {
				picks++
				offered = candidateIDs(selection.Candidates)
				if !slices.Contains(offered, msbA.ID) {
					t.Fatalf("microsandbox candidate missing for state %s: %+v", state, selection.Candidates)
				}
				for _, c := range selection.Candidates {
					if c.ID == msbA.ID && c.Driver != domain.SandboxDriverMicrosandbox {
						t.Fatalf("candidate driver = %q, want microsandbox", c.Driver)
					}
				}
				return modelPick
			}
			gotEC := ec
			profile, _, err := e.selectSOPSandbox(context.Background(), wf, &gotEC, nil, "需要 JDK 21", "", false)
			if err != nil {
				t.Fatalf("state %s selectSOPSandbox failed: %v", state, err)
			}
			if picks != 1 {
				t.Fatalf("expected one model call for multi-candidate run, got %d", picks)
			}
			if modelPick != "" && (profile.ID != msbShared.ID || profile.Driver != domain.SandboxDriverMicrosandbox) {
				t.Fatalf("state %s picked %+v, want %s microsandbox", state, profile, msbShared.ID)
			}
			if baselineCandidates == nil {
				baselineCandidates, baselinePicked, baselineDriver = offered, profile.ID, profile.Driver
			} else if !slices.Equal(offered, baselineCandidates) || profile.ID != baselinePicked || profile.Driver != baselineDriver {
				t.Fatalf("state %s changed candidates/order/pick: %v -> %s (%s), baseline %v -> %s (%s)", state, offered, profile.ID, profile.Driver, baselineCandidates, baselinePicked, baselineDriver)
			}
		}
	}
}

func TestSOPSandboxMicrosandboxIgnoresPersonalPreferenceAndNativeCapability(t *testing.T) {
	e, s, runner := newMicrosandboxSelectEngine(t)
	msb := putMicrosandboxAsset(t, s, "msb-jdk-only", msbSelectProject, false, "JDK 21")
	dockerBox := domain.SandboxProfile{ID: "proj-docker", Name: "Proj Docker", ProjectID: msbSelectProject, Driver: domain.SandboxDriverDocker,
		Toolchain: "Python", Dockerfile: &domain.SandboxDockerfile{Content: "FROM python:3.12\n"}}
	if err := s.PutSandbox(dockerBox); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutAssistantPreferences(1, domain.AssistantPreferences{WorkspaceDriver: domain.SandboxDriverDocker}); err != nil {
		t.Fatal(err)
	}
	e.SelectSOPSandbox = func(_ context.Context, selection SOPSandboxSelection) string {
		for _, c := range selection.Candidates {
			if c.ID == msb.ID && c.Driver == domain.SandboxDriverMicrosandbox && c.Toolchain == "JDK 21" {
				return msb.ID
			}
		}
		return ""
	}
	ec := domain.TelemetryContext{ProjectID: msbSelectProject, ResponsibleUserID: 1, ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	profile, source, err := e.selectSOPSandbox(context.Background(), domain.WorkflowDefinition{ProjectID: msbSelectProject, AutoSelectSandbox: true}, &ec, nil, "compile with JDK 21", "", false)
	if err != nil || profile.ID != msb.ID || profile.Driver != domain.SandboxDriverMicrosandbox || !strings.Contains(source, "Agent 选择沙箱") {
		t.Fatalf("selected %+v source=%q err=%v", profile, source, err)
	}
	if pref := s.AssistantPreferences(1).WorkspaceDriver; pref != domain.SandboxDriverDocker {
		t.Fatalf("LOOP selection modified personal preference: %q", pref)
	}
	// Runner reports NativeSandboxAvailable=false and SupportsNativeSandbox("microsandbox") is false;
	// Microsandbox must never be evaluated through native capability checks.
	gotRunner, _ := s.Runner(runner.ID)
	if gotRunner.SupportsNativeSandbox(domain.SandboxDriverMicrosandbox) {
		t.Fatal("test precondition broken: runner unexpectedly supports microsandbox as native")
	}
}

func TestSOPSandboxMicrosandboxRepositoryPreferenceAndConflict(t *testing.T) {
	e, s, runner := newMicrosandboxSelectEngine(t)
	msb := putMicrosandboxAsset(t, s, "msb-repo-fav", msbSelectProject, false, "JDK 21")
	otherRepoBox := putMicrosandboxAsset(t, s, "msb-other-fav", msbSelectProject, false, "Go")
	for _, repo := range []domain.Repository{
		{ID: "msb-r1", Name: "r1", ProjectID: msbSelectProject, PreferredSandboxID: msb.ID},
		{ID: "msb-r2", Name: "r2", ProjectID: msbSelectProject, PreferredSandboxID: msb.ID},
		{ID: "msb-r3", Name: "r3-no-pref", ProjectID: msbSelectProject},
	} {
		if err := s.PutRepository(repo); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { calls++; return otherRepoBox.ID }
	wf := domain.WorkflowDefinition{ProjectID: msbSelectProject, AutoSelectSandbox: true}
	ec := domain.TelemetryContext{ProjectID: msbSelectProject, ResponsibleUserID: 1, ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	repos := []domain.RepositoryContext{{RepositoryID: "msb-r1"}, {RepositoryID: "msb-r2"}, {RepositoryID: "msb-r3"}}

	// AC-10: identical non-empty preferred across repositories wins and skips model, ready or not.
	for _, state := range []string{"ready", "unready", "missing", "stale"} {
		setRunnerMSBReadiness(t, s, runner.ID, state)
		profile, source, err := e.selectSOPSandbox(context.Background(), wf, &ec, repos, "", "", false)
		if err != nil || profile.ID != msb.ID || !strings.Contains(source, "使用仓库首选沙箱") || calls != 0 {
			t.Fatalf("AC-10 state %s: profile=%s source=%q calls=%d err=%v", state, profile.ID, source, calls, err)
		}
	}

	// AC-21: different non-empty preferences conflict without model arbitration.
	reposConflict := []domain.RepositoryContext{{RepositoryID: "msb-r1"}, {RepositoryID: "msb-r4-conflict"}}
	if err := s.PutRepository(domain.Repository{ID: "msb-r4-conflict", Name: "r4", ProjectID: msbSelectProject, PreferredSandboxID: otherRepoBox.ID}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.selectSOPSandbox(context.Background(), wf, &ec, reposConflict, "", "", false); err == nil ||
		!strings.Contains(err.Error(), "首选沙箱不同") || !strings.Contains(err.Error(), "明确指定沙箱") || calls != 0 {
		t.Fatalf("AC-21 expected conflict error without model call, calls=%d err=%v", calls, err)
	}

	// AC-11: deleted, invalid-config, and foreign-private preferred sandboxes all stop selection.
	for _, tc := range []struct {
		name string
		id   string
	}{
		{name: "deleted", id: "msb-pref-deleted"},
		{name: "invalid-config", id: "msb-pref-invalid"},
		{name: "foreign-private", id: "msb-pref-private"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			visible := putMicrosandboxAsset(t, s, tc.id, msbSelectProject, false, "JDK 21")
			if err := s.PutRepository(domain.Repository{ID: "msb-r-pref-" + tc.name, Name: tc.name, ProjectID: msbSelectProject, PreferredSandboxID: tc.id}); err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "deleted":
				if err := s.DeleteSandbox(visible.ID); err != nil {
					t.Fatal(err)
				}
			case "invalid-config":
				bad := visible
				bad.Dockerfile = nil
				raw, _ := json.Marshal(bad)
				if err := s.DB.Table("sandboxes").Where("id = ?", bad.ID).Update("payload", raw).Error; err != nil {
					t.Fatal(err)
				}
			case "foreign-private":
				bad := visible
				bad.ProjectID, bad.Shared = "foreign-project", false
				if err := s.PutSandbox(bad); err != nil {
					t.Fatal(err)
				}
			}
			before := calls
			_, _, err := e.selectSOPSandbox(context.Background(), wf, &ec, []domain.RepositoryContext{{RepositoryID: "msb-r-pref-" + tc.name}}, "", "", false)
			if err == nil || !strings.Contains(err.Error(), "首选沙箱") || calls != before {
				t.Fatalf("expected preferred-sandbox error without model call, got calls=%d err=%v", calls-before, err)
			}
			if _, perr := e.PreflightSOPDefinition(context.Background(), wf, []domain.RepositoryContext{{RepositoryID: "msb-r-pref-" + tc.name}}, ec); perr == nil {
				t.Fatalf("preflight must also fail on invalid preferred sandbox: %v", perr)
			}
		})
	}
}

func TestSOPSandboxMicrosandboxSingleCandidateAndFallbackOrder(t *testing.T) {
	e, s, runner := newMicrosandboxSelectEngine(t)
	wsBox := domain.SandboxProfile{ID: "a-workspace-box", Name: "Workspace", ProjectID: msbSelectProject, Driver: domain.SandboxDriverDocker,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}}
	if err := s.PutSandbox(wsBox); err != nil {
		t.Fatal(err)
	}
	projectMSB := putMicrosandboxAsset(t, s, "m-project-msb", msbSelectProject, false, "JDK 21")
	sharedB := putMicrosandboxAsset(t, s, "z-shared-msb-b", "other-project", true, "Go")
	sharedA := putMicrosandboxAsset(t, s, "b-shared-msb-a", "other-project", true, "Go")
	allowed := map[string]bool{
		wsBox.ID: true, repo.DefaultSandboxProfileID: true, projectMSB.ID: true,
		sharedB.ID: true, sharedA.ID: true,
	}
	supported := func(p domain.SandboxProfile) bool { return allowed[p.ID] }
	wf := domain.WorkflowDefinition{ProjectID: msbSelectProject, AutoSelectSandbox: true}
	ec := domain.TelemetryContext{ProjectID: msbSelectProject, ResponsibleUserID: 1, ExecutionRunnerID: runner.ID, ExecutionPinned: true}

	// AC-15: exactly one supported candidate is selected directly without calling the model.
	calls := 0
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { calls++; return "" }
	onlyMSB := func(p domain.SandboxProfile) bool { return p.ID == projectMSB.ID }
	profile, source, err := e.selectSOPSandboxForTargets(context.Background(), wf, ec, nil, "", "", onlyMSB, nil, false)
	if err != nil || profile.ID != projectMSB.ID || !strings.Contains(source, "唯一可用") || calls != 0 {
		t.Fatalf("single candidate: profile=%s source=%q calls=%d err=%v", profile.ID, source, calls, err)
	}
	_, _, err = e.selectSOPSandboxForTargets(context.Background(), wf, ec, nil, "", "", func(domain.SandboxProfile) bool { return false }, nil, false)
	if err == nil || !strings.Contains(err.Error(), "当前项目和执行机器没有可用的 LOOP 沙箱") || calls != 0 {
		t.Fatalf("empty candidates: calls=%d err=%v", calls, err)
	}

	// AC-16: model unavailable / empty / out-of-candidate fall back by rank 0..3 then ID order.
	// Make sharedA "ready" on its host to prove readiness never promotes rank.
	for _, mode := range []string{"nil-model", "empty", "out-of-candidate"} {
		t.Run(mode, func(t *testing.T) {
			switch mode {
			case "nil-model":
				e.SelectSOPSandbox = nil
			case "empty":
				e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { return "" }
			case "out-of-candidate":
				e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { return "not-a-candidate-sandbox" }
			}
			// Rank 0 (workspace sandbox) first.
			got, _, err := e.selectSOPSandboxForTargets(context.Background(), wf, ec, nil, "", wsBox.ID, supported, nil, false)
			if err != nil || got.ID != wsBox.ID {
				t.Fatalf("rank0 fallback = %s, %v", got.ID, err)
			}
			// Without workspace: default Docker (rank 1) beats project MSB (rank 2) and shared MSBs (rank 3).
			got, _, err = e.selectSOPSandboxForTargets(context.Background(), wf, ec, nil, "", "", supported, nil, false)
			if err != nil || got.ID != repo.DefaultSandboxProfileID {
				t.Fatalf("rank1 default docker fallback = %s, %v", got.ID, err)
			}
			// Without default Docker (simulated by supported excluding it) -> project MSB rank 2.
			noDefault := func(p domain.SandboxProfile) bool {
				return p.ID == projectMSB.ID || p.ID == sharedA.ID || p.ID == sharedB.ID
			}
			got, _, err = e.selectSOPSandboxForTargets(context.Background(), wf, ec, nil, "", "", noDefault, nil, false)
			if err != nil || got.ID != projectMSB.ID {
				t.Fatalf("rank2 project sandbox fallback = %s, %v", got.ID, err)
			}
			// Only shared rank 3 remains -> lowest ID first regardless of readiness.
			sharedOnly := func(p domain.SandboxProfile) bool { return p.ID == sharedA.ID || p.ID == sharedB.ID }
			for _, state := range []string{"ready", "unready"} {
				setRunnerMSBReadiness(t, s, runner.ID, state)
				got, _, err = e.selectSOPSandboxForTargets(context.Background(), wf, ec, nil, "", "", sharedOnly, nil, false)
				if err != nil || got.ID != sharedA.ID {
					t.Fatalf("rank3 ID-order fallback (msb state %s) = %s, want %s (%v)", state, got.ID, sharedA.ID, err)
				}
			}
		})
	}

	// AC-16 / NFR-001: model timeout (15s context) falls back and only makes one call.
	e.SelectSOPSandbox = func(ctx context.Context, _ SOPSandboxSelection) string {
		<-ctx.Done()
		return ""
	}
	start := time.Now()
	got, source, err := e.selectSOPSandboxForTargets(context.Background(), wf, ec, nil, "", "", supported, nil, false)
	elapsed := time.Since(start)
	if err != nil || got.ID != repo.DefaultSandboxProfileID || elapsed < 14*time.Second || elapsed > 20*time.Second || !strings.Contains(source, "默认沙箱") {
		t.Fatalf("timeout fallback: got=%s source=%q elapsed=%v err=%v", got.ID, source, elapsed, err)
	}

	// AC-22 LOOP: default Docker only when nothing explicit/preferred/reused selected; MSB choice kept.
	calls = 0
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { calls++; return projectMSB.ID }
	got, _, err = e.selectSOPSandboxForTargets(context.Background(), wf, ec, nil, "", "", supported, nil, false)
	if err != nil || got.ID != projectMSB.ID || calls != 1 {
		t.Fatalf("selected MSB must not be overridden by Docker fallback: %s calls=%d err=%v", got.ID, calls, err)
	}

	// NFR-001: preflight never calls the model, even with multiple candidates.
	preflightCalls := 0
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { preflightCalls++; return projectMSB.ID }
	if _, _, err := e.selectSOPSandboxForTargets(context.Background(), wf, ec, nil, "", "", supported, nil, true); err != nil || preflightCalls != 0 {
		t.Fatalf("preflight called model %d times (err=%v)", preflightCalls, err)
	}
}

func TestSOPSandboxMicrosandboxPinnedRunnerExplicitPreflightSnapshotAndRevalidation(t *testing.T) {
	e, s, runner := newMicrosandboxSelectEngine(t)
	msb := putMicrosandboxAsset(t, s, "msb-pinned-target", msbSelectProject, false, "JDK 21")
	otherPreferred := putMicrosandboxAsset(t, s, "msb-repo-other", msbSelectProject, false, "Go")
	if err := s.PutRepository(domain.Repository{ID: "msb-pin-repo", Name: "repo", ProjectID: msbSelectProject, PreferredSandboxID: otherPreferred.ID}); err != nil {
		t.Fatal(err)
	}
	wf := domain.WorkflowDefinition{
		ID: "msb-pinned-wf", Name: "Pinned MSB LOOP", ProjectID: msbSelectProject, Version: 1, Status: "published",
		AutoSelectSandbox: true,
		Nodes:             []domain.WorkflowNode{{ID: "step1", Name: "Run", Type: "script", Script: "true"}},
	}
	if err := s.PutWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	// Repository context without real remote so repository capability checks pass.
	repoContexts := []domain.RepositoryContext{{RepositoryID: "msb-pin-repo", Name: "repo"}}

	// AC-13: preflight on unready MSB runner does not call model, does not persist runs.
	setRunnerMSBReadiness(t, s, runner.ID, "unready")
	calls := 0
	e.SelectSOPSandbox = func(_ context.Context, sel SOPSandboxSelection) string {
		calls++
		if !slices.Contains(candidateIDs(sel.Candidates), msb.ID) {
			t.Errorf("unready MSB missing from start candidates: %+v", sel.Candidates)
		}
		return msb.ID
	}
	ec := domain.TelemetryContext{ProjectID: msbSelectProject, ResponsibleUserID: 1, ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	runsBefore := len(s.Runs())
	// FR-006 AC-11/AC-13 更新跨层准入预期，FR-005 选型断言保留：多候选待定且候选含 MSB 时预检仅警告风险不阻塞，模型调用仍为 0。
	check, err := e.PreflightSOPDefinition(context.Background(), wf, nil, ec)
	if err != nil || check.Blocker != "" || calls != 0 || len(s.Runs()) != runsBefore || check.Sandbox == "" {
		t.Fatalf("AC-11 multi-choice unready preflight should only warn: check=%+v calls=%d err=%v", check, calls, err)
	}
	// FR-006 AC-13/AC-14 更新跨层准入预期，FR-005 选型断言保留：模型若选定 MSB，启动准入在未就绪时拒绝且不建 run。
	if _, startErr := e.StartWithRepositoriesContext(wf.ID, "build with JDK 21", nil, ec); startErr == nil {
		t.Fatal("FR-006 AC-14 expected start to be rejected on unready MSB runner")
	}
	if len(s.Runs()) != runsBefore || calls == 0 {
		t.Fatalf("FR-006 AC-13 start must reject after selection with no new run: runs=%d calls=%d", len(s.Runs())-runsBefore, calls)
	}
	calls = 0

	// FR-006 AC-14 更新跨层准入预期，FR-005 选型断言保留：恢复 ready 后执行原 FR-005 全部快照/绑定/事件断言。
	setRunnerMSBReadiness(t, s, runner.ID, "ready")
	// AC-08 + AC-18: start on ready MSB selects MSB, keeps pinned runner, freezes snapshot and event.
	run, err := e.StartWithRepositoriesContext(wf.ID, "build with JDK 21", nil, ec)
	if err != nil {
		t.Fatalf("AC-08 start with ready MSB failed: %v", err)
	}
	stored, ok := s.RunState(run.ID)
	if !ok {
		t.Fatal("started run not persisted")
	}
	snapshot := stored.WorkflowSnapshot.SandboxSnapshot
	if stored.WorkflowSnapshot.SandboxProfileID != msb.ID || snapshot == nil || snapshot.Profile.Driver != domain.SandboxDriverMicrosandbox ||
		snapshot.Dockerfile == nil || snapshot.Dockerfile.Content != msb.Dockerfile.Content {
		t.Fatalf("AC-18 frozen snapshot mismatch: %+v", stored.WorkflowSnapshot)
	}
	if stored.ExecutionContext.ExecutionRunnerID != runner.ID {
		t.Fatalf("AC-08 runner constraint lost: %q want %q", stored.ExecutionContext.ExecutionRunnerID, runner.ID)
	}
	hasSelectedEvent := slices.ContainsFunc(stored.Events, func(ev domain.RunEvent) bool {
		return ev.Type == domain.RunEventSandboxSelected && strings.Contains(ev.Message, msb.ID)
	})
	if !hasSelectedEvent {
		t.Fatalf("AC-18 sandbox.selected event missing reason/asset ID: %+v", stored.Events)
	}

	// AC-13: switch readiness to ready and re-preflight/re-select; result remains independent.
	setRunnerMSBReadiness(t, s, runner.ID, "ready")
	if _, err := e.PreflightSOPRun(context.Background(), wf.ID, nil, ec); err != nil {
		t.Fatalf("ready preflight failed: %v", err)
	}

	// AC-12 LOOP: explicit binding skips auto-selection and ignores repository preferred and readiness.
	explicitWF := wf
	explicitWF.ID = "msb-explicit-wf"
	explicitWF.AutoSelectSandbox = false
	explicitWF.SandboxProfileID = msb.ID
	if err := s.PutWorkflow(explicitWF); err != nil {
		t.Fatal(err)
	}
	setRunnerMSBReadiness(t, s, runner.ID, "unready")
	explicitCalls := 0
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { explicitCalls++; return otherPreferred.ID }
	// FR-006 AC-10/AC-14 更新跨层准入预期，FR-005 选型断言保留：显式绑定 MSB 未就绪时预检 Blocker 且启动拒绝、模型调用 0。
	explicitBlockedPre, explicitPreErr := e.PreflightSOPRun(context.Background(), explicitWF.ID, repoContexts, ec)
	if explicitPreErr == nil || explicitBlockedPre.Blocker == "" || explicitBlockedPre.Sandbox == "" || explicitCalls != 0 {
		t.Fatalf("FR-006 AC-10 explicit unready preflight must block without model: %+v calls=%d err=%v", explicitBlockedPre, explicitCalls, explicitPreErr)
	}
	runsBeforeExplicit := len(s.Runs())
	if _, startErr := e.StartWithRepositoriesContext(explicitWF.ID, "explicit", repoContexts, ec); startErr == nil || len(s.Runs()) != runsBeforeExplicit {
		t.Fatalf("FR-006 AC-14 explicit unready start must fail without new run: err=%v", startErr)
	}
	setRunnerMSBReadiness(t, s, runner.ID, "ready")
	explicitPreflight, err := e.PreflightSOPRun(context.Background(), explicitWF.ID, repoContexts, ec)
	if err != nil || explicitPreflight.Blocker != "" || explicitCalls != 0 {
		t.Fatalf("explicit preflight: %+v calls=%d err=%v", explicitPreflight, explicitCalls, err)
	}
	explicitRun, err := e.StartWithRepositoriesContext(explicitWF.ID, "explicit", repoContexts, ec)
	if err != nil || explicitRun.WorkflowSnapshot.SandboxProfileID != msb.ID || explicitCalls != 0 {
		t.Fatalf("AC-12 explicit run: id=%s driver=%v calls=%d err=%v", explicitRun.WorkflowSnapshot.SandboxProfileID, explicitRun.WorkflowSnapshot.SandboxSnapshot, explicitCalls, err)
	}

	// AC-14 LOOP: out-of-candidate/unauthorized ID and mid-selection deletion/unshare are never written.
	foreignPriv := putMicrosandboxAsset(t, s, "msb-foreign-private", "foreign-proj", false, "JDK 21")
	autoWF := domain.WorkflowDefinition{ID: "msb-auto-recheck", Name: "Auto recheck", ProjectID: msbSelectProject, Version: 1, Status: "published",
		AutoSelectSandbox: true, Nodes: []domain.WorkflowNode{{ID: "step1", Name: "Run", Type: "script", Script: "true"}}}
	if err := s.PutWorkflow(autoWF); err != nil {
		t.Fatal(err)
	}
	ecNoRepo := domain.TelemetryContext{ProjectID: msbSelectProject, ResponsibleUserID: 1, ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string { return foreignPriv.ID }
	if _, _, err := e.selectSOPSandbox(context.Background(), autoWF, &ecNoRepo, nil, "", "", false); err != nil {
		t.Fatalf("unexpected error on foreign model id fallback: %v", err)
	}

	// Deletion during model callback: target MSB must not be returned nor frozen.
	victim := putMicrosandboxAsset(t, s, "msb-victim-delete", msbSelectProject, false, "JDK 21")
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string {
		_ = s.DeleteSandbox(victim.ID)
		return victim.ID
	}
	profile, _, err := e.selectSOPSandbox(context.Background(), autoWF, &ecNoRepo, nil, "", "", false)
	if err != nil || profile.ID == victim.ID {
		t.Fatalf("deleted MSB accepted during selection: %+v err=%v", profile, err)
	}

	// Unshare + move to another project during model callback: must also be rejected.
	victim2 := putMicrosandboxAsset(t, s, "msb-victim-unshare", msbSelectProject, true, "JDK 21")
	e.SelectSOPSandbox = func(context.Context, SOPSandboxSelection) string {
		victim2.Shared, victim2.ProjectID = false, "foreign-proj"
		_ = s.PutSandbox(victim2)
		return victim2.ID
	}
	profile, _, err = e.selectSOPSandbox(context.Background(), autoWF, &ecNoRepo, nil, "", "", false)
	if err != nil || profile.ID == victim2.ID {
		t.Fatalf("unshared MSB accepted during selection: %+v err=%v", profile, err)
	}
}

func TestSOPSandboxMicrosandboxSelectionPrivacyAndFailClosedBoundary(t *testing.T) {
	e, s, runner := newMicrosandboxSelectEngine(t)
	secretEnv := "SECRET_ENV_VALUE_FR005"
	secretDocker := "SECRET_DOCKERFILE_COMMENT_FR005"
	msb := domain.SandboxProfile{
		ID: "msb-secret", Name: "Secret MSB", ProjectID: msbSelectProject, Driver: domain.SandboxDriverMicrosandbox,
		Toolchain: "JDK 21", Environment: map[string]string{"API_SECRET": secretEnv},
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n# " + secretDocker + "\n"},
	}
	if err := s.PutSandbox(msb); err != nil {
		t.Fatalf("PutSandbox with secret fields: %v", err)
	}
	var captured SOPSandboxSelection
	e.SelectSOPSandbox = func(_ context.Context, sel SOPSandboxSelection) string {
		captured = sel
		return msb.ID
	}
	ec := domain.TelemetryContext{ProjectID: msbSelectProject, ResponsibleUserID: 1, ExecutionRunnerID: runner.ID, ExecutionPinned: true}
	profile, _, err := e.selectSOPSandbox(context.Background(), domain.WorkflowDefinition{ProjectID: msbSelectProject, AutoSelectSandbox: true}, &ec, nil, "task", "", false)
	if err != nil || profile.ID != msb.ID {
		t.Fatalf("selection failed: %+v %v", profile, err)
	}
	raw, _ := json.Marshal(captured)
	if strings.Contains(string(raw), secretEnv) || strings.Contains(string(raw), secretDocker) {
		t.Fatalf("selection metadata leaked environment or Dockerfile content: %s", raw)
	}
	for _, c := range captured.Candidates {
		if c.ID == msb.ID && c.Driver != domain.SandboxDriverMicrosandbox {
			t.Fatalf("candidate driver = %q", c.Driver)
		}
	}

	// NFR-003: Microsandbox is a distinct driver and runtime fails closed until FR-007/008.
	if resolved, err := domain.ResolveSandboxDriver(domain.SandboxDriverMicrosandbox, "linux"); err != nil || resolved != domain.SandboxDriverMicrosandbox {
		t.Fatalf("ResolveSandboxDriver(microsandbox) = %q, %v", resolved, err)
	}
	if domain.NativeSandboxDriver(domain.SandboxDriverMicrosandbox) {
		t.Fatal("microsandbox must not be classified as native driver")
	}
	sb, err := runtime.OpenRemoteSandbox(context.Background(), "msb-check", t.TempDir(), domain.SandboxProfile{ID: msb.ID, Driver: domain.SandboxDriverMicrosandbox}, runtime.SandboxRequirements{}, runtime.SandboxResources{})
	if sb != nil || err == nil || !strings.Contains(err.Error(), `unsupported runner sandbox driver "microsandbox"`) {
		t.Fatalf("runtime sandbox constructor must fail closed for microsandbox, got sb=%v err=%v", sb, err)
	}
}

func TestPrepareAutoAssignMicrosandboxUnreadyKeepsGeneralCandidates(t *testing.T) {
	f := newAutoAssignFixture(t)
	// One platform pool machine (shared=false bucket) and one user-shared machine (shared=true bucket).
	m1 := f.machine("msb-auto-m1", 0, false)
	m2 := f.machine("msb-auto-m2", 1, false)
	setRunnerMSBReadiness(t, f.s, m1.ID, "unready")
	setRunnerMSBReadiness(t, f.s, m2.ID, "missing")
	msb := putMicrosandboxAsset(t, f.s, "msb-auto-jdk", f.ec.ProjectID, false, "JDK 21")
	wf, _ := f.s.Workflow(f.wf.ID)
	wf.AutoSelectSandbox = true
	f.putWorkflow(wf)

	ec := f.ec
	ec.ExecutionPool = domain.ExecutionPoolProjectAuto
	ec.ExecutionMode = ""

	calls := 0
	f.e.SelectSOPSandbox = func(_ context.Context, sel SOPSandboxSelection) string {
		calls++
		if !slices.Contains(candidateIDs(sel.Candidates), msb.ID) {
			t.Errorf("MSB not offered to auto-assign selector: %+v", sel.Candidates)
		}
		return msb.ID
	}
	candidates, profile, _, err := f.e.prepareAutoAssign(context.Background(), wf, ec, nil, "compile JDK 21", false)
	if err != nil {
		t.Fatalf("prepareAutoAssign rejected Microsandbox: %v", err)
	}
	if profile.ID != msb.ID || profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatalf("auto-assign selected %+v, want MSB %s", profile, msb.ID)
	}
	gotIDs := make([]string, 0, len(candidates))
	for _, c := range candidates {
		gotIDs = append(gotIDs, c.runner.ID)
	}
	if len(candidates) != 2 || !slices.Contains(gotIDs, m1.ID) || !slices.Contains(gotIDs, m2.ID) {
		t.Fatalf("general candidate machines not preserved: %+v", gotIDs)
	}
	for _, c := range candidates {
		if !f.e.candidateSupportsSandbox(c, domain.SandboxDriverMicrosandbox) {
			t.Fatalf("candidateSupportsSandbox false for general candidate %s", c.runner.ID)
		}
	}
	if calls != 1 {
		t.Fatalf("expected 1 model call during start auto-assign, got %d", calls)
	}

	// Preflight auto-assign never calls the model, and repository preferred MSB resolves in preflight too.
	if err := f.s.PutRepository(domain.Repository{ID: "msb-auto-pref-repo", Name: "pref", ProjectID: f.ec.ProjectID, PreferredSandboxID: msb.ID}); err != nil {
		t.Fatal(err)
	}
	calls = 0
	if _, p, _, err := f.e.prepareAutoAssign(context.Background(), wf, ec, []domain.RepositoryContext{{RepositoryID: "msb-auto-pref-repo"}}, "compile JDK 21", true); err != nil || p.ID != msb.ID || calls != 0 {
		t.Fatalf("preflight auto-assign: profile=%s calls=%d err=%v", p.ID, calls, err)
	}
}

func TestCloudPoolSelectSOPSandboxMicrosandboxKeepsPoolScope(t *testing.T) {
	e, s, _ := newMicrosandboxSelectEngine(t)
	const label = "pool=msb-scope"
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: label, Projects: []string{msbSelectProject}})
	p1 := domain.Runner{ID: "msb-pool-r1", Name: "pool r1", OS: "linux", Status: domain.RunnerStatusOnline, RunnerVersion: "99.0.0", Labels: []string{label}, NativeSandboxAvailable: false}
	p2 := domain.Runner{ID: "msb-pool-r2", Name: "pool r2", OS: "linux", Status: domain.RunnerStatusOnline, RunnerVersion: "99.0.0", Labels: []string{label}, NativeSandboxAvailable: false}
	for _, r := range []domain.Runner{p1, p2} {
		if err := s.PutRunner(r); err != nil {
			t.Fatal(err)
		}
		setRunnerMSBReadiness(t, s, r.ID, "unready")
	}
	msb := putMicrosandboxAsset(t, s, "msb-pool-select", msbSelectProject, false, "JDK 21")
	e.SelectSOPSandbox = func(_ context.Context, sel SOPSandboxSelection) string {
		if !slices.Contains(candidateIDs(sel.Candidates), msb.ID) {
			return ""
		}
		return msb.ID
	}
	wf := domain.WorkflowDefinition{ProjectID: msbSelectProject, AutoSelectSandbox: true}
	for _, initial := range []string{"", p1.ID} {
		ec := domain.TelemetryContext{ProjectID: msbSelectProject, ResponsibleUserID: 1, ExecutionPool: domain.ExecutionModeCloud, ExecutionRunnerID: initial}
		profile, _, err := e.selectSOPSandbox(context.Background(), wf, &ec, nil, "", "", false)
		if err != nil || profile.ID != msb.ID {
			t.Fatalf("cloud pool select failed: %+v err=%v", profile, err)
		}
		if ec.ExecutionRunnerID != initial || ec.ExecutionPool != domain.ExecutionModeCloud {
			t.Fatalf("microsandbox pool selection rebound machine: got %q pool %q, want initial %q", ec.ExecutionRunnerID, ec.ExecutionPool, initial)
		}
	}
}

func TestBindPoolRunnerMicrosandboxIgnoresNativeCompatibility(t *testing.T) {
	oldWait := poolBindWait
	poolBindWait = 200 * time.Millisecond
	t.Cleanup(func() { poolBindWait = oldWait })

	e, s, _ := newMicrosandboxSelectEngine(t)
	const label = "pool=msb-bind"
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: label, Projects: []string{msbSelectProject}, Required: true})
	pr := domain.Runner{ID: "msb-bind-pool-r1", Name: "unready pool runner", OS: "linux", Arch: "amd64", Status: domain.RunnerStatusOnline, RunnerVersion: "99.0.0", Labels: []string{label}, NativeSandboxAvailable: false}
	if err := s.PutRunner(pr); err != nil {
		t.Fatal(err)
	}
	// FR-006 AC-16 更新跨层准入预期，FR-005 选型断言保留：池绑定过滤改为 Microsandbox 就绪后，本用例在 pr 就绪下验证不按 native 能力过滤。
	setRunnerMSBReadiness(t, s, pr.ID, "ready")
	msb := putMicrosandboxAsset(t, s, "msb-pool-bound", msbSelectProject, false, "JDK 21")
	run := domain.Run{
		ID: "run-msb-pool-bind", Status: "running",
		ExecutionContext: domain.TelemetryContext{ProjectID: msbSelectProject, ExecutionMode: domain.ExecutionModeCloud, ExecutionPool: domain.ExecutionModeCloud},
		WorkflowSnapshot: domain.WorkflowDefinition{
			AutoSelectSandbox: true, SandboxProfileID: msb.ID,
			SandboxSnapshot: &domain.RunnerSandboxSpec{Profile: msb},
		},
		Nodes: map[string]*domain.NodeRun{"n1": {NodeID: "n1", Status: "running"}},
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	bound, err := e.bindPoolRunner(context.Background(), run, "n1")
	if err != nil || bound.ExecutionContext.ExecutionRunnerID != pr.ID {
		t.Fatalf("bindPoolRunner waited/failed for Microsandbox native check: runner=%q err=%v", bound.ExecutionContext.ExecutionRunnerID, err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("bindPoolRunner waited on native compatibility for Microsandbox: %v", time.Since(start))
	}
	if bound.WorkflowSnapshot.SandboxSnapshot == nil || bound.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatalf("pool binding altered frozen microsandbox snapshot: %+v", bound.WorkflowSnapshot.SandboxSnapshot)
	}
}

func TestBindPoolRunnerMicrosandboxSkipsUnreadyPoolNode(t *testing.T) {
	oldWait := poolBindWait
	poolBindWait = 100 * time.Millisecond
	t.Cleanup(func() { poolBindWait = oldWait })

	e, s, _ := newMicrosandboxSelectEngine(t)
	const label = "pool=msb-bind-unready"
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: label, Projects: []string{msbSelectProject}, Required: true})
	pr1 := domain.Runner{ID: "msb-bind-unready-r1", Name: "pool r1", OS: "linux", Arch: "amd64", Status: domain.RunnerStatusOnline, RunnerVersion: "99.0.0", Labels: []string{label}, NativeSandboxAvailable: false}
	pr2 := domain.Runner{ID: "msb-bind-unready-r2", Name: "pool r2", OS: "linux", Arch: "amd64", Status: domain.RunnerStatusOnline, RunnerVersion: "99.0.0", Labels: []string{label}, NativeSandboxAvailable: false}
	for _, r := range []domain.Runner{pr1, pr2} {
		if err := s.RegisterRunner(r, false); err != nil {
			t.Fatal(err)
		}
	}
	setRunnerMSBReadiness(t, s, pr1.ID, "unready")
	setRunnerMSBReadiness(t, s, pr2.ID, "ready")
	msb := putMicrosandboxAsset(t, s, "msb-pool-unready-skip", msbSelectProject, false, "JDK 21")
	run := domain.Run{
		ID: "run-msb-pool-skip", Status: "running",
		ExecutionContext: domain.TelemetryContext{ProjectID: msbSelectProject, ExecutionMode: domain.ExecutionModeCloud, ExecutionPool: domain.ExecutionModeCloud},
		WorkflowSnapshot: domain.WorkflowDefinition{
			SandboxProfileID: msb.ID, SandboxSnapshot: &domain.RunnerSandboxSpec{Profile: msb},
		},
		Nodes: map[string]*domain.NodeRun{"n1": {NodeID: "n1", Status: "pending"}},
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	bound, err := e.bindPoolRunner(context.Background(), run, "n1")
	if err != nil || bound.ExecutionContext.ExecutionRunnerID != pr2.ID {
		t.Fatalf("pool must bind ready pr2 instead of unready pr1: runner=%q err=%v", bound.ExecutionContext.ExecutionRunnerID, err)
	}
	// Both unready -> pool bind must fail/wait rather than bind either node.
	setRunnerMSBReadiness(t, s, pr2.ID, "unready")
	run2 := run
	run2.ID = "run-msb-pool-all-unready"
	if err := s.PutRun(run2); err != nil {
		t.Fatal(err)
	}
	_, err = e.bindPoolRunner(context.Background(), run2, "n1")
	if err == nil {
		t.Fatal("expected error when all pool nodes are Microsandbox unready")
	}
}
