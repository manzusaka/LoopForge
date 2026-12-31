package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/procwatch"
)

func newTestMSBPreparer(t *testing.T, root string, fake *fakeImageCommandRunner, goos, goarch string) *MicrosandboxImagePreparer {
	t.Helper()
	p := NewMicrosandboxImagePreparer(root)
	p.runner = fake
	p.goos, p.goarch = goos, goarch
	if tp, err := MicrosandboxTargetPlatform(goos, goarch); err == nil {
		fake.loadPlatform = tp
	}
	return p
}

func readOnlyContextSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMSBPreparerFrozenRecipeNoWorkspacePollution(t *testing.T) {
	fake := newFakeImageCommandRunner()
	root := t.TempDir()
	// Unrelated file inside manager root (outside .locks) must never enter context or be deleted.
	sibling := filepath.Join(root, "user-workspace", "notes.txt")
	os.MkdirAll(filepath.Dir(sibling), 0o755)
	os.WriteFile(sibling, []byte("uncommitted-change"), 0o644)

	frozen := domain.DockerfileDefinition{
		ID: "sb-1", Name: "sb-one",
		Content: "FROM alpine:3.20\nCOPY sub/a.txt /a\n",
		Files:   map[string]string{"sub/a.txt": "frozen-content", "conf/b.json": "{}"},
	}
	p := newTestMSBPreparer(t, root, fake, "linux", "amd64")
	// Source asset mutated after instance freeze; preparer only receives frozen copy.
	frozen.Files["sub/a.txt"] = "frozen-content"
	res, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: frozen})
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	if res.Reused || res.ImageRef == "" {
		t.Fatalf("expected fresh build result, got %+v", res)
	}
	if len(fake.builtContexts) != 1 {
		t.Fatalf("expected 1 build context, got %d", len(fake.builtContexts))
	}
	got := fake.builtContexts[0]
	want := map[string]string{
		"Dockerfile":  "FROM alpine:3.20\nCOPY sub/a.txt /a\n",
		"sub/a.txt":   "frozen-content",
		"conf/b.json": "{}",
	}
	if len(got) != len(want) {
		t.Fatalf("context files mismatch: got %v want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("context file %q = %q, want %q", k, got[k], v)
		}
	}
	if b, _ := os.ReadFile(sibling); string(b) != "uncommitted-change" {
		t.Fatal("user workspace file must not be touched")
	}
	if fake.buildPlatforms[0] != "linux/amd64" {
		t.Fatalf("expected --platform linux/amd64, got %v", fake.buildPlatforms)
	}
}

func TestMSBPreparerRejectsInvalidPathsAndDrivers(t *testing.T) {
	fake := newFakeImageCommandRunner()
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	for _, files := range []map[string]string{
		{"../escape.txt": "x"},
		{"/abs.txt": "x"},
		{"Dockerfile": "overwrite"},
	} {
		_, err := p.Prepare(context.Background(), ImagePrepareRequest{
			Driver:     domain.SandboxDriverMicrosandbox,
			Dockerfile: domain.DockerfileDefinition{Content: "FROM alpine\n", Files: files},
		})
		if err == nil {
			t.Fatalf("expected path error for %v", files)
		}
	}
	for _, drv := range []string{"docker", "native", "local", ""} {
		if _, err := p.Prepare(context.Background(), ImagePrepareRequest{
			Driver: drv, Dockerfile: domain.DockerfileDefinition{Content: "FROM alpine\n"},
		}); err == nil {
			t.Fatalf("driver %q must be rejected by Microsandbox preparer", drv)
		}
	}
	if fake.callCount("docker", "build") != 0 || fake.callCount("msb", "load") != 0 {
		t.Fatal("invalid path or driver must never build/load")
	}
}

func TestMSBPreparerDoesNotUseDockerPresetOrCacheRules(t *testing.T) {
	t.Setenv("AGENTFLOW_ISOLATED_IMAGE", "agentflow-preinstalled:kept")
	fake := newFakeImageCommandRunner()
	// Pre-existing Docker preset, legacy tag and ordinary Docker cache tag.
	for _, tag := range []string{"agentflow-preinstalled:kept", "agentflow-img-deadbeef", "agentflow-cache-abc123"} {
		fake.dockerTags[tag] = "sha256:dockerproduct"
	}
	recipe := domain.DockerfileDefinition{Content: IsolatedDockerfile}
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	res, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: recipe})
	if err != nil {
		t.Fatal(err)
	}
	if fake.callCount("docker", "build") != 1 || fake.callCount("msb", "load") != 1 {
		t.Fatalf("msb must build and load despite preset/cache tags: build=%d load=%d", fake.callCount("docker", "build"), fake.callCount("msb", "load"))
	}
	if !strings.HasPrefix(res.ImageRef, "agentflow-msb-img-") || strings.Contains(res.ImageRef, "preinstalled") {
		t.Fatalf("target ref must be managed msb ref, got %q", res.ImageRef)
	}
	for tag := range fake.dockerTags {
		if strings.HasPrefix(tag, "agentflow-msb-tmp-") {
			t.Fatalf("tmp tag left behind: %s", tag)
		}
	}
	if fake.dockerTags["agentflow-preinstalled:kept"] == "" || fake.dockerTags["agentflow-cache-abc123"] == "" {
		t.Fatal("other drivers' Docker tags must be preserved")
	}
	// Built context Dockerfile must be raw frozen Content (not rewritten by isolated rule).
	if fake.builtContexts[0]["Dockerfile"] != IsolatedDockerfile {
		t.Fatal("Microsandbox build must use raw frozen Dockerfile content")
	}
}

