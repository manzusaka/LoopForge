package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/procwatch"
)

// S2: If initial msb image list fails (ownership unknown), failure cleanup must
// NEVER call `msb image remove` on targetRef (AC-22, NFR-003).
func TestMSBConverterListFailureDoesNotDeleteUnconfirmedTarget(t *testing.T) {
	fake := newFakeImageCommandRunner()
	target := "agentflow-msb-img-77777777777777777777777777777777:latest"
	fake.msbImages[target] = "linux/amd64"
	baseDir := t.TempDir()
	workDir := baseDir + "/build-0123456789abcdef0123456789abcdef"
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := "agentflow-msb-tmp-ffffffffffffffffffffffffffffffff:latest"
	fake.dockerTags[tmp] = "sha256:1"
	fake.dockerPlatforms["sha256:1"] = "linux/amd64"

	listCalls := 0
	fake.onOutput = func(f *fakeImageCommandRunner, name string, args []string) (string, string, bool, error) {
		if name == "msb" && len(args) >= 2 && args[0] == "image" && args[1] == "list" {
			listCalls++
			if listCalls == 1 {
				return "", "catalog temporarily unavailable", true, realExitErrCode1
			}
		}
		return "", "", false, nil
	}
	fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
		if name == "msb" && args[0] == "load" {
			return "load failed", true, realExitError(t, 3)
		}
		return "", false, nil
	}
	c := &microsandboxImageConverter{stateRoot: baseDir, runner: fake, targetRef: target, targetPlatform: "linux/amd64"}
	err := c.convert(context.Background(), tmp, workDir)
	if err == nil {
		t.Fatal("expected import failure")
	}
	if len(fake.msbRemoves) != 0 {
		t.Fatalf("must not remove target of unknown prior ownership after list failure: %v", fake.msbRemoves)
	}
	if _, ok := fake.msbImages[target]; !ok {
		t.Fatal("pre-existing msb target was deleted")
	}
}

// S4: Each listener's callback is never invoked concurrently with itself and
// never invoked again once its own Prepare call has returned.
func TestMSBListenerNoConcurrentOrPostReturnCallbacks(t *testing.T) {
	for round := 0; round < 10; round++ {
		fake := newFakeImageCommandRunner()
		p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
		started := make(chan struct{}, 1)
		fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
			if name == "docker" && args[0] == "build" {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-ctx.Done():
					return "", true, ctx.Err()
				case <-time.After(5 * time.Millisecond):
					tail, err := f.defaultBuild(ctx, args, opts)
					return tail, true, err
				}
			}
			return "", false, nil
		}
		df := domainDockerfile("FROM alpine\n", map[string]string{"k": "v"})

		type stats struct {
			inFlight  atomic.Int32
			overlaps  atomic.Int32
			returned  atomic.Bool
			afterDone atomic.Int32
		}
		const N = 16
		allStats := make([]*stats, N)
		ctxs := make([]context.CancelFunc, N)
		results := make(chan int, N)
		for i := 0; i < N; i++ {
			st := &stats{}
			allStats[i] = st
			var ctx context.Context
			ctx, ctxs[i] = context.WithCancel(WithDockerBuildProgress(context.Background(), func(domain.WorkspaceImageBuildProgress) {
				if st.returned.Load() {
					st.afterDone.Add(1)
				}
				if st.inFlight.Add(1) != 1 {
					st.overlaps.Add(1)
				}
				time.Sleep(50 * time.Microsecond)
				st.inFlight.Add(-1)
			}))
			go func(idx int, c context.Context) {
				_, _ = p.Prepare(c, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
				allStats[idx].returned.Store(true)
				results <- idx
			}(i, ctx)
		}
		<-started
		// Cancel half of them concurrently while worker progresses; complete other half.
		for i := 0; i < N; i += 2 {
			ctxs[i]()
		}
		var finished []int
		for k := 0; k < N/2; k++ {
			finished = append(finished, <-results)
		}
		// Mark remaining as soon as they return.
		go func() {
			for k := 0; k < N/2; k++ {
				<-results
			}
		}()
		// Cancel rest after a moment.
		time.Sleep(3 * time.Millisecond)
		for i := 1; i < N; i += 2 {
			ctxs[i]()
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			allReturned := true
			for _, st := range allStats {
				if !st.returned.Load() {
					allReturned = false
					break
				}
			}
			if allReturned {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond)
		for i, st := range allStats {
			if !st.returned.Load() {
				t.Fatalf("round %d listener %d never returned", round, i)
			}
			if st.overlaps.Load() != 0 {
				t.Fatalf("round %d listener %d callback overlapped %d times", round, i, st.overlaps.Load())
			}
			if st.afterDone.Load() != 0 {
				t.Fatalf("round %d listener %d got %d callbacks after returning", round, i, st.afterDone.Load())
			}
		}
	}
}

