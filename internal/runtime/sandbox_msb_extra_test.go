package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/procwatch"
)

func TestMSBPreparerCrossInstanceFlockDeduplication(t *testing.T) {
	fake := newFakeImageCommandRunner()
	root := t.TempDir()
	// Two separate preparer instances (simulating two processes) with SAME state root
	// and shared local msb runtime (fake).
	p1 := newTestMSBPreparer(t, root, fake, "linux", "amd64")
	p2 := newTestMSBPreparer(t, root, fake, "linux", "amd64")
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
		if name == "docker" && args[0] == "build" {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-ctx.Done():
				return "", true, ctx.Err()
			}
			tail, err := f.defaultBuild(ctx, args, opts)
			return tail, true, err
		}
		return "", false, nil
	}
	df := domainDockerfile("FROM alpine\n", nil)
	resCh := make(chan ImagePrepareResult, 2)
	errCh := make(chan error, 2)
	go func() {
		r, e := p1.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
		resCh <- r
		errCh <- e
	}()
	<-started
	go func() {
		r, e := p2.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
		resCh <- r
		errCh <- e
	}()
	time.Sleep(80 * time.Millisecond) // give second worker time to block on flock
	close(release)

	r1, r2 := <-resCh, <-resCh
	e1, e2 := <-errCh, <-errCh
	if e1 != nil || e2 != nil || r1.ImageRef == "" || r1.ImageRef != r2.ImageRef {
		t.Fatalf("cross-instance results bad: %+v %+v err=%v %v", r1, r2, e1, e2)
	}
	if fake.callCount("docker", "build") != 1 || fake.callCount("msb", "load") != 1 {
		t.Fatalf("flock + in-lock recheck must dedupe across instances: build=%d load=%d", fake.callCount("docker", "build"), fake.callCount("msb", "load"))
	}
}

func TestMSBPreparerCleanupFailureNotIndexedNotReportedSuccess(t *testing.T) {
	fake := newFakeImageCommandRunner()
	fake.failDockerRmWith = "Error response from daemon: tag locked"
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	df := domainDockerfile("FROM alpine\n", nil)
	_, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	var imgErr *MicrosandboxImageError
	if !errors.As(err, &imgErr) || imgErr.Stage != msbImageStageCleanup {
		t.Fatalf("expected Stage=cleanup error, got %v", err)
	}
	entries, _ := os.ReadDir(p.stateDir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			t.Fatalf("failed cleanup must not write success index: %s", e.Name())
		}
	}
	// Every rm arg must remain without -f (verified via calls).
	for _, call := range fake.allCalls() {
		for _, a := range call.Args {
			if a == "-f" || a == "--force" {
				t.Fatalf("force flag used in cleanup: %v", call.Args)
			}
		}
	}
}

func TestMSBPreparerIndependentResolveFailureRebuildsNextTime(t *testing.T) {
	fake := newFakeImageCommandRunner()
	target := MicrosandboxTargetSpec(domainDockerfile("FROM alpine\n", nil), "linux/amd64").Ref
	// After first rm of tmp tag, drop target from fake msb runtime (runtime cannot resolve independently).
	removedOnce := false
	fake.onOutput = func(f *fakeImageCommandRunner, name string, args []string) (string, string, bool, error) {
		if name == "docker" && len(args) >= 2 && args[0] == "image" && args[1] == "rm" && !removedOnce {
			stdout, stderr, err := f.OutputPassthroughNoHook(context.Background(), name, args)
			removedOnce = true
			f.mu.Lock()
			delete(f.msbImages, canonicalMSBRef(target))
			f.mu.Unlock()
			return stdout, stderr, true, err
		}
		return "", "", false, nil
	}
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	df := domainDockerfile("FROM alpine\n", nil)
	_, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	if err == nil {
		t.Fatal("expected failure when target cannot be independently resolved after cleanup")
	}
	var imgErr *MicrosandboxImageError
	if !errors.As(err, &imgErr) || imgErr.Stage != msbImageStageImport {
		t.Fatalf("expected Stage=import for independent resolve failure, got %v", err)
	}
	// Index not written; next request rebuilds and loads fully again.
	if _, serr := os.Stat(filepath.Join(p.stateDir, MicrosandboxTargetSpec(df, "linux/amd64").RecipeHash+".json")); !os.IsNotExist(serr) {
		t.Fatal("index must not exist after independent resolve failure")
	}
	builds0 := fake.callCount("docker", "build")
	loads0 := fake.callCount("msb", "load")
	res, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	if err != nil || res.Reused || fake.callCount("docker", "build") != builds0+1 || fake.callCount("msb", "load") != loads0+1 {
		t.Fatalf("expected full rebuild+load on retry: %+v err=%v", res, err)
	}
}