func TestMSBPreparerReuseAcrossCallersAndInvalidation(t *testing.T) {
	fake := newFakeImageCommandRunner()
	root := t.TempDir()
	p := newTestMSBPreparer(t, root, fake, "linux", "amd64")
	df := domain.DockerfileDefinition{ID: "a", Name: "A", Content: "FROM alpine:3.20\n", Files: map[string]string{"x": "1", "y": "2"}}

	// Conversation prepares first.
	res1, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	if err != nil {
		t.Fatal(err)
	}
	// LOOP reuses with same recipe, different asset metadata and file order.
	df2 := domain.DockerfileDefinition{ID: "b", Name: "LOOP asset", Description: "different", Content: df.Content, Files: map[string]string{"y": "2", "x": "1"}}
	res2, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df2})
	if err != nil || !res2.Reused || res2.ImageRef != res1.ImageRef {
		t.Fatalf("expected reuse, got %+v %v", res2, err)
	}
	if fake.callCount("docker", "build") != 1 || fake.callCount("msb", "load") != 1 {
		t.Fatal("cache hit must not increase build/load counts")
	}
	// Reverse direction on a fresh local msb runtime: LOOP-like first then conversation-like.
	fake2 := newFakeImageCommandRunner()
	p2 := newTestMSBPreparer(t, t.TempDir(), fake2, "linux", "amd64")
	r1, err := p2.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := p2.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df2})
	if err != nil || !r2.Reused || r2.ImageRef != r1.ImageRef || fake2.callCount("docker", "build") != 1 {
		t.Fatalf("loop->conversation reuse failed: %+v %+v %v", r1, r2, err)
	}

	// AC-12: target removed from msb runtime while JSON index stays on disk.
	idxPath := filepath.Join(p.stateDir, MicrosandboxTargetSpec(df, "linux/amd64").RecipeHash+".json")
	if _, err := os.Stat(idxPath); err != nil {
		t.Fatalf("expected managed JSON index after success: %v", err)
	}
	delete(fake.msbImages, canonicalMSBRef(res1.ImageRef))
	// Foreign non-managed image must never be removed.
	fake.msbImages["user-manual-msb:latest"] = "linux/amd64"
	res3, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	if err != nil || res3.Reused {
		t.Fatalf("expected rebuild after target removed: %+v %v", res3, err)
	}
	if fake.callCount("docker", "build") != 2 || fake.callCount("msb", "load") != 2 {
		t.Fatalf("expected rebuild+reimport (2 builds on p fake), got %d/%d", fake.callCount("docker", "build"), fake.callCount("msb", "load"))
	}
	for _, removed := range fake.msbRemoves {
		if strings.Contains(removed, "user-manual") {
			t.Fatalf("foreign msb image must never be removed: %s", removed)
		}
	}
}

func TestMSBPreparerRecipeChangesAndSpecMapping(t *testing.T) {
	fake := newFakeImageCommandRunner()
	p := newTestMSBPreparer(t, t.TempDir(), fake, "darwin", "arm64")
	df := domain.DockerfileDefinition{Content: "FROM alpine\n", Files: map[string]string{"f": "1"}}
	rA, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	if err != nil || rA.TargetPlatform != "linux/arm64" {
		t.Fatalf("darwin/arm64 should target linux/arm64: %+v %v", rA, err)
	}
	variants := []domain.DockerfileDefinition{
		{Content: "FROM alpine:3.20\n", Files: map[string]string{"f": "1"}},
		{Content: "FROM alpine\n", Files: map[string]string{"f": "1", "g": "2"}},
		{Content: "FROM alpine\n"},
		{Content: "FROM alpine\n", Files: map[string]string{"g": "1"}},
		{Content: "FROM alpine\n", Files: map[string]string{"f": "2"}},
	}
	oldRef := rA.ImageRef
	for i, v := range variants {
		r, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: v})
		if err != nil {
			t.Fatalf("variant %d: %v", i, err)
		}
		if r.ImageRef == oldRef {
			t.Fatalf("variant %d must not hit old recipe ref", i)
		}
		if _, ok := fake.msbImages[canonicalMSBRef(oldRef)]; !ok {
			t.Fatal("old target ref must not be broken by new recipe builds")
		}
	}

	// RunnerSandboxSpec recipe fallback & isolation of env/quotas.
	prof1 := profileMSB("env-secret-1")
	prof1.Dockerfile = &domain.SandboxDockerfile{Content: "FROM alpine\n"}
	prof2 := profileMSB("env-secret-2")
	prof2.Dockerfile = &domain.SandboxDockerfile{Content: "FROM alpine\n"}
	spec1, spec2 := domain.RunnerSandbox(prof1), domain.RunnerSandbox(prof2)
	d1, d2 := MicrosandboxRecipeFromSpec(spec1), MicrosandboxRecipeFromSpec(spec2)
	if MicrosandboxTargetSpec(d1, "linux/amd64").Ref != MicrosandboxTargetSpec(d2, "linux/amd64").Ref {
		t.Fatal("profile env must not affect image key")
	}
	legacy := domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{Driver: "microsandbox", Dockerfile: &domain.SandboxDockerfile{Content: "FROM busybox\n"}}}
	if MicrosandboxRecipeFromSpec(&legacy).Content != "FROM busybox\n" {
		t.Fatal("must fall back to Profile.Dockerfile")
	}
}