// Rework (gate round 2): a verified target must not fail because a write-only
// sidecar JSON index cannot be written, and success must not emit sidecar index files.
func TestMSBPreparerNeverFailsOrWritesSidecarIndex(t *testing.T) {
	fake := newFakeImageCommandRunner()
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	df := domainDockerfile("FROM alpine\n", nil)
	spec := MicrosandboxTargetSpec(df, "linux/amd64")
	if err := os.MkdirAll(p.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Non-empty directory at the legacy index path makes os.Rename(tmp, idx) fail.
	idxDir := filepath.Join(p.stateDir, spec.RecipeHash+".json")
	if err := os.MkdirAll(idxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(idxDir, "keep-me")
	if err := os.WriteFile(sentinel, []byte("unrelated"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := p.Prepare(context.Background(), ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	if err != nil || res.ImageRef != spec.Ref {
		t.Fatalf("verified target must succeed regardless of index path writability: %+v %v", res, err)
	}
	if raw, rerr := os.ReadFile(sentinel); rerr != nil || string(raw) != "unrelated" {
		t.Fatalf("legacy index path was touched/overwritten: %q err=%v", string(raw), rerr)
	}
	entries, _ := os.ReadDir(p.stateDir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("leftover tmp index file written: %s", e.Name())
		}
	}
}

// Spec finding (round 3 review): docker image inspect failure (timeout/daemon
// error) is an import/conversion step failure, NOT an architecture mismatch.
func TestMSBConverterInspectFailureReportsImportStageAndReason(t *testing.T) {
	fake := newFakeImageCommandRunner()
	workDir := filepath.Join(t.TempDir(), "build-0123456789abcdef0123456789abcdef")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := "agentflow-msb-tmp-abababababababababababababababab:latest"
	fake.dockerTags[tmp] = "sha256:abc"
	exit7 := realExitError(t, 7)
	fake.onOutput = func(f *fakeImageCommandRunner, name string, args []string) (string, string, bool, error) {
		if name == "docker" && len(args) >= 2 && args[0] == "image" && args[1] == "inspect" {
			return "", "cannot connect to docker daemon socket", true, exit7
		}
		return "", "", false, nil
	}
	c := &microsandboxImageConverter{
		stateRoot: filepath.Dir(workDir), runner: fake,
		targetRef: "agentflow-msb-img-12121212121212121212121212121212:latest", targetPlatform: "linux/amd64",
	}
	err := c.convert(context.Background(), tmp, workDir)
	if err == nil {
		t.Fatal("expected error when docker image inspect fails")
	}
	var imgErr *MicrosandboxImageError
	if !errors.As(err, &imgErr) || imgErr.Stage != msbImageStageImport {
		t.Fatalf("inspect failure must be import/conversion stage, got %v", err)
	}
	if strings.Contains(err.Error(), "架构不兼容") || !strings.Contains(err.Error(), "cannot connect to docker daemon socket") || strings.Count(err.Error(), "(exit ") != 1 || !strings.Contains(err.Error(), "(exit 7)") {
		t.Fatalf("inspect failure message must carry real reason and single exit code without arch-mismatch label: %s", err.Error())
	}
	if _, ok := fake.dockerTags[tmp]; ok {
		t.Fatal("tmp tag must still be cleaned on inspect failure")
	}
}

// Round-3 review F-3 (AC-13/AC-17): a joiner that looked up an uncancelled entry
// just before the last existing waiter cancelled it must NOT inherit the
// cancelled shared task (returning spurious context.Canceled); it must retry and
// join/start a live shared preparation instead.
func TestMSBPrepareJoinerSkipsEntryCancelledBetweenLookupAndRegistration(t *testing.T) {
	fake := newFakeImageCommandRunner()
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	df := domainDockerfile("FROM alpine:3.20\n", map[string]string{"a": "1"})
	spec := MicrosandboxTargetSpec(df, "linux/amd64")

	firstBuildStarted := make(chan struct{})
	var buildCount atomic.Int32
	fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
		if name == "docker" && args[0] == "build" {
			if buildCount.Add(1) == 1 {
				close(firstBuildStarted)
				<-ctx.Done()
				return "", true, ctx.Err()
			}
			tail, err := f.defaultBuild(ctx, args, opts)
			return tail, true, err
		}
		return "", false, nil
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	err1Ch := make(chan error, 1)
	go func() {
		_, err := p.Prepare(ctx1, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
		err1Ch <- err
	}()
	<-firstBuildStarted

	p.mu.Lock()
	var entry *msbInflight
	for _, e := range p.inflight {
		if e.spec.RecipeHash == spec.RecipeHash {
			entry = e
		}
	}
	p.mu.Unlock()
	if entry == nil {
		t.Fatal("expected inflight entry after build started")
	}

	// Hold entry.emitMu so a concurrent joiner pauses after lookup (where entry
	// is still uncancelled) and before registering its waiter on entry.
	entry.emitMu.Lock()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	type prepOut struct {
		res ImagePrepareResult
		err error
	}
	res2Ch := make(chan prepOut, 1)
	go func() {
		res, err := p.Prepare(ctx2, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
		res2Ch <- prepOut{res, err}
	}()
	// Let joiner finish cache verify + lookup and block on entry.emitMu.
	time.Sleep(50 * time.Millisecond)

	cancel1()
	deadline := time.Now().Add(2 * time.Second)
	for {
		p.mu.Lock()
		cancelled := entry.cancelled
		p.mu.Unlock()
		if cancelled {
			break
		}
		if time.Now().After(deadline) {
			entry.emitMu.Unlock()
			t.Fatal("entry was not marked cancelled after last waiter cancelled")
		}
		time.Sleep(2 * time.Millisecond)
	}
	entry.emitMu.Unlock()

	out2 := <-res2Ch
	if out2.err != nil {
		t.Fatalf("joiner with live ctx must not inherit cancelled shared task, got err=%v", out2.err)
	}
	if out2.res.ImageRef != spec.Ref {
		t.Fatalf("joiner ImageRef = %q, want %q", out2.res.ImageRef, spec.Ref)
	}
	if err1 := <-err1Ch; !errors.Is(err1, context.Canceled) {
		t.Fatalf("cancelled first waiter err = %v, want context.Canceled", err1)
	}
}

// Round-3 review F-4 (AC-15): a fresh build+import must emit exactly one
// 「本地构建镜像」 non-Done stage start progress update per listener.
func TestMSBFreshBuildEmitsSingleBuildStartProgressAC15(t *testing.T) {
	fake := newFakeImageCommandRunner()
	p := newTestMSBPreparer(t, t.TempDir(), fake, "linux", "amd64")
	df := domainDockerfile("FROM alpine:3.20\n", nil)
	var steps []string
	ctx := WithDockerBuildProgress(context.Background(), func(u domain.WorkspaceImageBuildProgress) {
		if !u.Done && u.Step != "" {
			steps = append(steps, u.Step)
		}
	})
	if _, err := p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df}); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	buildStarts := 0
	for _, s := range steps {
		if s == MSBStepBuild {
			buildStarts++
		}
	}
	if buildStarts != 1 {
		t.Fatalf("expected exactly 1 %q start progress update, got %d in %v", MSBStepBuild, buildStarts, steps)
	}
}