func TestMSBIndexPermissionsFormatAndSuccessHoneypotSafety(t *testing.T) {
	fake := newFakeImageCommandRunner()
	honey := "HONEYBUILDSUCCESSSECRETABCDEF999"
	fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
		if name == "docker" && args[0] == "build" {
			if opts.OnLine != nil {
				opts.OnLine("RUN echo " + honey)
			}
			tail, err := f.defaultBuild(ctx, args, opts)
			return tail, true, err
		}
		return "", false, nil
	}
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	df := domainDockerfile("FROM alpine\n# "+honey+"\n", nil)
	spec := MicrosandboxTargetSpec(df, "linux/amd64")
	var progress []domain.WorkspaceImageBuildProgress
	ctx := WithDockerBuildProgress(context.Background(), func(u domain.WorkspaceImageBuildProgress) { progress = append(progress, u) })
	res, err := p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	if err != nil || res.ImageRef != spec.Ref {
		t.Fatalf("expected build success: %+v %v", res, err)
	}
	idxPath := filepath.Join(p.stateDir, spec.RecipeHash+".json")
	info, err := os.Stat(idxPath)
	if err != nil {
		t.Fatalf("index missing: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("index perm = %o, want 600", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(idxPath)
	if strings.Contains(string(raw), honey) {
		t.Fatal("index leaked recipe honeypot")
	}
	var rec msbImageIndexRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.ManagedBy != "loopforge-msb-image" || rec.Key != spec.RecipeHash || rec.Ref != spec.Ref || rec.Version != 1 {
		t.Fatalf("index record fields bad: %+v %v", rec, err)
	}
	// No .tmp leftover files.
	entries, _ := os.ReadDir(p.stateDir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("unrenamed tmp index file left: %s", e.Name())
		}
	}
	// Also check temp workDir perm 0700 via stateDir (already removed), progress has no honey.
	for _, u := range progress {
		b, _ := json.Marshal(u)
		if strings.Contains(string(b), honey) {
			t.Fatal("progress leaked honeypot")
		}
	}
}

func TestParseMSBImageListRefsVariants(t *testing.T) {
	target := "agentflow-msb-img-abcdef0123456789abcdef0123456789:latest"
	doc := `{"images":[{"reference":"` + target + `"},{"name":"agentflow-msb-img-11111111111111111111111111111111","tag":"latest"},{"tags":["foo:1","bar:2"]}]}`
	refs := parseMSBImageListRefs([]byte(doc))
	joined := strings.Join(refs, " ")
	if !strings.Contains(joined, target) || !strings.Contains(joined, "agentflow-msb-img-11111111111111111111111111111111:latest") || !strings.Contains(joined, "bar:2") {
		t.Fatalf("parseMSBImageListRefs missing expected refs: %v", refs)
	}
	if !sameMSBImageRef(target, strings.TrimSuffix(target, ":latest")) {
		t.Fatal(":latest equivalence comparison broken")
	}
}

// OutputPassthroughNoHook runs the default Output logic without invoking onOutput hook (test helper).
func (f *fakeImageCommandRunner) OutputPassthroughNoHook(ctx context.Context, name string, args []string) (string, string, error) {
	saved := f.onOutput
	f.onOutput = nil
	defer func() { f.onOutput = saved }()
	return f.Output(ctx, name, args, nil)
}
