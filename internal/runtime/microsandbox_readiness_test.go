package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentflow/internal/domain"
)

func newTestReadinessLoop() *microsandboxReadinessLoop {
	loop := newMicrosandboxReadinessLoop()
	loop.probes = map[string]func(ctx context.Context) domain.MicrosandboxCheck{
		domain.MicrosandboxCheckOSArch: func(ctx context.Context) domain.MicrosandboxCheck {
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed, Version: "linux/amd64"}
		},
		domain.MicrosandboxCheckRunnerVersion: func(ctx context.Context) domain.MicrosandboxCheck {
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed}
		},
		domain.MicrosandboxCheckKVM: func(ctx context.Context) domain.MicrosandboxCheck {
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed}
		},
		domain.MicrosandboxCheckRuntime: func(ctx context.Context) domain.MicrosandboxCheck {
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed}
		},
		domain.MicrosandboxCheckDocker: func(ctx context.Context) domain.MicrosandboxCheck {
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed}
		},
	}
	return loop
}

func TestReadinessRoundIntervalWithinRangeAndRandom(t *testing.T) {
	loop := newTestReadinessLoop()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var starts []time.Time
	current := start
	for i := 0; i < 5; i++ {
		starts = append(starts, current)
		current = loop.nextStart(current)
	}
	allEqual := true
	for i := 1; i < len(starts); i++ {
		interval := starts[i].Sub(starts[i-1])
		if interval < microsandboxRoundMinInterval || interval > microsandboxRoundMinInterval+microsandboxRoundMaxJitter {
			t.Fatalf("interval %v outside [150s,180s]", interval)
		}
		if starts[i] != starts[i-1] {
			allEqual = false
		}
	}
	if allEqual {
		t.Fatal("random jitter must produce unequal intervals across rounds")
	}
}

func TestReadinessRoundBudgetKeepsFinishedChecks(t *testing.T) {
	loop := newTestReadinessLoop()
	loop.probes[domain.MicrosandboxCheckDocker] = func(ctx context.Context) domain.MicrosandboxCheck {
		<-ctx.Done() // Simulates a hung Docker daemon until the round cancels it.
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed}
	}
	// Ignores cancellation and outlives the budget like a stuck CLI child
	// whose orphaned grandchildren keep the output pipes open.
	loop.probes[domain.MicrosandboxCheckKVM] = func(ctx context.Context) domain.MicrosandboxCheck {
		time.Sleep(800 * time.Millisecond)
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed}
	}
	oldBudget := microsandboxProbeBudget
	microsandboxProbeBudget = 100 * time.Millisecond
	t.Cleanup(func() { microsandboxProbeBudget = oldBudget })

	started := time.Now()
	report := loop.executeRound(context.Background())
	elapsed := time.Since(started)
	if elapsed > microsandboxProbeBudget+250*time.Millisecond {
		t.Fatalf("round took %v with a %v budget; a probe that ignores its ctx must never stretch the round", elapsed, microsandboxProbeBudget)
	}
	if report.Ready() {
		t.Fatal("a round with unfinished probes must never be ready")
	}
	byKey := map[string]domain.MicrosandboxCheck{}
	for _, check := range report.Checks {
		byKey[check.Key] = check
	}
	if byKey[domain.MicrosandboxCheckRuntime].Status != domain.MicrosandboxCheckPassed {
		t.Fatal("finished checks must be kept as-is")
	}
	if byKey[domain.MicrosandboxCheckDocker].Status != domain.MicrosandboxCheckTimeout {
		t.Fatalf("probe honouring ctx must be timeout, got %s", byKey[domain.MicrosandboxCheckDocker].Status)
	}
	if byKey[domain.MicrosandboxCheckKVM].Status != domain.MicrosandboxCheckTimeout {
		t.Fatalf("probe ignoring ctx must still be recorded as timeout, got %s", byKey[domain.MicrosandboxCheckKVM].Status)
	}
	for _, key := range []string{domain.MicrosandboxCheckDocker, domain.MicrosandboxCheckKVM} {
		if !strings.Contains(byKey[key].Reason, "检测超时") || byKey[key].Fix == "" {
			t.Fatalf("timed-out %s must carry the 检测超时 reason and a fix hint: %+v", key, byKey[key])
		}
	}
}

