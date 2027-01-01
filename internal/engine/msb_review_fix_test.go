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

// S1: bridgeMSBImageProgress must forward updates to the existing observer
// (chat session.Notify via withAssistantDockerBuildProgress) in addition to
// writing run events/telemetry.
func TestMSBBridgeForwardsToExistingObserver(t *testing.T) {
	e, store := newRecoveryEngine(t)
	run := domain.Run{ID: "bridge-fwd-run", Status: "running"}
	if err := store.PutRun(run); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var prev []domain.WorkspaceImageBuildProgress
	ctx := runtime.WithDockerBuildProgress(context.Background(), func(u domain.WorkspaceImageBuildProgress) {
		mu.Lock()
		prev = append(prev, u)
		mu.Unlock()
	})
	wrapped, _, q := e.bridgeMSBImageProgress(ctx, run.ID, "n1")
	obs := runtime.DockerBuildProgressObserver(wrapped)
	obs(domain.WorkspaceImageBuildProgress{ID: "b1", Step: "本地构建镜像", Tool: "workspace_image_prepare"})
	obs(domain.WorkspaceImageBuildProgress{ID: "i1", Step: "导入 Microsandbox 镜像", Tool: "workspace_image_prepare"})
	q.closeAndDrain()
	mu.Lock()
	defer mu.Unlock()
	if len(prev) != 2 || prev[0].Step != "本地构建镜像" || prev[1].Step != "导入 Microsandbox 镜像" {
		t.Fatalf("previous progress observer not forwarded to: %+v", prev)
	}
}

// S5 + S1: remote conversation Prepare path uses a single Prepare RPC (no extra
// prepare_image RPC before checking reusable running sandbox on Runner), and
// streams chat progress + msb run events from that Prepare RPC.
func TestConversationRemotePrepareSingleRPCProgressAC15AndAC01(t *testing.T) {
	e, store := newRecoveryEngine(t)
	run := setupMSBRunnerRun(t, e, store, "conv-remote-msb", domain.RunnerVersionMicrosandboxImagePrep)
	var ops []string
	e.WorkspaceCheckpointTransport = func(ctx context.Context, r domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
		ops = append(ops, req.Operation)
		obs := runtime.DockerBuildProgressObserver(ctx)
		if obs != nil {
			obs(domain.WorkspaceImageBuildProgress{ID: "b", Step: "本地构建镜像", Tool: "workspace_image_prepare"})
			obs(domain.WorkspaceImageBuildProgress{ID: "i", Step: "导入 Microsandbox 镜像", Tool: "workspace_image_prepare"})
		}
		return domain.RunnerWorkspaceResponse{Status: 200, Payload: mustJSON(t, runtime.WorkspacePreparationStatus{Status: "ready"})}, nil
	}
	var chatProgress []string
	ctx := runtime.WithDockerBuildProgress(context.Background(), func(u domain.WorkspaceImageBuildProgress) {
		chatProgress = append(chatProgress, u.Step)
	})
	_, err := e.remoteWorkspacePreparation(ctx, run, domain.RunnerWorkspaceOperationPrepare)
	if err != nil {
		t.Fatal(err)
	}
	prepImageCount, prepCount := 0, 0
	for _, op := range ops {
		if op == domain.RunnerWorkspaceOperationPrepareImage {
			prepImageCount++
		}
		if op == domain.RunnerWorkspaceOperationPrepare {
			prepCount++
		}
	}
	if prepCount != 1 || prepImageCount != 0 {
		t.Fatalf("remote conversation prepare should send one Prepare RPC and no pre-PrepareImage RPC, got ops=%v", ops)
	}
	joined := strings.Join(chatProgress, ",")
	if !strings.Contains(joined, "本地构建镜像") || !strings.Contains(joined, "导入 Microsandbox 镜像") {
		t.Fatalf("chat observer did not receive real build/import steps: %v", chatProgress)
	}
	stored, _ := store.RunState(run.ID)
	hasBuildEv, hasImportEv := false, false
	for _, ev := range stored.Events {
		if ev.Type == "workspace.msb_build.started" {
			hasBuildEv = true
		}
		if ev.Type == "workspace.msb_import.started" {
			hasImportEv = true
		}
	}
	if !hasBuildEv || !hasImportEv {
		t.Fatalf("missing msb stage run events from Prepare progress: %+v", stored.Events)
	}
}