func profileMSB(env string) domain.SandboxProfile {
	return domain.SandboxProfile{Driver: domain.SandboxDriverMicrosandbox, Environment: map[string]string{"TOKEN": env}, CPUMillicores: 500}
}

func TestMSBPreparerCrossMachineAndPlatformIsolation(t *testing.T) {
	fake := newFakeImageCommandRunner()
	pA := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	// Different root simulating machine B with its own local msb runtime view:
	// give B its own fake store so A's target is not in B's local runtime.
	fakeB := newFakeImageCommandRunner()
	pB := newTestMSBPreparer(t, t.TempDir(), fakeB, "linux", "amd64")
	df := domain.DockerfileDefinition{Content: "FROM alpine\n"}
	if _, err := pA.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df}); err != nil {
		t.Fatal(err)
	}
	if _, err := pB.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df}); err != nil {
		t.Fatal(err)
	}
	if fake.callCount("docker", "build") != 1 || fakeB.callCount("docker", "build") != 1 {
		t.Fatal("each machine must prepare locally without cross-machine hits")
	}
	// Same root with different platform -> different key/ref.
	pArm := newTestMSBPreparer(t, t.TempDir(), newFakeImageCommandRunner(), "linux", "arm64")
	dfArm := domain.DockerfileDefinition{Content: "FROM alpine\n"}
	rArm, err := pArm.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: dfArm})
	if err != nil {
		t.Fatal(err)
	}
	if rArm.TargetPlatform != "linux/arm64" || rArm.ImageRef == MicrosandboxTargetSpec(df, "linux/amd64").Ref {
		t.Fatalf("different arch must not share target ref: %+v", rArm)
	}
}