// A CLI probe killed by its own 5s sub-timeout reads as 检测超时, never as a
// plain execution failure.
func TestProbeSubTimeoutReadsAsTimeout(t *testing.T) {
	bin := t.TempDir()
	script := filepath.Join(bin, "docker")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	loop := newTestReadinessLoop()
	loop.probes[domain.MicrosandboxCheckDocker] = func(ctx context.Context) domain.MicrosandboxCheck {
		sub, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		defer cancel()
		return probeDockerCheck(sub)
	}
	report := loop.executeRound(context.Background())
	for _, check := range report.Checks {
		if check.Key == domain.MicrosandboxCheckDocker {
			if check.Status != domain.MicrosandboxCheckTimeout || !strings.Contains(check.Reason, "检测超时") {
				t.Fatalf("killed docker probe = %+v, want timeout with 检测超时", check)
			}
			return
		}
	}
	t.Fatal("docker check missing from report")
}

func TestReadinessUnsupportedOSMarksOtherChecksNotApplicable(t *testing.T) {
	loop := newTestReadinessLoop()
	calls := map[string]int{}
	var mu sync.Mutex
	for key, probe := range loop.probes {
		probe := probe
		key := key
		loop.probes[key] = func(ctx context.Context) domain.MicrosandboxCheck {
			mu.Lock()
			calls[key]++
			mu.Unlock()
			return probe(ctx)
		}
	}
	loop.probes[domain.MicrosandboxCheckOSArch] = func(ctx context.Context) domain.MicrosandboxCheck {
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFailed, Reason: "仅 Linux 支持 Microsandbox，当前系统为 darwin"}
	}
	report := loop.executeRound(context.Background())
	if report.Ready() {
		t.Fatal("unsupported os_arch must fail the round")
	}
	for _, check := range report.Checks {
		if check.Key == domain.MicrosandboxCheckOSArch {
			if check.Status != domain.MicrosandboxCheckFailed {
				t.Fatalf("os_arch=%s, want failed", check.Status)
			}
			continue
		}
		if check.Status != domain.MicrosandboxCheckNotApplicable {
			t.Fatalf("%s=%s, want not_applicable on unsupported OS", check.Key, check.Status)
		}
		if calls[check.Key] != 0 {
			t.Fatalf("%s probe ran on an unsupported OS", check.Key)
		}
	}
}

func TestReadinessRoundIsSingleFlight(t *testing.T) {
	loop := newTestReadinessLoop()
	var probes int
	var mu sync.Mutex
	release := make(chan struct{})
	loop.probes[domain.MicrosandboxCheckDocker] = func(ctx context.Context) domain.MicrosandboxCheck {
		mu.Lock()
		probes++
		mu.Unlock()
		<-release
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed}
	}
	var wg sync.WaitGroup
	reports := make([]*domain.MicrosandboxReadiness, 3)
	for i := range reports {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			reports[i] = loop.run(context.Background())
		}(i)
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if probes != 1 {
		t.Fatalf("concurrent RunReadiness ran %d probe rounds, want 1", probes)
	}
	for i, report := range reports {
		if report != reports[0] {
			t.Fatalf("caller %d got a different report instance; concurrent refreshes must share one round", i)
		}
	}
}

func TestRequireMicrosandboxReadyRejectsFailingReport(t *testing.T) {
	loop := newTestReadinessLoop()
	loop.probes[domain.MicrosandboxCheckRuntime] = func(ctx context.Context) domain.MicrosandboxCheck {
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFailed, Reason: "未在本机找到 Microsandbox 运行时命令 msb"}
	}
	old := defaultReadinessLoop
	defaultReadinessLoop = loop
	t.Cleanup(func() { defaultReadinessLoop = old })
	err := RequireMicrosandboxReady(context.Background())
	if err == nil {
		t.Fatal("a failing runtime check must reject the launch gate")
	}
	var notReady ErrMicrosandboxNotReady
	if !asErr(err, &notReady) {
		t.Fatalf("error %v is not ErrMicrosandboxNotReady", err)
	}
	if !strings.Contains(notReady.Error(), "未在本机找到") {
		t.Fatalf("gate error must carry the failing reason, got %q", notReady.Error())
	}
}

