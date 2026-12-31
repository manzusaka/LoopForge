package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

type msbStubSandbox struct{ id string }

func (s *msbStubSandbox) ID() string        { return s.id }
func (s *msbStubSandbox) Workspace() string { return "/tmp/stub" }
func (s *msbStubSandbox) Exec(context.Context, runtime.CommandSpec, runtime.EventSink) (string, error) {
	return "", nil
}
func (s *msbStubSandbox) Close(context.Context) error { return nil }

func msbTestRunnerTask(dir string) domain.RunnerTask {
	return domain.RunnerTask{
		ID: "task-msb-1", RunID: "run-msb-1", Workspace: dir, Provider: "terminal",
		Sandbox: &domain.RunnerSandboxSpec{
			Profile: domain.SandboxProfile{ID: "msb", Driver: domain.SandboxDriverMicrosandbox, Environment: map[string]string{"A": "1"}},
			Dockerfile: &domain.DockerfileDefinition{
				Content: "FROM alpine:3.20\n", Files: map[string]string{"a.txt": "hello"},
			},
		},
	}
}

func TestPrepareImageWorkspaceOperationNoCheckoutAndFrozenRecipe(t *testing.T) {
	d := &Daemon{cfg: Config{DefaultWorkspaceRoot: filepath.Join(t.TempDir(), "not-created")}}
	calls := 0
	d.prepareMicrosandboxImageFn = func(ctx context.Context, req runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
		calls++
		if req.Driver != domain.SandboxDriverMicrosandbox || req.Dockerfile.Content != "FROM frozen\n" || req.Dockerfile.Files["k"] != "v" {
			t.Fatalf("unexpected recipe in prepare_image: %+v", req)
		}
		if obs := runtime.DockerBuildProgressObserver(ctx); obs != nil {
			obs(domain.WorkspaceImageBuildProgress{ID: "x", Step: "本地构建镜像", Tool: "workspace_image_prepare"})
		}
		return runtime.ImagePrepareResult{Driver: req.Driver, ImageRef: "agentflow-msb-img-abc:latest", TargetPlatform: "linux/amd64", Reused: false}, nil
	}
	spec := &domain.RunnerSandboxSpec{
		Profile:    domain.SandboxProfile{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM legacy-must-not-win\n"}},
		Dockerfile: &domain.DockerfileDefinition{Content: "FROM frozen\n", Files: map[string]string{"k": "v"}},
	}
	var gotProgress []domain.WorkspaceImageBuildProgress
	ctx := runtime.WithDockerBuildProgress(context.Background(), func(u domain.WorkspaceImageBuildProgress) {
		gotProgress = append(gotProgress, u)
	})
	// Workflow nil, non-shared layout, workspace dir nonexistent -> must still succeed without checkout/stat.
	resp := d.readRunnerWorkspace(ctx, domain.RunnerWorkspaceRequest{
		RunID: "run-msb", Operation: domain.RunnerWorkspaceOperationPrepareImage, Sandbox: spec,
	})
	if resp.Error != "" || resp.Status != http.StatusOK || calls != 1 {
		t.Fatalf("prepare_image failed: %+v calls=%d", resp, calls)
	}
	var payload map[string]any
	if err := json.Unmarshal(resp.Payload, &payload); err != nil || payload["imageRef"] != "agentflow-msb-img-abc:latest" {
		t.Fatalf("unexpected payload: %s %v", resp.Payload, err)
	}
	if len(gotProgress) != 1 || gotProgress[0].Tool != "workspace_image_prepare" {
		t.Fatalf("progress not forwarded from prepare_image: %+v", gotProgress)
	}
	// Does not create workspace root on filesystem.
	if _, err := os.Stat(d.cfg.DefaultWorkspaceRoot); !os.IsNotExist(err) {
		t.Fatal("prepare_image must not create user workspace directory")
	}
}

func TestPrepareImageWorkspaceOperationErrorsAndConcurrentCancel(t *testing.T) {
	t.Run("failure code and exact text", func(t *testing.T) {
		d := &Daemon{}
		wantMsg := "导入 Microsandbox 镜像失败：load failed (exit 3)"
		d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			return runtime.ImagePrepareResult{}, &runtime.MicrosandboxImageError{Stage: "import", Reason: "load failed", ExitCode: 3, HasExitCode: true}
		}
		resp := d.readRunnerWorkspace(context.Background(), domain.RunnerWorkspaceRequest{
			RunID: "r1", Operation: domain.RunnerWorkspaceOperationPrepareImage,
			Sandbox: &domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{Driver: domain.SandboxDriverMicrosandbox}, Dockerfile: &domain.DockerfileDefinition{Content: "FROM a\n"}},
		})
		if resp.Error != wantMsg || resp.Code != domain.WorkspaceErrorImagePrepare {
			t.Fatalf("got %+v want %q with code %s", resp, wantMsg, domain.WorkspaceErrorImagePrepare)
		}
	})
	t.Run("cancel code", func(t *testing.T) {
		d := &Daemon{prepareMicrosandboxImageFn: func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			return runtime.ImagePrepareResult{}, context.Canceled
		}}
		resp := d.readRunnerWorkspace(context.Background(), domain.RunnerWorkspaceRequest{
			RunID: "r1", Operation: domain.RunnerWorkspaceOperationPrepareImage,
			Sandbox: &domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{Driver: domain.SandboxDriverMicrosandbox}, Dockerfile: &domain.DockerfileDefinition{Content: "FROM a\n"}},
		})
		if resp.Code != domain.WorkspaceErrorCheckoutCanceled {
			t.Fatalf("expected checkout canceled code, got %+v", resp)
		}
	})
	t.Run("two same-run requests do not fence each other", func(t *testing.T) {
		d := &Daemon{}
		var entered atomic.Int32
		d.prepareMicrosandboxImageFn = func(ctx context.Context, req runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			entered.Add(1)
			select {
			case <-time.After(300 * time.Millisecond):
				return runtime.ImagePrepareResult{ImageRef: "ref-ok"}, nil
			case <-ctx.Done():
				return runtime.ImagePrepareResult{}, ctx.Err()
			}
		}
		ctx1, cancel1 := context.WithCancel(context.Background())
		resps := make([]domain.RunnerWorkspaceResponse, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			resps[0] = d.readRunnerWorkspace(ctx1, domain.RunnerWorkspaceRequest{RunID: "same-run", Operation: domain.RunnerWorkspaceOperationPrepareImage, Sandbox: &domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{Driver: "microsandbox"}, Dockerfile: &domain.DockerfileDefinition{Content: "FROM a\n"}}})
		}()
		go func() {
			defer wg.Done()
			resps[1] = d.readRunnerWorkspace(context.Background(), domain.RunnerWorkspaceRequest{RunID: "same-run", Operation: domain.RunnerWorkspaceOperationPrepareImage, Sandbox: &domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{Driver: "microsandbox"}, Dockerfile: &domain.DockerfileDefinition{Content: "FROM a\n"}}})
		}()
		deadline := time.Now().Add(time.Second)
		for entered.Load() < 2 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		if entered.Load() < 2 {
			t.Fatal("second same-run prepare_image was fenced behind first request")
		}
		cancel1()
		wg.Wait()
		if resps[0].Code != domain.WorkspaceErrorCheckoutCanceled {
			t.Fatalf("first canceled request should map cancel code: %+v", resps[0])
		}
		if resps[1].Error != "" || resps[1].Status != http.StatusOK {
			t.Fatalf("second request should succeed: %+v", resps[1])
		}
	})
}