func TestMSBPreparerConcurrentFirstPrepareSingleflight(t *testing.T) {
	fake := newFakeImageCommandRunner()
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	df := domain.DockerfileDefinition{Content: "FROM alpine:3.20\n", Files: map[string]string{"a": "1"}}
	spec := MicrosandboxTargetSpec(df, "linux/amd64")

	const N = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, N)
	refs := make([]string, N)
	progressLists := make([][]domain.WorkspaceImageBuildProgress, N)
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ctx := context.Background()
			if i%2 == 0 {
				ctx = WithDockerBuildProgress(ctx, func(upd domain.WorkspaceImageBuildProgress) {
					progressLists[i] = append(progressLists[i], upd)
				})
			}
			res, err := p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
			errs[i], refs[i] = err, res.ImageRef
			if err == nil {
				// Must never return a half-imported target.
				fake.mu.Lock()
				_, ok := fake.msbImages[canonicalMSBRef(res.ImageRef)]
				fake.mu.Unlock()
				if !ok {
					errs[i] = errors.New("returned before target imported and verified")
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 0; i < N; i++ {
		if errs[i] != nil || refs[i] != spec.Ref {
			t.Fatalf("waiter %d got ref=%q err=%v", i, refs[i], errs[i])
		}
	}
	if fake.callCount("docker", "build") != 1 || fake.callCount("msb", "load") != 1 {
		t.Fatalf("expected exactly 1 build and 1 load, got %d/%d", fake.callCount("docker", "build"), fake.callCount("msb", "load"))
	}
	// Progress contract per listener:
	// - Either stage steps that are an order-preserving subsequence of [本地构建镜像, 导入 Microsandbox 镜像]
	//   (late joiners see current stage onwards, never build after import), OR a pure reuse message.
	// - Every listener terminates with at least one non-failed Done and never leaks raw recipe text.
	for i := 0; i < N; i += 2 {
		var steps []string
		sawDoneOK := false
		lastDone := false
		for _, upd := range progressLists[i] {
			if upd.Tool != msbImageProgressTool {
				t.Fatalf("unexpected tool %q", upd.Tool)
			}
			if upd.Done {
				if !upd.Failed {
					sawDoneOK = true
				}
				lastDone = true
			} else {
				lastDone = false
			}
			if !upd.Done && upd.Step != "" {
				steps = append(steps, upd.Step)
			}
		}
		if !sawDoneOK || !lastDone {
			t.Fatalf("listener %d must finish with non-failed Done, got %+v", i, progressLists[i])
		}
		isPureReuse := len(steps) == 1 && strings.HasPrefix(steps[0], "复用")
		if !isPureReuse {
			orderIdx := -1
			for _, st := range steps {
				idx := -1
				if st == "本地构建镜像" {
					idx = 0
				} else if st == "导入 Microsandbox 镜像" {
					idx = 1
				}
				if idx < 0 || idx < orderIdx {
					t.Fatalf("listener %d steps not ordered stage subsequence: %v", i, steps)
				}
				orderIdx = idx
			}
			if len(steps) == 0 {
				t.Fatalf("listener %d got no stage or reuse message", i)
			}
		}
	}
}

func TestMSBPreparerSharedFailureFansOutAndAllowsNewRetry(t *testing.T) {
	fake := newFakeImageCommandRunner()
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	buildStarted := make(chan struct{}, 4)
	release := make(chan struct{})
	exit42 := realExitError(t, 42)
	fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
		if name == "docker" && args[0] == "build" {
			if opts.OnLine != nil {
				opts.OnLine("#4 [internal] load metadata for docker.io/library/alpine:3.20")
			}
			buildStarted <- struct{}{}
			<-release
			if opts.OnLine != nil {
				opts.OnLine("#5 [2/2] RUN false")
			}
			return "Dockerfile RUN step failed", true, exit42
		}
		return "", false, nil
	}
	df := domain.DockerfileDefinition{Content: "FROM alpine:3.20\nRUN false\n"}
	const N = 8
	errs := make([]error, N)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
		}(i)
	}
	close(start)
	<-buildStarted
	waitForWaiters(t, p, N)
	close(release)
	wg.Wait()
	wantMsg := ""
	for i, err := range errs {
		if err == nil {
			t.Fatalf("waiter %d expected error", i)
		}
		var imgErr *MicrosandboxImageError
		if !errors.As(err, &imgErr) || imgErr.Stage != msbImageStageBuild || imgErr.SubStage != msbSubStageInstruction {
			t.Fatalf("expected build instruction stage error, got %v", err)
		}
		if !strings.Contains(err.Error(), "(exit 42)") || strings.Count(err.Error(), "(exit ") != 1 {
			t.Fatalf("bad exit code format: %s", err.Error())
		}
		if wantMsg == "" {
			wantMsg = err.Error()
		} else if err.Error() != wantMsg {
			t.Fatalf("shared failure texts differ: %q vs %q", err.Error(), wantMsg)
		}
	}
	if fake.callCount("msb", "load") != 0 {
		t.Fatal("failed build must never enter import stage")
	}
	// New request after shared failure can rebuild fresh.
	fake.onRun = nil
	df2 := df
	r, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df2})
	if err != nil || r.ImageRef == "" || fake.callCount("docker", "build") != 2 {
		t.Fatalf("new request after failure must re-run full build: %+v %v build=%d", r, err, fake.callCount("docker", "build"))
	}
}

func waitForWaiters(t *testing.T, p *MicrosandboxImagePreparer, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		total := 0
		for _, e := range p.inflight {
			total += e.waiters
		}
		p.mu.Unlock()
		if total >= want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d inflight waiters", want)
}

func waitForInflightZero(t *testing.T, p *MicrosandboxImagePreparer) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		n := len(p.inflight)
		p.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for shared worker cleanup")
}

