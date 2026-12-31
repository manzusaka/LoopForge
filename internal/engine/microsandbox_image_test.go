package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

func msbFrozenSpec(content string) *domain.RunnerSandboxSpec {
	return domain.RunnerSandbox(domain.SandboxProfile{
		ID: "msb-box", Name: "Micro Box", Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: content, Files: map[string]string{"ctx/a.txt": "frozen-a"}},
	})
}

func setupMSBRunnerRun(t *testing.T, e *Engine, s interface {
	PutRunner(domain.Runner) error
	PutRun(domain.Run) error
}, id, runnerVer string) domain.Run {
	t.Helper()
	if runnerVer != "" {
		if err := s.PutRunner(domain.Runner{ID: "r-msb-" + id, OS: "linux", Arch: "amd64", RunnerVersion: runnerVer, Status: domain.RunnerStatusOnline}); err != nil {
			t.Fatal(err)
		}
	}
	spec := msbFrozenSpec("FROM alpine:3.20\nCOPY ctx/a.txt /a.txt\n")
	run := domain.Run{
		ID: id, Status: "running", Nodes: map[string]*domain.NodeRun{"n1": {}},
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf-msb", SandboxSnapshot: spec},
		ExecutionContext: domain.TelemetryContext{ProjectID: "p1", ExecutionMode: domain.ExecutionModeRunner, ExecutionRunnerID: "r-msb-" + id, RunnerWorkspaceLayout: domain.RunnerWorkspaceLayoutShared},
	}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestEnsureRemoteMicrosandboxImageStagesAndReuseAC15(t *testing.T) {
	e, store := newRecoveryEngine(t)
	run := setupMSBRunnerRun(t, e, store, "run-msb-1", domain.RunnerVersionMicrosandboxImagePrep)

	var mu sync.Mutex
	var gotOps []string
	mode := "build"
	e.WorkspaceCheckpointTransport = func(ctx context.Context, r domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
		mu.Lock()
		gotOps = append(gotOps, req.Operation)
		mu.Unlock()
		if req.Operation != domain.RunnerWorkspaceOperationPrepareImage {
			return domain.RunnerWorkspaceResponse{Payload: mustJSON(t, runtime.WorkspacePreparationStatus{Status: "ready"})}, nil
		}
		if req.Sandbox == nil || req.Sandbox.Dockerfile == nil || !strings.Contains(req.Sandbox.Dockerfile.Content, "COPY ctx/a.txt") || req.RefreshCleanRepositories {
			t.Fatalf("prepare_image must carry frozen sandbox and no refresh: %+v", req)
		}
		obs := runtime.DockerBuildProgressObserver(ctx)
		if obs == nil {
			t.Fatal("control plane must attach DockerBuildProgressObserver for prepare_image RPC")
		}
		switch mode {
		case "build":
			obs(domain.WorkspaceImageBuildProgress{ID: "b1", Step: "本地构建镜像", Tool: "workspace_image_prepare"})
			obs(domain.WorkspaceImageBuildProgress{ID: "b1", Done: true, Tool: "workspace_image_prepare"})
			obs(domain.WorkspaceImageBuildProgress{ID: "i1", Step: "导入 Microsandbox 镜像", Tool: "workspace_image_prepare"})
			obs(domain.WorkspaceImageBuildProgress{ID: "i1", Done: true, Tool: "workspace_image_prepare"})
			return domain.RunnerWorkspaceResponse{Payload: mustJSON(t, runtime.ImagePrepareResult{ImageRef: "agentflow-msb-img-x:latest"})}, nil
		case "reuse":
			obs(domain.WorkspaceImageBuildProgress{ID: "r1", Step: "复用 Microsandbox 镜像", Tool: "workspace_image_prepare"})
			obs(domain.WorkspaceImageBuildProgress{ID: "r1", Done: true, Tool: "workspace_image_prepare"})
			return domain.RunnerWorkspaceResponse{Payload: mustJSON(t, runtime.ImagePrepareResult{ImageRef: "agentflow-msb-img-x:latest", Reused: true})}, nil
		}
		return domain.RunnerWorkspaceResponse{}, nil
	}

	// Gate on runner version 0.14.0: clear error, no RPC sent.
	oldVerRunner := domain.Runner{ID: "r-old", OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline}
	_ = oldVerRunner
	runOld := run
	runOld.ID = "run-old-ver"
	spec := run.WorkflowSnapshot.SandboxSnapshot
	runOld.WorkflowSnapshot = domain.WorkflowDefinition{ID: "wf-msb", SandboxSnapshot: spec}
	runOld.ExecutionContext.ExecutionRunnerID = "r-msb-" + run.ID // same runner for now
	if err := e.ensureMicrosandboxImageBeforeEnvironment(context.Background(), runOld, "n1"); err != nil {
		t.Fatalf("runner with 0.15.0 should pass: %v", err)
	}

	// Fresh build run.
	if err := e.ensureMicrosandboxImageBeforeEnvironment(context.Background(), run, "n1"); err != nil {
		t.Fatalf("prepare_image bridge failed: %v", err)
	}
	stored, _ := store.RunState(run.ID)
	var types []string
	for _, ev := range stored.Events {
		if strings.HasPrefix(ev.Type, "workspace.msb_") {
			types = append(types, ev.Type)
		}
	}
	joined := strings.Join(types, ",")
	if !strings.Contains(joined, "workspace.msb_build.started") || !strings.Contains(joined, "workspace.msb_import.started") {
		t.Fatalf("expected msb build and import stage events, got %v", types)
	}
	idxB := indexOfString(types, "workspace.msb_build.started")
	idxI := indexOfString(types, "workspace.msb_import.started")
	if idxB < 0 || idxI < 0 || idxI < idxB {
		t.Fatalf("build must be reported before import: %v", types)
	}

	// Reuse mode -> only reuse event, no build/import start.
	mode = "reuse"
	run2 := run
	run2.ID = "run-msb-reuse"
	if err := store.PutRun(run2); err != nil {
		t.Fatal(err)
	}
	if err := e.ensureMicrosandboxImageBeforeEnvironment(context.Background(), run2, "n1"); err != nil {
		t.Fatalf("reuse prepare failed: %v", err)
	}
	stored2, _ := store.RunState(run2.ID)
	for _, ev := range stored2.Events {
		if strings.Contains(ev.Type, "msb_build") || strings.Contains(ev.Type, "msb_import") {
			t.Fatalf("reuse hit must not emit build/import stage events: %s", ev.Type)
		}
	}
	hasReuse := false
	for _, ev := range stored2.Events {
		if ev.Type == "workspace.msb_image.reused" || strings.Contains(ev.Message, "复用") {
			hasReuse = true
		}
	}
	if !hasReuse {
		t.Fatal("expected reuse event/message on cache hit")
	}
	_ = gotOps

	// Runner below 0.15.0 -> clear upgrade error, no prepare_image sent.
	runOldV := setupMSBRunnerRun(t, e, store, "run-low-ver", "0.14.0")
	mu.Lock()
	beforeOps := len(gotOps)
	mu.Unlock()
	err := e.ensureMicrosandboxImageBeforeEnvironment(context.Background(), runOldV, "n1")
	if err == nil || !strings.Contains(err.Error(), domain.RunnerVersionMicrosandboxImagePrep) {
		t.Fatalf("expected runner upgrade error, got %v", err)
	}
	mu.Lock()
	afterOps := len(gotOps)
	mu.Unlock()
	// allow RunState lookups only; no prepare_image RPC.
	for _, op := range gotOps[beforeOps:afterOps] {
		if op == domain.RunnerWorkspaceOperationPrepareImage {
			t.Fatal("must not send prepare_image to pre-0.15.0 runner")
		}
	}

	// Non-microsandbox (Docker / Native) skipped entirely.
	dockerRun := run2
	dockerRun.ID = "run-docker-skip"
	dockerRun.WorkflowSnapshot = domain.WorkflowDefinition{ID: "wf-d", SandboxSnapshot: domain.RunnerSandbox(domain.SandboxProfile{Driver: domain.SandboxDriverDocker, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine\n"}})}
	if err := store.PutRun(dockerRun); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	beforeOps = len(gotOps)
	mu.Unlock()
	if err := e.ensureMicrosandboxImageBeforeEnvironment(context.Background(), dockerRun, "n1"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	for _, op := range gotOps[beforeOps:] {
		if op == domain.RunnerWorkspaceOperationPrepareImage {
			t.Fatal("Docker driver must not trigger prepare_image")
		}
	}
	mu.Unlock()
}

func TestPrepareImageFailureStagesAndTransportWhitelistAC16(t *testing.T) {
	e, store := newRecoveryEngine(t)
	e.controlToken = "test-msb-token"
	run := setupMSBRunnerRun(t, e, store, "run-msb-fail", domain.RunnerVersionMicrosandboxImagePrep)

	failMsg := (&runtime.MicrosandboxImageError{Stage: "import", Reason: "tar corrupted secret=hide", ExitCode: 3, HasExitCode: true}).Error()
	var lastReq domain.RunnerWorkspaceRequest
	e.WorkspaceCheckpointTransport = func(ctx context.Context, r domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
		lastReq = req
		return domain.RunnerWorkspaceResponse{Status: http.StatusConflict, Code: domain.WorkspaceErrorImagePrepare, Error: failMsg}, nil
	}

	// Engine helper returns exact message, writes exact failure run event.
	err := e.ensureMicrosandboxImageBeforeEnvironment(context.Background(), run, "n1")
	if err == nil || err.Error() != failMsg {
		t.Fatalf("expected exact failure text %q, got %v", failMsg, err)
	}
	stored, _ := store.RunState(run.ID)
	foundFailEvent := false
	for _, ev := range stored.Events {
		if ev.Type == "workspace.msb_import.failed" || ev.Type == "workspace.msb_build.failed" {
			if ev.Message != failMsg {
				t.Fatalf("run event message mismatch: %q want %q", ev.Message, failMsg)
			}
			foundFailEvent = true
		}
	}
	if !foundFailEvent {
		t.Fatal("expected .failed run event for prepare_image failure")
	}

	// Transport whitelist accepts prepare_image via /internal/workspace-checkpoint and prepares from frozen Sandbox.
	transportCalled := false
	e.WorkspaceCheckpointTransport = func(ctx context.Context, r domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
		transportCalled = true
		lastReq = req
		return domain.RunnerWorkspaceResponse{Status: http.StatusOK, Payload: mustJSON(t, runtime.ImagePrepareResult{ImageRef: "agentflow-msb-img-1:latest", Driver: domain.SandboxDriverMicrosandbox})}, nil
	}
	body, _ := json.Marshal(domain.RunnerWorkspaceRequest{RunID: run.ID, Operation: domain.RunnerWorkspaceOperationPrepareImage})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/internal/workspace-checkpoint", strings.NewReader(string(body)))
	req.Header.Set(controlTokenHeader, "test-msb-token")
	e.HandleWorkspaceCheckpoint(rec, req)
	if rec.Code != http.StatusOK || !transportCalled {
		t.Fatalf("prepare_image rejected by transport whitelist: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if lastReq.Operation != domain.RunnerWorkspaceOperationPrepareImage || lastReq.Sandbox == nil || lastReq.Sandbox.Dockerfile == nil || !strings.Contains(lastReq.Sandbox.Dockerfile.Content, "COPY ctx/a.txt") {
		t.Fatalf("forwarded prepare_image must carry frozen Sandbox spec: %+v", lastReq)
	}
	if lastReq.RefreshCleanRepositories {
		t.Fatal("prepare_image must never request RefreshCleanRepositories")
	}
}

func TestMicrosandboxLocalPrepareBridgeAndSkipOnCachedEnvironment(t *testing.T) {
	// Hermetic CLI harness (python3 scripts in PATH) running real Manager.PrepareMicrosandboxImage.
	stateDir := setupFakeDockerAndMSBCLI(t, "linux/amd64")
	e, store := newRecoveryEngine(t)
	spec := msbFrozenSpec("FROM alpine:3.20\nCOPY ctx/a.txt /a\n")
	run := domain.Run{
		ID: "local-msb-run", Kind: domain.RunKindWorkspace, Status: "waiting",
		WorkflowSnapshot: domain.WorkflowDefinition{ID: domain.ConversationWorkspaceWorkflowID, SandboxSnapshot: spec},
		ExecutionContext: domain.TelemetryContext{ProjectID: "p1"},
	}
	if err := store.PutRun(run); err != nil {
		t.Fatal(err)
	}

	// First acquireConversationEnvironment prepares target (build + load happen) before AcquireRunIn fail-closed.
	_, err := e.acquireConversationEnvironment(context.Background(), run)
	if err == nil || !strings.Contains(err.Error(), "microsandbox") {
		t.Fatalf("expected FR-008 fail-closed from createDriverSandbox (untouched), got %v", err)
	}
	counts1 := readFakeCLICounts(t, stateDir)
	if counts1.build != 1 || counts1.load != 1 {
		t.Fatalf("expected 1 build and 1 msb load before env creation, got %+v", counts1)
	}
	// No intermediate tmp tag left and target present in fake msb state -> reused by next acquire (even after runEnvs cleared).
	e.runEnvMu.Lock()
	delete(e.runEnvs, run.ID)
	e.runEnvMu.Unlock()
	_, _ = e.acquireConversationEnvironment(context.Background(), run)
	counts2 := readFakeCLICounts(t, stateDir)
	if counts2.build != 1 || counts2.load != 1 {
		t.Fatalf("second local preparation must hit target cache without build/load: %+v", counts2)
	}
	if counts2.dockerRMTmp < 1 {
		t.Fatal("expected intermediate docker tag cleanup recorded")
	}

	// Pre-existing runEnvs entry skips preparation entirely.
	env := &runEnvironment{sandbox: &engineStubSandbox{id: "existing"}}
	e.runEnvMu.Lock()
	e.runEnvs[run.ID] = env
	e.runEnvMu.Unlock()
	gotEnv, err := e.acquireConversationEnvironment(context.Background(), run)
	if err != nil || gotEnv != env {
		t.Fatalf("expected existing runEnvironment reused without error: %v", err)
	}
	counts3 := readFakeCLICounts(t, stateDir)
	if counts3.build != 1 || counts3.load != 1 {
		t.Fatal("reusing running environment must not prepare image again")
	}
}

type engineStubSandbox struct{ id string }

func (s *engineStubSandbox) ID() string        { return s.id }
func (s *engineStubSandbox) Workspace() string { return "/tmp" }
func (s *engineStubSandbox) Exec(context.Context, runtime.CommandSpec, runtime.EventSink) (string, error) {
	return "", nil
}
func (s *engineStubSandbox) Close(context.Context) error { return nil }

func TestMicrosandboxLocalFailureNeverAcquiresEnvironment(t *testing.T) {
	stateDir := setupFakeDockerAndMSBCLI(t, "linux/amd64")
	os.WriteFile(filepath.Join(stateDir, "FAIL_LOAD"), []byte("1"), 0o644)
	e, store := newRecoveryEngine(t)
	spec := msbFrozenSpec("FROM alpine:3.20\n")
	run := domain.Run{
		ID: "local-msb-fail", Kind: domain.RunKindWorkspace, Status: "waiting",
		WorkflowSnapshot: domain.WorkflowDefinition{ID: domain.ConversationWorkspaceWorkflowID, SandboxSnapshot: spec},
		ExecutionContext: domain.TelemetryContext{ProjectID: "p1"},
	}
	if err := store.PutRun(run); err != nil {
		t.Fatal(err)
	}
	_, err := e.acquireConversationEnvironment(context.Background(), run)
	if err == nil || !strings.Contains(err.Error(), "导入 Microsandbox 镜像失败") {
		t.Fatalf("expected unified import error before AcquireRunIn, got %v", err)
	}
	counts := readFakeCLICounts(t, stateDir)
	if counts.build != 1 || counts.load != 1 {
		t.Fatalf("expected 1 build and 1 failed load, got %+v", counts)
	}
	if counts.sandboxOpen != 0 {
		t.Fatal("sandbox container must not be opened on image import failure")
	}
	if counts.tmpTagRemaining != 0 {
		t.Fatalf("tmp tag not cleaned on import failure: %d remaining", counts.tmpTagRemaining)
	}
	// Run event must carry exact failure string (AC-16).
	stored, _ := store.RunState(run.ID)
	failMsg := ""
	for _, ev := range stored.Events {
		if ev.Type == "workspace.msb_import.failed" {
			failMsg = ev.Message
		}
	}
	if failMsg != err.Error() {
		t.Fatalf("conversation error and run event text differ: %q vs %q", err.Error(), failMsg)
	}
}

func TestMicrosandboxRetryFrozenVsNewRunRecipeAC20(t *testing.T) {
	e, store := newRecoveryEngine(t)
	prof := domain.SandboxProfile{ID: "msb-retry", Name: "MSB", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.18\n", Files: map[string]string{"v.txt": "old"}}}
	if err := store.PutSandbox(prof); err != nil {
		t.Fatal(err)
	}
	runner := domain.Runner{ID: "r-retry-msb", OS: "linux", Arch: "amd64", RunnerVersion: domain.RunnerVersionMicrosandboxImagePrep, Status: domain.RunnerStatusOnline}
	_ = store.PutRunner(runner)
	snap := domain.RunnerSandbox(prof)
	run := domain.Run{
		ID: "run-retry-msb", Status: "failed",
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf", SandboxSnapshot: snap},
		ExecutionContext: domain.TelemetryContext{ProjectID: "p1", ExecutionMode: domain.ExecutionModeRunner, ExecutionRunnerID: runner.ID, RunnerWorkspaceLayout: domain.RunnerWorkspaceLayoutShared},
	}
	if err := store.PutRun(run); err != nil {
		t.Fatal(err)
	}
	// Modify source asset Dockerfile afterwards.
	prof.Dockerfile.Content = "FROM alpine:3.21\n"
	prof.Dockerfile.Files["v.txt"] = "new"
	if err := store.PutSandbox(prof); err != nil {
		t.Fatal(err)
	}
	// Original run's request keeps frozen recipe.
	req, err := e.preparedWorkspaceRequest(run, domain.RunnerWorkspaceRequest{Operation: domain.RunnerWorkspaceOperationPrepareImage})
	if err != nil {
		t.Fatal(err)
	}
	recipeOld := runtime.MicrosandboxRecipeFromSpec(req.Sandbox)
	if !strings.Contains(recipeOld.Content, "3.18") || recipeOld.Files["v.txt"] != "old" {
		t.Fatalf("original run must keep frozen recipe: %+v", recipeOld)
	}
	// New run snapshot uses latest profile recipe -> different key.
	newSnap := domain.RunnerSandbox(prof)
	runNew := run
	runNew.ID = "run-new-msb"
	runNew.WorkflowSnapshot = domain.WorkflowDefinition{ID: "wf", SandboxSnapshot: newSnap}
	reqNew, err := e.preparedWorkspaceRequest(runNew, domain.RunnerWorkspaceRequest{Operation: domain.RunnerWorkspaceOperationPrepareImage})
	if err != nil {
		t.Fatal(err)
	}
	recipeNew := runtime.MicrosandboxRecipeFromSpec(reqNew.Sandbox)
	if !strings.Contains(recipeNew.Content, "3.21") || recipeNew.Files["v.txt"] != "new" {
		t.Fatalf("new run must use updated recipe: %+v", recipeNew)
	}
	if runtime.MicrosandboxTargetSpec(recipeOld, "linux/amd64").Ref == runtime.MicrosandboxTargetSpec(recipeNew, "linux/amd64").Ref {
		t.Fatal("old and new recipe must have different target refs")
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func indexOfString(list []string, want string) int {
	for i, s := range list {
		if s == want {
			return i
		}
	}
	return -1
}


func TestMSBBridgeIgnoresDockerProgressAC21(t *testing.T) {
	e, store := newRecoveryEngine(t)
	run := domain.Run{ID: "docker-no-msb-events", Status: "running"}
	if err := store.PutRun(run); err != nil {
		t.Fatal(err)
	}
	ctx, _, q := e.bridgeMSBImageProgress(context.Background(), run.ID, "n1")
	obs := runtime.DockerBuildProgressObserver(ctx)
	obs(domain.WorkspaceImageBuildProgress{ID: "d1", Step: "准备基础镜像"})
	obs(domain.WorkspaceImageBuildProgress{ID: "d1", Done: true})
	q.closeAndDrain()
	stored, _ := store.RunState(run.ID)
	for _, ev := range stored.Events {
		if strings.HasPrefix(ev.Type, "workspace.msb_") {
			t.Fatalf("Docker progress must never produce msb events: %+v", ev)
		}
	}
}