// S3: pre-build-stage build errors (state dir is a regular file) must emit
// workspace.msb_build.failed, never msb_import.failed.
func TestLocalPreBuildFailureEmitsBuildFailedEventAC16(t *testing.T) {
	fakeDir := filepath.Join(t.TempDir(), "msb-state-blocked")
	if err := os.MkdirAll(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Find Manager root and create <root>/.locks/msb-images as a regular file.
	e, store := newRecoveryEngine(t)
	root := e.sandboxes.Root()
	if err := os.MkdirAll(filepath.Join(root, ".locks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".locks", "msb-images"), []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := msbFrozenSpec("FROM alpine\n")
	run := domain.Run{
		ID: "local-prebuild-fail", Kind: domain.RunKindWorkspace, Status: "waiting",
		WorkflowSnapshot: domain.WorkflowDefinition{ID: domain.ConversationWorkspaceWorkflowID, SandboxSnapshot: spec},
		ExecutionContext: domain.TelemetryContext{ProjectID: "p1"},
	}
	if err := store.PutRun(run); err != nil {
		t.Fatal(err)
	}
	err := e.prepareLocalMicrosandboxImage(context.Background(), run.ID, runtime.MicrosandboxRecipeFromSpec(spec))
	if err == nil {
		t.Fatal("expected build stage error")
	}
	stored, _ := store.RunState(run.ID)
	foundBuildFailed := false
	for _, ev := range stored.Events {
		if ev.Type == "workspace.msb_import.failed" {
			t.Fatalf("must not record msb_import.failed for pre-build failure: %+v", ev)
		}
		if ev.Type == "workspace.msb_build.failed" {
			if ev.Message != err.Error() {
				t.Fatalf("event message %q != returned error %q", ev.Message, err.Error())
			}
			foundBuildFailed = true
		}
	}
	if !foundBuildFailed {
		t.Fatalf("expected workspace.msb_build.failed event, got events=%v err=%v", stored.Events, err)
	}
}

// S3 remote: structured stage from Runner error payload maps failure event key.
func TestRemotePrepareImageErrorUsesPayloadStage(t *testing.T) {
	e, store := newRecoveryEngine(t)
	run := setupMSBRunnerRun(t, e, store, "remote-payload-stage", domain.RunnerVersionMicrosandboxImagePrep)
	msg := (&runtime.MicrosandboxImageError{Stage: "build", SubStage: "instruction", Reason: "写入构建上下文失败"}).Error()
	payload, _ := json.Marshal(map[string]string{"stage": "build"})
	e.WorkspaceCheckpointTransport = func(ctx context.Context, r domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
		return domain.RunnerWorkspaceResponse{Status: 409, Code: domain.WorkspaceErrorImagePrepare, Error: msg, Payload: payload}, nil
	}
	err := e.ensureMicrosandboxImageBeforeEnvironment(context.Background(), run, "n1")
	if err == nil || err.Error() != msg {
		t.Fatalf("expected exact error, got %v", err)
	}
	stored, _ := store.RunState(run.ID)
	for _, ev := range stored.Events {
		if ev.Type == "workspace.msb_import.failed" {
			t.Fatalf("stage=build error must not emit msb_import.failed")
		}
	}
}

// Spec finding (round 3 review): when Prepare RPC fails at image preparation
// (structured Code + payload stage) before progress is observed (e.g. lock
// failure or HTTP forwarding hop dropping progress), failure run event must
// still be emitted with exact stage. Plain git/checkout failures must not emit.
func TestRequestWorkspacePrepareRPCImageFailureWithoutProgressEmitsStageEvent(t *testing.T) {
	e, store := newRecoveryEngine(t)
	run := setupMSBRunnerRun(t, e, store, "prepare-noprog-msb", domain.RunnerVersionMicrosandboxImagePrep)
	msg := "本地构建镜像失败（基础镜像拉取）：锁文件目录不可写"
	payload, _ := json.Marshal(map[string]string{"stage": "build"})
	e.WorkspaceCheckpointTransport = func(ctx context.Context, r domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
		return domain.RunnerWorkspaceResponse{Status: 409, Code: domain.WorkspaceErrorImagePrepare, Error: msg, Payload: payload}, nil
	}
	req, err := e.preparedWorkspaceRequest(run, domain.RunnerWorkspaceRequest{RunID: run.ID, Operation: domain.RunnerWorkspaceOperationPrepare})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.requestWorkspacePrepareRPC(context.Background(), run, req)
	if err != nil {
		t.Fatalf("transport returned error envelope without Go error, got %v", err)
	}
	stored, _ := store.RunState(run.ID)
	buildFailed, importFailed := 0, 0
	for _, ev := range stored.Events {
		if ev.Type == "workspace.msb_build.failed" {
			buildFailed++
			if ev.Message != msg {
				t.Fatalf("event message %q != %q", ev.Message, msg)
			}
		}
		if ev.Type == "workspace.msb_import.failed" {
			importFailed++
		}
	}
	if buildFailed != 1 || importFailed != 0 {
		t.Fatalf("expected exactly 1 msb_build.failed and 0 msb_import.failed, got build=%d import=%d", buildFailed, importFailed)
	}

	// Non-image Prepare failure (no image-prepare Code, no progress) must not emit msb failure events.
	e.WorkspaceCheckpointTransport = func(ctx context.Context, r domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
		return domain.RunnerWorkspaceResponse{Status: 400, Error: "prepare workspace repositories: git checkout failed"}, nil
	}
	_, err = e.requestWorkspacePrepareRPC(context.Background(), run, req)
	if err != nil {
		t.Fatalf("unexpected transport err: %v", err)
	}
	stored2, _ := store.RunState(run.ID)
	for _, ev := range stored2.Events[len(stored.Events):] {
		if ev.Type == "workspace.msb_build.failed" || ev.Type == "workspace.msb_import.failed" {
			t.Fatalf("non-image Prepare failure must not emit image failed events: %+v", ev)
		}
	}
}

// Round-3 review F-1 (AC-16): when build + import both completed and a later
// non-image workspace step fails (e.g. git clone auth error, no Code/Payload),
// must NOT emit workspace.msb_*failed run events or sandbox.image.* error telemetry.
func TestRequestWorkspacePrepareRPCNoImageFailureAfterImageStagesDoneAC16(t *testing.T) {
	e, store := newRecoveryEngine(t)
	run := setupMSBRunnerRun(t, e, store, "prepare-post-image-fail", domain.RunnerVersionMicrosandboxImagePrep)
	msg := "克隆仓库失败：authentication required"
	e.WorkspaceCheckpointTransport = func(ctx context.Context, r domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
		obs := runtime.DockerBuildProgressObserver(ctx)
		obs(domain.WorkspaceImageBuildProgress{ID: "b", Step: "本地构建镜像", Tool: runtime.MSBProgressTool})
		obs(domain.WorkspaceImageBuildProgress{ID: "b", Done: true, Tool: runtime.MSBProgressTool})
		obs(domain.WorkspaceImageBuildProgress{ID: "i", Step: "导入 Microsandbox 镜像", Tool: runtime.MSBProgressTool})
		obs(domain.WorkspaceImageBuildProgress{ID: "i", Done: true, Tool: runtime.MSBProgressTool})
		return domain.RunnerWorkspaceResponse{Status: 400, Error: msg}, nil
	}
	req, err := e.preparedWorkspaceRequest(run, domain.RunnerWorkspaceRequest{RunID: run.ID, Operation: domain.RunnerWorkspaceOperationPrepare})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := store.RunState(run.ID)
	_, err = e.requestWorkspacePrepareRPC(context.Background(), run, req)
	if err != nil {
		t.Fatalf("transport envelope without Go error, got %v", err)
	}
	stored, _ := store.RunState(run.ID)
	newEvents := stored.Events[len(before.Events):]
	buildDone, importDone := 0, 0
	for _, ev := range newEvents {
		switch ev.Type {
		case "workspace.msb_build.completed":
			buildDone++
		case "workspace.msb_import.completed":
			importDone++
		case "workspace.msb_build.failed", "workspace.msb_import.failed":
			t.Fatalf("non-image failure after image stages completed must not emit %s: %+v", ev.Type, ev)
		}
	}
	if buildDone != 1 || importDone != 1 {
		t.Fatalf("expected 1 build completed and 1 import completed event, got %d/%d: %+v", buildDone, importDone, newEvents)
	}
}

// Companion boundary: generic Prepare failure without structured image Code still
// emits the failing image stage when that stage started and has NOT completed.
func TestRequestWorkspacePrepareRPCIncompleteImageStageGenericErrorAC16(t *testing.T) {
	for _, tc := range []struct {
		name       string
		updates    []domain.WorkspaceImageBuildProgress
		wantFailed string
	}{
		{
			name:       "build in progress",
			updates:    []domain.WorkspaceImageBuildProgress{{ID: "b", Step: "本地构建镜像", Tool: runtime.MSBProgressTool}},
			wantFailed: "workspace.msb_build.failed",
		},
		{
			name: "import in progress",
			updates: []domain.WorkspaceImageBuildProgress{
				{ID: "b", Step: "本地构建镜像", Tool: runtime.MSBProgressTool},
				{ID: "b", Done: true, Tool: runtime.MSBProgressTool},
				{ID: "i", Step: "导入 Microsandbox 镜像", Tool: runtime.MSBProgressTool},
			},
			wantFailed: "workspace.msb_import.failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, store := newRecoveryEngine(t)
			run := setupMSBRunnerRun(t, e, store, "prepare-incomplete-"+tc.name, domain.RunnerVersionMicrosandboxImagePrep)
			msg := "runner connection lost"
			e.WorkspaceCheckpointTransport = func(ctx context.Context, r domain.Run, req domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
				obs := runtime.DockerBuildProgressObserver(ctx)
				for _, u := range tc.updates {
					obs(u)
				}
				return domain.RunnerWorkspaceResponse{Status: 503, Error: msg}, nil
			}
			req, err := e.preparedWorkspaceRequest(run, domain.RunnerWorkspaceRequest{RunID: run.ID, Operation: domain.RunnerWorkspaceOperationPrepare})
			if err != nil {
				t.Fatal(err)
			}
			_, _ = e.requestWorkspacePrepareRPC(context.Background(), run, req)
			stored, _ := store.RunState(run.ID)
			failed := 0
			for _, ev := range stored.Events {
				if ev.Type == "workspace.msb_build.failed" || ev.Type == "workspace.msb_import.failed" {
					if ev.Type != tc.wantFailed || ev.Message != msg {
						t.Fatalf("unexpected failure event %+v, want %s %q", ev, tc.wantFailed, msg)
					}
					failed++
				}
			}
			if failed != 1 {
				t.Fatalf("expected exactly 1 %s event, got %d", tc.wantFailed, failed)
			}
		})
	}
}

// Round-3 review F-6: HandleWorkspaceCheckpoint fallback prepare_image path must
// bridge stage progress to run events rather than calling Manager without observer.
func TestHandleWorkspaceCheckpointPrepareImageFallbackBridgesProgress(t *testing.T) {
	setupFakeDockerAndMSBCLI(t, "linux/amd64")
	e, store := newRecoveryEngine(t)
	e.controlToken = "test-msb-token"
	spec := msbFrozenSpec("FROM alpine:3.20\nCOPY ctx/a.txt /a\n")
	run := domain.Run{
		ID: "local-fallback-prepare-image", Kind: domain.RunKindWorkspace, Status: "waiting",
		WorkflowSnapshot: domain.WorkflowDefinition{ID: domain.ConversationWorkspaceWorkflowID, SandboxSnapshot: spec},
		ExecutionContext: domain.TelemetryContext{ProjectID: "p1"},
	}
	if err := store.PutRun(run); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(domain.RunnerWorkspaceRequest{RunID: run.ID, Operation: domain.RunnerWorkspaceOperationPrepareImage})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/internal/workspace-checkpoint", strings.NewReader(string(body)))
	req.Header.Set(controlTokenHeader, "test-msb-token")
	e.HandleWorkspaceCheckpoint(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	stored, _ := store.RunState(run.ID)
	hasBuildStart, hasImportStart := false, false
	for _, ev := range stored.Events {
		if ev.Type == "workspace.msb_build.started" {
			hasBuildStart = true
		}
		if ev.Type == "workspace.msb_import.started" {
			hasImportStart = true
		}
	}
	if !hasBuildStart || !hasImportStart {
		t.Fatalf("fallback prepare_image must bridge build and import progress to run events, got %+v", stored.Events)
	}
}