func TestMSBPreparerIndividualCancellationKeepsSharedRunning(t *testing.T) {
	for _, cancelFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("cancelFirst=%v", cancelFirst), func(t *testing.T) {
			fake := newFakeImageCommandRunner()
			p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			var once sync.Once
			fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
				if name == "docker" && args[0] == "build" {
					once.Do(func() { close(started) })
					select {
					case <-release:
						tail, err := f.defaultBuild(ctx, args, opts)
						return tail, true, err
					case <-ctx.Done():
						return "", true, ctx.Err()
					}
				}
				return "", false, nil
			}
			df := domain.DockerfileDefinition{Content: "FROM alpine\n"}
			ctxA, cancelA := context.WithCancel(context.Background())
			ctxB, cancelB := context.WithCancel(context.Background())
			defer cancelA()
			defer cancelB()

			type out struct {
				res ImagePrepareResult
				err error
			}
			chA := make(chan out, 1)
			chB := make(chan out, 1)
			go func() {
				r, e := p.Prepare(ctxA, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
				chA <- out{r, e}
			}()
			<-started
			go func() {
				r, e := p.Prepare(ctxB, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
				chB <- out{r, e}
			}()
			waitForWaiters(t, p, 2)

			var canceledCh chan out
			var otherCh chan out
			if cancelFirst {
				cancelA()
				canceledCh, otherCh = chA, chB
			} else {
				cancelB()
				canceledCh, otherCh = chB, chA
			}
			select {
			case o := <-canceledCh:
				if !errors.Is(o.err, context.Canceled) || o.res.ImageRef != "" {
					t.Fatalf("canceled waiter got %+v %v", o.res, o.err)
				}
			case <-time.After(100 * time.Millisecond):
				t.Fatal("canceled waiter did not return within 100ms")
			}
			// Shared worker still building: no docker image rm cleanup yet.
			if len(fake.dockerRMs) != 0 {
				t.Fatalf("must not clean intermediates while other waiter remains: %v", fake.dockerRMs)
			}
			close(release)
			select {
			case o := <-otherCh:
				if o.err != nil || o.res.ImageRef == "" {
					t.Fatalf("surviving waiter should succeed: %+v %v", o.res, o.err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("surviving waiter timed out")
			}
			if fake.callCount("docker", "build") != 1 || fake.callCount("msb", "load") != 1 {
				t.Fatal("shared preparation must still run once")
			}
		})
	}
}

func TestMSBPreparerLastWaiterCancelDuringBuild(t *testing.T) {
	for _, mode := range []string{"ctx", "taskControl"} {
		t.Run(mode, func(t *testing.T) {
			fake := newFakeImageCommandRunner()
			p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
			started := make(chan struct{}, 1)
			fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
				if name == "docker" && args[0] == "build" {
					started <- struct{}{}
					<-ctx.Done()
					return "build interrupted", true, ctx.Err()
				}
				return "", false, nil
			}
			df := domain.DockerfileDefinition{Content: "FROM alpine\n"}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tc := make(chan string, 1)
			type out struct {
				res ImagePrepareResult
				err error
			}
			doneCh := make(chan out, 1)
			go func() {
				r, e := p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df, TaskControl: tc})
				doneCh <- out{r, e}
			}()
			<-started
			if mode == "ctx" {
				cancel() // conversation "stop" -> ctx cancel
			} else {
				tc <- domain.RunnerTaskDesiredCancel // LOOP cancel run -> task control
			}
			select {
			case o := <-doneCh:
				if !errors.Is(o.err, context.Canceled) {
					t.Fatalf("expected context.Canceled, got %v", o.err)
				}
			case <-time.After(time.Second):
				t.Fatal("last waiter cancel did not return promptly")
			}
			waitForInflightZero(t, p)
			if fake.callCount("msb", "load") != 0 {
				t.Fatal("build canceled by last waiter must never import")
			}
			waitForCondition(t, "cleanup after build cancel", func() bool {
				if len(fake.dockerRMs) == 0 {
					return false
				}
				return !hasMSBBuildDirs(p)
			})
			// No success index and no build-* dirs remain.
			entries, _ := os.ReadDir(p.stateDir)
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), "build-") {
					t.Fatalf("residual build/index file after cancel: %s", e.Name())
				}
			}
		})
	}
}

func TestMSBPreparerLastWaiterCancelDuringImportAndPostSuccess(t *testing.T) {
	for _, stopAt := range []string{"save", "load"} {
		t.Run(stopAt, func(t *testing.T) {
			fake := newFakeImageCommandRunner()
			p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
			entered := make(chan struct{}, 1)
			fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
				isTarget := (stopAt == "save" && name == "docker" && args[0] == "save") || (stopAt == "load" && name == "msb" && args[0] == "load")
				if isTarget {
					entered <- struct{}{}
					<-ctx.Done()
					return "interrupted", true, ctx.Err()
				}
				return "", false, nil
			}
			df := domain.DockerfileDefinition{Content: "FROM alpine\n"}
			ctx, cancel := context.WithCancel(context.Background())
			doneCh := make(chan error, 1)
			go func() {
				_, err := p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
				doneCh <- err
			}()
			<-entered
			cancel()
			if err := <-doneCh; !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}
			waitForInflightZero(t, p)
			waitForCondition(t, "tmp tag cleanup after import cancel", func() bool {
				if hasMSBBuildDirs(p) {
					return false
				}
				for tag := range fake.dockerTags {
					if strings.HasPrefix(tag, "agentflow-msb-tmp-") {
						return false
					}
				}
				return true
			})
			// Temporary tag and build dir removed, no index registered.
			for tag := range fake.dockerTags {
				if strings.HasPrefix(tag, "agentflow-msb-tmp-") {
					t.Fatalf("tmp tag not cleaned after import cancel: %s", tag)
				}
			}
			// Fault cleared -> next request re-runs full build and load.
			fake.onRun = nil
			r, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
			if err != nil || r.Reused {
				t.Fatalf("expected fresh rebuild+load after import cancel: %+v %v", r, err)
			}

			// Post-registration cancellation must never delete the verified target.
			msbRemovesBefore := len(fake.msbRemoves)
			cancelDoneCtx, cancelDone := context.WithCancel(context.Background())
			_ = cancelDoneCtx
			cancelDone()
			if _, ok := fake.msbImages[canonicalMSBRef(r.ImageRef)]; !ok {
				t.Fatal("target missing after success")
			}
			// Simulate a subsequent request that cancels after hitting cache or after completion:
			cctx, ccancel := context.WithCancel(context.Background())
			resC, errC := p.Prepare(cctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
			ccancel()
			if errC != nil || resC.ImageRef != r.ImageRef {
				t.Fatalf("cached reuse should succeed: %+v %v", resC, errC)
			}
			if len(fake.msbRemoves) != msbRemovesBefore {
				t.Fatal("post-success cancellation must not remove target msb image")
			}
		})
	}
}