func TestAcquireTaskSandboxMicrosandboxHookPoints(t *testing.T) {
	t.Run("non-microsandbox drivers never call preparer", func(t *testing.T) {
		d := &Daemon{cfg: Config{DisableRunSandboxReuse: true}}
		prepCalls := 0
		d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			prepCalls++
			return runtime.ImagePrepareResult{}, nil
		}
		for _, drv := range []string{domain.SandboxDriverDocker, domain.SandboxDriverNative, "local"} {
			task := msbTestRunnerTask(filepath.Join(t.TempDir(), "ws"))
			task.Sandbox.Profile.Driver = drv
			task.ID = "t-" + drv
			task.RunID = "run-" + drv
			_, rel, _ := d.acquireTaskSandbox(context.Background(), task)
			if rel != nil {
				rel()
			}
		}
		if prepCalls != 0 {
			t.Fatalf("non-microsandbox drivers should skip msb preparer: prep=%d", prepCalls)
		}
	})

	t.Run("reused running sandbox skips preparer", func(t *testing.T) {
		d := &Daemon{}
		prepCalls := 0
		d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			prepCalls++
			return runtime.ImagePrepareResult{}, nil
		}
		task := msbTestRunnerTask("runs/run-msb-1/workspace")
		requirements, resources := taskSandboxSpec(task)
		key, _, shared := runSandboxKey(task, requirements, resources)
		if !shared {
			t.Fatal("expected shared run sandbox key")
		}
		existing := &msbStubSandbox{id: "already-running"}
		d.runSandboxes = map[string]*runSandbox{key: {runID: task.RunID, sandbox: existing}}
		sb, rel, err := d.acquireTaskSandbox(context.Background(), task)
		if err != nil || sb != existing {
			t.Fatalf("expected running sandbox reused without open, got %v %v", sb, err)
		}
		rel()
		if prepCalls != 0 {
			t.Fatalf("reused running sandbox must not re-prepare image, prepCalls=%d", prepCalls)
		}
	})

	t.Run("microsandbox new sandbox prepares before OpenRemoteSandbox and fails closed", func(t *testing.T) {
		d := &Daemon{cfg: Config{DisableRunSandboxReuse: true, DefaultWorkspaceRoot: t.TempDir()}}
		wsDir := filepath.Join(t.TempDir(), "must-not-exist-before-prepare")
		d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			// OpenRemoteSandbox creates workspace via os.MkdirAll as its first I/O step;
			// workspace must still be absent while preparer is running.
			if _, err := os.Stat(wsDir); !os.IsNotExist(err) {
				t.Errorf("OpenRemoteSandbox ran before image preparation: stat err=%v", err)
			}
			return runtime.ImagePrepareResult{ImageRef: "agentflow-msb-img-1:latest"}, nil
		}
		task := msbTestRunnerTask(wsDir)
		_, _, err := d.acquireTaskSandbox(context.Background(), task)
		// With FR-008 unimplemented, OpenRemoteSandbox is reached only after prepare
		// succeeded and fails closed with unsupported microsandbox driver.
		if err == nil || !strings.Contains(err.Error(), "microsandbox") {
			t.Fatalf("expected post-prepare fail-closed from OpenRemoteSandbox, got %v", err)
		}
		if _, statErr := os.Stat(wsDir); statErr != nil {
			t.Fatalf("OpenRemoteSandbox should have been reached after successful prepare: %v", statErr)
		}

		// Preparation failure -> OpenRemoteSandbox never called (workspace never created).
		wsDir2 := filepath.Join(t.TempDir(), "never-opened")
		d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			return runtime.ImagePrepareResult{}, &runtime.MicrosandboxImageError{Stage: "import", Reason: "boom", ExitCode: 3, HasExitCode: true}
		}
		task2 := msbTestRunnerTask(wsDir2)
		_, _, err = d.acquireTaskSandbox(context.Background(), task2)
		if err == nil || !strings.Contains(err.Error(), "导入 Microsandbox 镜像失败") {
			t.Fatalf("expected prepare failure, got %v", err)
		}
		if _, statErr := os.Stat(wsDir2); !os.IsNotExist(statErr) {
			t.Fatalf("OpenRemoteSandbox must not run when image preparation fails: stat=%v", statErr)
		}
	})

	t.Run("task control cancel signal reaches prepare and preserves canceled result", func(t *testing.T) {
		d := &Daemon{cfg: Config{DisableRunSandboxReuse: true}}
		d.controls = map[string]chan string{}
		d.controls["task-msb-1"] = make(chan string, 1)
		d.controls["task-msb-1"] <- domain.RunnerTaskDesiredCancel
		d.prepareMicrosandboxImageFn = func(ctx context.Context, req runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			select {
			case <-req.TaskControl:
				return runtime.ImagePrepareResult{}, context.Canceled
			case <-ctx.Done():
				return runtime.ImagePrepareResult{}, ctx.Err()
			}
		}
		task := msbTestRunnerTask("runs/r1/ws")
		_, _, err := d.acquireTaskSandbox(context.Background(), task)
		res := sandboxAcquireErrorResult(context.Background(), err)
		if res.status != domain.RunnerTaskCanceled || res.omitExitCode || res.errMsg != "runner stopped" {
			t.Fatalf("expected canceled result, got %+v (err=%v)", res, err)
		}
	})
}