func asErr(err error, target *ErrMicrosandboxNotReady) bool {
	if e, ok := err.(ErrMicrosandboxNotReady); ok {
		*target = e
		return true
	}
	return false
}

func TestLatestReadyRespectsTTL(t *testing.T) {
	loop := newTestReadinessLoop()
	loop.nowHook = func() time.Time { return time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC) }
	loop.run(context.Background())
	if !loop.latestReady() {
		t.Fatal("a fresh passing round must read as ready")
	}
	loop.nowHook = func() time.Time { return time.Date(2026, 1, 1, 1, 31, 0, 0, time.UTC) }
	if loop.latestReady() {
		t.Fatal("a report older than 30 minutes must read as stale, not ready")
	}
}

func TestMsbResourceExhaustionClassification(t *testing.T) {
	exhausted := classifyMsbResourceExhaustion([]byte("Error: failed to reserve memory for the sandbox: cannot allocate memory"), 2048)
	if exhausted == nil {
		t.Fatal("memory exhaustion output must classify as resources exhausted")
	}
	var typed ErrSandboxResourcesExhausted
	if !errorsAs(exhausted, &typed) {
		t.Fatalf("wrong error type %T", exhausted)
	}
	if typed.RequestedMiB != 2048 {
		t.Fatalf("requested=%d, want 2048", typed.RequestedMiB)
	}
	if typed.Detail == "" {
		t.Fatal("detail must carry the msb failure line")
	}
	if typed.Error() == "" || !strings.Contains(typed.Error(), "请求 2048 MiB") {
		t.Fatalf("the error must carry the request/available gap: %q", typed.Error())
	}
	if classifyMsbResourceExhaustion([]byte("image not found: some-image"), 2048) != nil {
		t.Fatal("ordinary failures must stay ordinary errors")
	}
	if classifyMsbResourceExhaustion([]byte("KVM is not available on this host"), 2048) == nil {
		t.Fatal("KVM capacity failures must classify as resources exhausted")
	}
	// A permissions problem naming /dev/kvm is configuration, not a host
	// capacity ceiling: it must keep the retry policy available.
	if classifyMsbResourceExhaustion([]byte("open /dev/kvm: permission denied"), 0) != nil {
		t.Fatal("a /dev/kvm permission error must not classify as resources exhausted")
	}
	disk := classifyMsbResourceExhaustion([]byte("error: io error: no space left on device"), 0)
	if disk == nil || !strings.Contains(disk.Error(), "磁盘空间不足") || strings.Contains(disk.Error(), "物理资源不足") {
		t.Fatalf("disk-full must be its own maintenance error, got %v", disk)
	}
	// A default-size profile has no explicit request: the message must still
	// report the measured host headroom instead of hiding it.
	defaultSized := classifyMsbResourceExhaustion([]byte("failed to reserve memory for the sandbox"), 0)
	if defaultSized == nil {
		t.Fatal("a default-profile memory failure must still classify")
	}
	var defaultTyped ErrSandboxResourcesExhausted
	if !errorsAs(defaultSized, &defaultTyped) {
		t.Fatalf("wrong error type %T", defaultSized)
	}
	if !strings.Contains(defaultTyped.Error(), "宿主机可用") {
		t.Fatalf("default-profile failures must report the host headroom: %q", defaultTyped.Error())
	}
	if defaultTyped.RequestedMiB != 0 {
		t.Fatalf("requested=%d, want 0 for the default profile", defaultTyped.RequestedMiB)
	}
}

func errorsAs(err error, target *ErrSandboxResourcesExhausted) bool {
	if e, ok := err.(ErrSandboxResourcesExhausted); ok {
		*target = e
		return true
	}
	return false
}