func TestMSBPreparerCleanupScopeIsolationAC22(t *testing.T) {
	for _, scenario := range []string{"success", "build_fail", "import_fail", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			fake := newFakeImageCommandRunner()
			// Pre-existing normal Docker products, user tags, and multi-tag sharing.
			fake.dockerTags["agentflow-cache-normal123"] = "sha256:shared-base"
			fake.dockerTags["user-manual:keep"] = "sha256:shared-base"
			fake.dockerTags["other-task-tag:latest"] = "sha256:other"
			root := t.TempDir()
			unrelated := filepath.Join(root, "workspace", "notes.txt")
			os.MkdirAll(filepath.Dir(unrelated), 0o755)
			os.WriteFile(unrelated, []byte("dirty-worktree"), 0o644)

			ctx := context.Background()
			cancelCh := context.CancelFunc(func() {})
			fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
				if name == "docker" && args[0] == "build" {
					// Simulate multi-tag sharing same image ID on built result.
					if scenario == "build_fail" {
						_, _ = f.defaultBuild(ctx, args, opts)
						return "build failed", true, realExitErrCode1
					}
				}
				if name == "msb" && args[0] == "load" && scenario == "import_fail" {
					return "load failed", true, realExitErrCode1
				}
				return "", false, nil
			}
			p := newTestMSBPreparer(t, root, fake, "linux", "amd64")
			if scenario == "cancel" {
				started := make(chan struct{}, 1)
				prev := fake.onRun
				fake.onRun = func(c context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
					if name == "docker" && args[0] == "build" {
						started <- struct{}{}
						<-c.Done()
						return "killed", true, c.Err()
					}
					return prev(c, f, name, args, opts)
				}
				c, cancel := context.WithCancel(ctx)
				cancelCh = cancel
				done := make(chan struct{})
				go func() {
					_, _ = p.Prepare(c, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: domain.DockerfileDefinition{Content: "FROM alpine\n"}})
					close(done)
				}()
				<-started
				cancel()
				<-done
				waitForInflightZero(t, p)
			} else {
				_, _ = p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: domain.DockerfileDefinition{Content: "FROM alpine\n"}})
				waitForInflightZero(t, p)
			}
			_ = cancelCh

			for _, tag := range []string{"agentflow-cache-normal123", "user-manual:keep", "other-task-tag:latest"} {
				if _, ok := fake.dockerTags[tag]; !ok {
					t.Fatalf("pre-existing tag %s must be preserved in %s", tag, scenario)
				}
			}
			for tag := range fake.dockerTags {
				if strings.HasPrefix(tag, "agentflow-msb-tmp-") {
					t.Fatalf("intermediate tag left behind in %s: %s", scenario, tag)
				}
			}
			if b, err := os.ReadFile(unrelated); err != nil || string(b) != "dirty-worktree" {
				t.Fatal("workspace and uncommitted file must be preserved")
			}
			// Every docker image rm must target an agentflow-msb-tmp tag only.
			for _, rmTag := range fake.dockerRMs {
				if !strings.HasPrefix(rmTag, "agentflow-msb-tmp-") {
					t.Fatalf("forbidden rm target %q in scenario %s", rmTag, scenario)
				}
			}
			for _, rmMSB := range fake.msbRemoves {
				if !strings.HasPrefix(rmMSB, "agentflow-msb-img-") {
					t.Fatalf("forbidden msb remove target %q", rmMSB)
				}
			}
			// Never prune or force remove.
			for _, call := range fake.allCalls() {
				for _, a := range call.Args {
					if a == "prune" || a == "-f" || a == "rmi" {
						t.Fatalf("forbidden destructive arg %q in %v", a, call.Args)
					}
				}
			}
		})
	}
}