func TestMicrosandboxSandboxErrorResultAndCompleteExitCode(t *testing.T) {
	canceledRes := sandboxAcquireErrorResult(context.Background(), context.Canceled)
	if canceledRes.status != domain.RunnerTaskCanceled || canceledRes.errMsg != "runner stopped" {
		t.Fatalf("canceled result wrong: %+v", canceledRes)
	}
	ctxCanceled, cancel := context.WithCancel(context.Background())
	cancel()
	if r := sandboxAcquireErrorResult(ctxCanceled, errors.New("killed")); r.status != domain.RunnerTaskCanceled {
		t.Fatalf("ctx canceled should map canceled status: %+v", r)
	}
	imgRes := sandboxAcquireErrorResult(context.Background(), &runtime.MicrosandboxImageError{Stage: "build", SubStage: "base_pull", Reason: "pull denied", ExitCode: 7, HasExitCode: true})
	want := "本地构建镜像失败（基础镜像拉取）：pull denied (exit 7)"
	if imgRes.status != domain.RunnerTaskFailed || imgRes.errMsg != want || !imgRes.omitExitCode {
		t.Fatalf("image error result wrong: %+v", imgRes)
	}
	// Ordinary non-image failure must still report its ExitCode (omitExitCode=false).
	ordinaryFail := sandboxAcquireErrorResult(context.Background(), errors.New("exit 23"))
	if ordinaryFail.omitExitCode || ordinaryFail.status != domain.RunnerTaskFailed {
		t.Fatalf("ordinary sandbox failure must keep ExitCode reporting: %+v", ordinaryFail)
	}
	// Simulate runner_dispatch.go formatting with nil ExitCode: (exit N) appears once, no (exit 0).
	finalMsg := imgRes.errMsg
	if !strings.Contains(finalMsg, "(exit 7)") || strings.Count(finalMsg, "(exit ") != 1 {
		t.Fatalf("dispatch-equivalent error text bad: %s", finalMsg)
	}
}

