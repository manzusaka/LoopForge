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
	origOpen := openRemoteSandboxForTask
	defer func() { openRemoteSandboxForTask = origOpen }()

	t.Run("docker and native never call preparer", func(t *testing.T) {
		d := &Daemon{}
		openCalls := 0
		openRemoteSandboxForTask = func(ctx context.Context, id, ws string, p domain.SandboxProfile, r runtime.SandboxRequirements, res runtime.SandboxResources) (runtime.Sandbox, error) {
			openCalls++
			return &msbStubSandbox{id: id}, nil
		}
		prepCalls := 0
		d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			prepCalls++
			return runtime.ImagePrepareResult{}, nil
		}
		for _, drv := range []string{domain.SandboxDriverDocker, domain.SandboxDriverNative} {
			task := msbTestRunnerTask("runs/r/ws")
			task.Sandbox.Profile.Driver = drv
			task.ID = "t-" + drv
			task.RunID = "run-" + drv
			sb, rel, err := d.acquireTaskSandbox(context.Background(), task)
			if err != nil {
				t.Fatal(err)
			}
			rel()
			_ = sb
		}
		if prepCalls != 0 || openCalls != 2 {
			t.Fatalf("Docker/Native should skip msb preparer: prep=%d open=%d", prepCalls, openCalls)
		}
	})

	t.Run("reused running sandbox skips preparer", func(t *testing.T) {
		d := &Daemon{}
		openCalls, prepCalls := 0, 0
		openRemoteSandboxForTask = func(ctx context.Context, id, ws string, p domain.SandboxProfile, r runtime.SandboxRequirements, res runtime.SandboxResources) (runtime.Sandbox, error) {
			openCalls++
			return &msbStubSandbox{id: id}, nil
		}
		d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			prepCalls++
			return runtime.ImagePrepareResult{}, nil
		}
		task := msbTestRunnerTask("runs/shared/ws")
		task.Workspace = "runs/shared/workspace"
		// First acquisition creates sandbox and prepares once.
		sb1, rel1, err := d.acquireTaskSandbox(context.Background(), task)
		if err != nil {
			t.Fatal(err)
		}
		rel1()
		// Second acquisition reuses entry.sandbox -> no additional prep or open.
		sb2, rel2, err := d.acquireTaskSandbox(context.Background(), task)
		if err != nil || sb1 != sb2 {
			t.Fatalf("expected same running sandbox reused: %v", err)
		}
		rel2()
		if prepCalls != 1 || openCalls != 1 {
			t.Fatalf("expected prep=1 open=1 for create+reuse, got prep=%d open=%d", prepCalls, openCalls)
		}
		d.closeAllRunSandboxes(context.Background())
	})

	t.Run("microsandbox new non-shared sandbox prepares before OpenRemoteSandbox and fails closed", func(t *testing.T) {
		d := &Daemon{cfg: Config{DisableRunSandboxReuse: true, DefaultWorkspaceRoot: t.TempDir()}}
		order := []string{}
		openCalls := 0
		openRemoteSandboxForTask = func(ctx context.Context, id, ws string, p domain.SandboxProfile, r runtime.SandboxRequirements, res runtime.SandboxResources) (runtime.Sandbox, error) {
			openCalls++
			order = append(order, "open")
			return &msbStubSandbox{id: id}, nil
		}
		d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			order = append(order, "prepare")
			return runtime.ImagePrepareResult{ImageRef: "agentflow-msb-img-1:latest"}, nil
		}
		task := msbTestRunnerTask("runs/r1/ws")
		sb, rel, err := d.acquireTaskSandbox(context.Background(), task)
		if err != nil {
			t.Fatal(err)
		}
		rel()
		_ = sb
		if len(order) != 2 || order[0] != "prepare" || order[1] != "open" {
			t.Fatalf("prepare must run before OpenRemoteSandbox: %v", order)
		}

		// Preparation failure -> OpenRemoteSandbox never called.
		openCalls = 0
		d.prepareMicrosandboxImageFn = func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
			return runtime.ImagePrepareResult{}, &runtime.MicrosandboxImageError{Stage: "import", Reason: "boom", ExitCode: 3, HasExitCode: true}
		}
		_, _, err = d.acquireTaskSandbox(context.Background(), task)
		if err == nil || openCalls != 0 {
			t.Fatalf("expected failure and no OpenRemoteSandbox call, err=%v openCalls=%d", err, openCalls)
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
	req := CompleteRequest{}
	applyCompleteExitCode(&req, imgRes)
	if req.ExitCode != nil {
		t.Fatal("Microsandbox image failure must keep CompleteRequest.ExitCode nil")
	}
	succ := CompleteRequest{}
	applyCompleteExitCode(&succ, execResult{status: domain.RunnerTaskSuccess, exitCode: 0})
	if succ.ExitCode == nil || *succ.ExitCode != 0 {
		t.Fatal("Success must preserve ExitCode=0 behavior")
	}
	failOld := CompleteRequest{}
	applyCompleteExitCode(&failOld, execResult{status: domain.RunnerTaskFailed, exitCode: 23})
	if failOld.ExitCode == nil || *failOld.ExitCode != 23 {
		t.Fatal("ordinary task failure must preserve ExitCode reporting")
	}
	// Simulate runner_dispatch.go formatting with nil ExitCode: (exit N) appears once, no (exit 0).
	finalMsg := imgRes.errMsg
	if !strings.Contains(finalMsg, "(exit 7)") || strings.Count(finalMsg, "(exit ") != 1 {
		t.Fatalf("dispatch-equivalent error text bad: %s", finalMsg)
	}
}

func TestDaemonMSBImagePreparerLazyAndRecipeGuards(t *testing.T) {
	d := &Daemon{cfg: Config{DefaultWorkspaceRoot: t.TempDir()}}
	p1 := d.msbImagePreparer()
	if p1 == nil || d.msbImagePreparer() != p1 {
		t.Fatal("msbImagePreparer must lazily return singleton")
	}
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
}