func TestMSBPreparerHoneypotAndEnvSecurity(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-hosthoneypotOPENAI123456")
	t.Setenv("GH_TOKEN", "ghp_hosthoneypotGH123456789")
	fake := newFakeImageCommandRunner()
	dockerHoney := "HONEYDOCKERSECRETZYXW987654"
	fileHoney := "HONEYFILESECRETZYXW123456"
	recipe := domain.DockerfileDefinition{
		Content: "FROM alpine:3.20\nRUN echo " + dockerHoney + "\n",
		Files:   map[string]string{"secrets.txt": "password=" + fileHoney + "\n"},
	}
	fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
		if name == "docker" && args[0] == "build" {
			if opts.OnLine != nil {
				opts.OnLine("RUN echo " + dockerHoney)
			}
			return "#7 RUN echo " + dockerHoney + "\n#7 0.1 token=" + fileHoney + "\n#7 ERROR: https://u:pw@host/ failed ghp_1234567890abcdefghijkl", true, realExitError(t, 42)
		}
		return "", false, nil
	}
	var logBuf sync.Mutex
	var logs []string
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	p.logf = func(format string, args ...any) {
		logBuf.Lock()
		defer logBuf.Unlock()
		logs = append(logs, fmt.Sprintf(format, args...))
	}
	var progress []domain.WorkspaceImageBuildProgress
	ctx := WithDockerBuildProgress(context.Background(), func(u domain.WorkspaceImageBuildProgress) {
		progress = append(progress, u)
	})
	_, err := p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: recipe})
	if err == nil {
		t.Fatal("expected build failure")
	}
	errText := err.Error()
	for _, secret := range []string{dockerHoney, fileHoney, "hosthoneypot", "ghp_1234567890abcdefghijkl", ":pw@", recipe.Content} {
		if strings.Contains(errText, secret) {
			t.Fatalf("error leaked secret %q: %s", secret, errText)
		}
	}
	for _, u := range progress {
		b, _ := json.Marshal(u)
		for _, secret := range []string{dockerHoney, fileHoney} {
			if strings.Contains(string(b), secret) {
				t.Fatalf("progress leaked secret %q: %s", secret, string(b))
			}
		}
	}
	logBuf.Lock()
	joinedLogs := strings.Join(logs, "\n")
	logBuf.Unlock()
	for _, secret := range []string{dockerHoney, fileHoney, "ghp_1234567890abcdefghijkl"} {
		if strings.Contains(joinedLogs, secret) {
			t.Fatalf("logs leaked secret %q: %s", secret, joinedLogs)
		}
	}
	// Env whitelist on all subprocess calls.
	for _, call := range fake.allCalls() {
		for _, kv := range call.Env {
			k, _, _ := strings.Cut(kv, "=")
			switch k {
			case "PATH", "HOME", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "TMPDIR", "BUILDKIT_PROGRESS":
			default:
				t.Fatalf("non-whitelist env %q passed to %s %v", k, call.Name, call.Args)
			}
		}
	}
}

func TestMSBPreparerRealProcwatchKillsProcessGroupOnLastCancel(t *testing.T) {
	// Hermetic PATH scripts: real process group kill via procwatch, no real docker/msb daemon calls.
	binDir := t.TempDir()
	pidFile := filepath.Join(binDir, "child.pid")
	startedFile := filepath.Join(binDir, "started")
	dockerScript := `#!/bin/sh
if [ "$1" = "build" ]; then
  sleep 120 &
  echo $! > ` + shellQuote(pidFile) + `
  touch ` + shellQuote(startedFile) + `
  wait
  exit 1
fi
if [ "$1" = "image" ] && [ "$2" = "rm" ]; then
  exit 0
fi
exit 1
`
	msbScript := `#!/bin/sh
if [ "$1" = "image" ] && [ "$2" = "list" ]; then
  echo '[]'
  exit 0
fi
echo "unexpected msb call $@" >&2
exit 1
`
	os.WriteFile(filepath.Join(binDir, "docker"), []byte(dockerScript), 0o755)
	os.WriteFile(filepath.Join(binDir, "msb"), []byte(msbScript), 0o755)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	p := NewMicrosandboxImagePreparer(t.TempDir()) // real runner (runner == nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: domain.DockerfileDefinition{Content: "FROM alpine\n"}})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(startedFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake docker build script did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled caller hung with real procwatch")
	}
	waitForCondition(t, "worker cleanup after cancel", func() bool { return !hasMSBBuildDirs(p) })
	waitForCondition(t, "child process killed", func() bool {
		pidBytes, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid := atoiT(strings.TrimSpace(string(pidBytes)))
		// Either reaped (absent) or zombie after SIGKILL (state Z).
		data, rerr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if os.IsNotExist(rerr) {
			return true
		}
		if rerr != nil {
			return syscall.Kill(pid, 0) != nil
		}
		idx := strings.LastIndex(string(data), ") ")
		if idx >= 0 && idx+2 < len(data) {
			return data[idx+2] == 'Z'
		}
		return false
	})
	_ = syscall.Kill
	// No leftover build-* dirs.
	entries, _ := os.ReadDir(p.stateDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "build-") {
			t.Fatalf("leftover build dir %s after real cancel", e.Name())
		}
	}
}