func TestDaemonMSBImagePreparerLazyAndRecipeGuards(t *testing.T) {
	d := &Daemon{cfg: Config{DefaultWorkspaceRoot: t.TempDir()}}
	if _, err := d.prepareMicrosandboxImageForSpec(context.Background(), nil, nil); err == nil {
		t.Fatal("nil spec must be rejected")
	}
	if _, err := d.prepareMicrosandboxImageForSpec(context.Background(), &domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{Driver: "docker"}}, nil); err == nil {
		t.Fatal("non-microsandbox spec must be rejected")
	}
	called := false
	d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
		called = true
		return runtime.ImagePrepareResult{}, nil
	}
	emptyRecipe := &domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{Driver: domain.SandboxDriverMicrosandbox}}
	if _, err := d.prepareMicrosandboxImageForSpec(context.Background(), emptyRecipe, nil); err == nil || called {
		t.Fatal("missing Dockerfile content must be rejected before preparer call")
	}
	legacy := &domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM legacy\n"}}}
	if _, err := d.prepareMicrosandboxImageForSpec(context.Background(), legacy, nil); err != nil || !called {
		t.Fatalf("legacy Profile.Dockerfile must be accepted: %v called=%v", err, called)
	}
	// Fresh daemon without override: lazy init binds the shared real preparer once;
	// verified via PATH msb stub reporting the target already present locally.
	binDir := t.TempDir()
	target := runtime.MicrosandboxTargetSpec(domain.DockerfileDefinition{Content: "FROM alpine\n"}, "linux/amd64")
	msbScript := "#!/bin/sh\nif [ \"$2\" = \"list\" ]; then\n  echo '[\"" + target.Ref + "\"]'\n  exit 0\nfi\nif [ \"$2\" = \"inspect\" ]; then\n  echo '{\"os\":\"linux\",\"architecture\":\"amd64\"}'\n  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(filepath.Join(binDir, "msb"), []byte(msbScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	d2 := &Daemon{cfg: Config{DefaultWorkspaceRoot: t.TempDir()}}
	res, err := d2.prepareMicrosandboxImage(context.Background(), runtime.ImagePrepareRequest{
		Driver: domain.SandboxDriverMicrosandbox, Dockerfile: domain.DockerfileDefinition{Content: "FROM alpine\n"},
	})
	if err != nil || !res.Reused || res.ImageRef != target.Ref || d2.prepareMicrosandboxImageFn == nil {
		t.Fatalf("lazy default preparer must reuse cached target and store bound method: %+v fnNil=%v err=%v", res, d2.prepareMicrosandboxImageFn == nil, err)
	}
}

func TestPrepareWorkspaceImageFailureCarriesStageCodeAndCancelCode(t *testing.T) {
	d := &Daemon{cfg: Config{DefaultWorkspaceRoot: t.TempDir()}}
	spec := &domain.RunnerSandboxSpec{
		Profile:    domain.SandboxProfile{Driver: domain.SandboxDriverMicrosandbox},
		Dockerfile: &domain.DockerfileDefinition{Content: "FROM alpine\n"},
	}
	wf := &domain.WorkflowDefinition{ID: "wf-msb"}
	d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
		return runtime.ImagePrepareResult{}, &runtime.MicrosandboxImageError{Stage: "build", SubStage: "base_pull", Reason: "pull denied", ExitCode: 7, HasExitCode: true}
	}
	resp := d.prepareRunnerWorkspace(context.Background(), filepath.Join(t.TempDir(), "ws"), domain.RunnerWorkspaceRequest{
		RunID: "r-msb-1", Operation: domain.RunnerWorkspaceOperationPrepare,
		WorkspaceLayout: domain.RunnerWorkspaceLayoutShared, Sandbox: spec, Workflow: wf,
	})
	if resp.Code != domain.WorkspaceErrorImagePrepare || resp.Status != http.StatusConflict {
		t.Fatalf("Prepare image failure must carry image-prepare code and 409: %+v", resp)
	}
	var meta map[string]string
	if json.Unmarshal(resp.Payload, &meta) != nil || meta["stage"] != "build" {
		t.Fatalf("Prepare image failure payload must carry stage=build: %s", resp.Payload)
	}
	d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
		return runtime.ImagePrepareResult{}, context.Canceled
	}
	respCancel := d.prepareRunnerWorkspace(context.Background(), filepath.Join(t.TempDir(), "ws2"), domain.RunnerWorkspaceRequest{
		RunID: "r-msb-2", Operation: domain.RunnerWorkspaceOperationPrepare,
		WorkspaceLayout: domain.RunnerWorkspaceLayoutShared, Sandbox: spec, Workflow: wf,
	})
	if respCancel.Code != domain.WorkspaceErrorCheckoutCanceled || respCancel.Status != http.StatusConflict {
		t.Fatalf("Prepare image cancel must carry checkout-canceled code and 409: %+v", respCancel)
	}
}