func waitForCondition(t *testing.T, desc string, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within timeout: %s", desc)
}

func hasMSBBuildDirs(p *MicrosandboxImagePreparer) bool {
	entries, err := os.ReadDir(p.stateDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "build-") {
			return true
		}
	}
	return false
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func atoiT(s string) int {
	n := 0
	_, _ = fmt.Sscanf(s, "%d", &n)
	return n
}

func TestMSBPreparerFailureStagesAC07AndAC16(t *testing.T) {
	// 1. Base pull failure (exit 7) vs instruction failure (exit 42) vs import failure (exit 3).
	for _, tc := range []struct {
		name      string
		kind      string // base_pull, instruction, import
		exit      int
		wantSub   string
		wantStage string
		wantFrag  string
	}{
		{"base_pull", "build", 7, msbSubStageBasePull, msbImageStageBuild, "本地构建镜像失败（基础镜像拉取）"},
		{"instruction", "build", 42, msbSubStageInstruction, msbImageStageBuild, "本地构建镜像失败（构建指令）"},
		{"import", "import", 3, "", msbImageStageImport, "导入 Microsandbox 镜像失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeImageCommandRunner()
			exitErr := realExitError(t, tc.exit)
			fail := true
			fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
				if name == "docker" && args[0] == "build" && tc.kind == "build" && fail {
					if tc.kind == "build" && tc.wantSub == msbSubStageBasePull && opts.OnLine != nil {
						opts.OnLine("#2 [internal] load metadata for docker.io/library/missing:1")
					}
					if tc.wantSub == msbSubStageInstruction && opts.OnLine != nil {
						opts.OnLine("#5 [2/3] RUN make test")
					}
					return "error: secret token=superSecret999 denied", true, exitErr
				}
				if name == "msb" && args[0] == "load" && tc.kind == "import" && fail {
					return "msb error password=loadSecret888", true, exitErr
				}
				return "", false, nil
			}
			p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
			df := domain.DockerfileDefinition{Content: "FROM alpine:3.20\nRUN make test\n"}
			_, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
			var imgErr *MicrosandboxImageError
			if !errors.As(err, &imgErr) || imgErr.Stage != tc.wantStage || imgErr.SubStage != tc.wantSub {
				t.Fatalf("unexpected structured error: %+v (%v)", imgErr, err)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantFrag) || strings.Count(msg, "(exit ") != 1 || strings.Contains(msg, "(exit 0)") || !strings.Contains(msg, fmt.Sprintf("(exit %d)", tc.exit)) {
				t.Fatalf("unexpected message: %s", msg)
			}
			if strings.Contains(msg, "superSecret999") || strings.Contains(msg, "loadSecret888") {
				t.Fatalf("secret leaked in failure: %s", msg)
			}
			if len(msg) >= 290 {
				t.Fatalf("error message %d runes too close to 300 display limit", len([]rune(msg)))
			}
			buildsBefore, loadsBefore := fake.callCount("docker", "build"), fake.callCount("msb", "load")
			if tc.kind == "build" && loadsBefore != 0 {
				t.Fatal("build failure must stop before msb load")
			}
			// Next request after fault cleared runs complete build + load again (AC-07).
			fail = false
			res, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
			if err != nil || res.ImageRef == "" {
				t.Fatalf("retry after fault cleared failed: %+v %v", res, err)
			}
			if fake.callCount("docker", "build") != buildsBefore+1 || fake.callCount("msb", "load") != loadsBefore+1 {
				t.Fatalf("expected full build+load retry: build %d->%d load %d->%d", buildsBefore, fake.callCount("docker", "build"), loadsBefore, fake.callCount("msb", "load"))
			}
		})
	}
}

func TestMSBPreparerCacheHitReportsOnlyReuseProgressAC15(t *testing.T) {
	fake := newFakeImageCommandRunner()
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	df := domain.DockerfileDefinition{Content: "FROM alpine\n"}
	if _, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df}); err != nil {
		t.Fatal(err)
	}
	var ups []domain.WorkspaceImageBuildProgress
	ctx := WithDockerBuildProgress(context.Background(), func(u domain.WorkspaceImageBuildProgress) { ups = append(ups, u) })
	res, err := p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	if err != nil || !res.Reused {
		t.Fatalf("expected reused hit: %+v %v", res, err)
	}
	for _, u := range ups {
		if u.Step == "本地构建镜像" || u.Step == "导入 Microsandbox 镜像" || strings.Contains(u.Step, "执行 Dockerfile") {
			t.Fatalf("cache hit must not report build/import steps: %+v", u)
		}
	}
	if len(ups) == 0 || !strings.Contains(ups[0].Step, "复用") {
		t.Fatalf("expected reuse message, got %+v", ups)
	}
}
