package domain

import (
	"testing"
	"time"
)

func readyReport(now time.Time) *MicrosandboxReadiness {
	checkedAt := now.Add(-time.Minute)
	checks := []MicrosandboxCheck{
		{Key: MicrosandboxCheckOSArch, Status: MicrosandboxCheckPassed, Version: "linux/amd64"},
		{Key: MicrosandboxCheckRunnerVersion, Status: MicrosandboxCheckPassed, Version: RunnerVersionMicrosandbox},
		{Key: MicrosandboxCheckKVM, Status: MicrosandboxCheckPassed},
		{Key: MicrosandboxCheckRuntime, Status: MicrosandboxCheckPassed, Version: "msb 0.8.6"},
		{Key: MicrosandboxCheckDocker, Status: MicrosandboxCheckPassed, Version: "27.0"},
	}
	return &MicrosandboxReadiness{StartedAt: checkedAt.Add(-time.Second), CheckedAt: checkedAt, Checks: checks}
}

func TestMicrosandboxReadinessReadyProblemsSummary(t *testing.T) {
	now := time.Now()
	ready := readyReport(now)
	if !ready.Ready() || ready.Problems() != 0 || ready.Summary() != "" {
		t.Fatalf("ready report: ready=%t problems=%d summary=%q", ready.Ready(), ready.Problems(), ready.Summary())
	}
	failed := readyReport(now)
	failed.Checks[2] = MicrosandboxCheck{Key: MicrosandboxCheckKVM, Status: MicrosandboxCheckFailed, Reason: "无法以读写方式打开 /dev/kvm"}
	failed.Checks[4] = MicrosandboxCheck{Key: MicrosandboxCheckDocker, Status: MicrosandboxCheckTimeout, Reason: "检测超时"}
	if failed.Ready() {
		t.Fatal("failed and timeout checks must never count as ready")
	}
	if failed.Problems() != 2 {
		t.Fatalf("problems=%d, want 2", failed.Problems())
	}
	summary := failed.Summary()
	for _, want := range []string{"Linux KVM（/dev/kvm）", "检测超时", "无法以读写方式打开"} {
		if !contains(summary, want) {
			t.Fatalf("summary %q misses %q", summary, want)
		}
	}
	var nilReport *MicrosandboxReadiness
	if nilReport.Ready() || nilReport.Summary() == "" {
		t.Fatal("nil report must not be ready and must explain itself")
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (haystack == needle || indexOf(haystack, needle) >= 0)
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

func TestRunnerMicrosandboxReadinessStateOrder(t *testing.T) {
	now := time.Now()
	newRunner := func() Runner {
		return Runner{OS: "linux", Arch: "amd64", RunnerVersion: RunnerVersionMicrosandbox, Status: RunnerStatusOnline}
	}
	// Version gate wins over everything, including a passing report.
	oldRunner := newRunner()
	oldRunner.RunnerVersion = "0.13.8"
	oldRunner.MicrosandboxReadiness = readyReport(now)
	if got := oldRunner.MicrosandboxReadinessState(now); got != MicrosandboxStateUpgradeRunner {
		t.Fatalf("old runner state=%s, want upgrade_runner", got)
	}
	// Missing report.
	unknown := newRunner()
	if got := unknown.MicrosandboxReadinessState(now); got != MicrosandboxStateUnknown {
		t.Fatalf("unknown state=%s, want unknown", got)
	}
	// Unsupported OS/arch comes from the os_arch check, not from Status.
	unsupported := newRunner()
	unsupported.OS = "darwin"
	unsupported.MicrosandboxReadiness = readyReport(now)
	unsupported.MicrosandboxReadiness.Checks[0] = MicrosandboxCheck{Key: MicrosandboxCheckOSArch, Status: MicrosandboxCheckFailed, Reason: "仅 Linux 支持"}
	if got := unsupported.MicrosandboxReadinessState(now); got != MicrosandboxStateUnsupported {
		t.Fatalf("unsupported state=%s, want unsupported", got)
	}
	// Checking precedes stale.
	checking := newRunner()
	checking.MicrosandboxReadiness = readyReport(now.Add(-MicrosandboxReadinessTTL - time.Minute))
	checking.MicrosandboxChecking = true
	if got := checking.MicrosandboxReadinessState(now); got != MicrosandboxStateChecking {
		t.Fatalf("checking state=%s, want checking", got)
	}
	// Stale reports never gate admission, independent of online status.
	stale := newRunner()
	stale.MicrosandboxReadiness = readyReport(now.Add(-MicrosandboxReadinessTTL - time.Minute))
	if got := stale.MicrosandboxReadinessState(now); got != MicrosandboxStateStale {
		t.Fatalf("stale state=%s, want stale", got)
	}
	stale.Status = RunnerStatusOffline
	if got := stale.MicrosandboxReadinessState(now); got != MicrosandboxStateStale {
		t.Fatalf("offline stale state=%s, want stale (readiness is independent of status)", got)
	}
	// Ready and not_ready.
	ready := newRunner()
	ready.MicrosandboxReadiness = readyReport(now)
	if got := ready.MicrosandboxReadinessState(now); got != MicrosandboxStateReady {
		t.Fatalf("ready state=%s, want ready", got)
	}
	if !ready.SupportsMicrosandbox() {
		t.Fatal("ready online linux runner must support microsandbox")
	}
	notReady := newRunner()
	notReady.MicrosandboxReadiness = readyReport(now)
	notReady.MicrosandboxReadiness.Checks[4] = MicrosandboxCheck{Key: MicrosandboxCheckDocker, Status: MicrosandboxCheckFailed, Reason: "Docker 构建环境不可用"}
	if got := notReady.MicrosandboxReadinessState(now); got != MicrosandboxStateNotReady {
		t.Fatalf("not_ready state=%s, want not_ready", got)
	}
	if notReady.SupportsMicrosandbox() {
		t.Fatal("a failing check must disqualify the runner")
	}
	offline := newRunner()
	offline.MicrosandboxReadiness = readyReport(now)
	offline.Status = RunnerStatusOffline
	if offline.SupportsMicrosandbox() {
		t.Fatal("offline runners never qualify")
	}
}

func TestMicrosandboxReadinessTimeoutIsNotPassed(t *testing.T) {
	now := time.Now()
	report := readyReport(now)
	report.Checks[3] = MicrosandboxCheck{Key: MicrosandboxCheckRuntime, Status: MicrosandboxCheckTimeout, Reason: "检测超时"}
	if report.Ready() {
		t.Fatal("timeout must never read as passed")
	}
}

func TestMicrosandboxReadinessRequiresAllFiveChecks(t *testing.T) {
	now := time.Now()
	partial := readyReport(now)
	partial.Checks = partial.Checks[:2] // only os_arch + runner_version passed
	if partial.Ready() {
		t.Fatal("a report missing three of the five checks must never read as ready")
	}
	duplicated := readyReport(now)
	duplicated.Checks = append(duplicated.Checks, duplicated.Checks[4])
	if duplicated.Ready() {
		t.Fatal("a duplicated check key must never read as ready")
	}
}

func TestMicrosandboxReadinessOSArchTimeoutIsNotUnsupported(t *testing.T) {
	now := time.Now()
	runner := Runner{OS: "linux", Arch: "amd64", RunnerVersion: RunnerVersionMicrosandbox, Status: RunnerStatusOnline}
	report := readyReport(now)
	report.Checks[0] = MicrosandboxCheck{Key: MicrosandboxCheckOSArch, Status: MicrosandboxCheckTimeout, Reason: "检测超时"}
	runner.MicrosandboxReadiness = report
	if got := runner.MicrosandboxReadinessState(now); got != MicrosandboxStateNotReady {
		t.Fatalf("os_arch timeout state=%s, want not_ready (unsupported is for explicit failures)", got)
	}
	summary := runner.MicrosandboxReadiness.Summary()
	if !contains(summary, "操作系统/架构") || !contains(summary, "检测超时") {
		t.Fatalf("summary %q must name the timed-out os_arch check", summary)
	}
}

func TestMicrosandboxAdmissionReadyIgnoresTransientChecking(t *testing.T) {
	now := time.Now()
	runner := Runner{OS: "linux", Arch: "amd64", RunnerVersion: RunnerVersionMicrosandbox, Status: RunnerStatusOnline,
		MicrosandboxReadiness: readyReport(now)}
	if !runner.MicrosandboxAdmissionReady(now) {
		t.Fatal("a fresh passing report must qualify admission")
	}
	runner.MicrosandboxChecking = true
	if !runner.MicrosandboxAdmissionReady(now) {
		t.Fatal("a transient checking flag must not fail admission when the last report passed")
	}
	if runner.MicrosandboxReadinessState(now) != MicrosandboxStateChecking {
		t.Fatal("the visible state must still read as checking for display")
	}
	if runner.SupportsMicrosandbox() {
		t.Fatal("SupportsMicrosandbox keeps its strict non-checking semantics")
	}
	stale := runner
	stale.MicrosandboxReadiness = readyReport(now.Add(-MicrosandboxReadinessTTL - time.Minute))
	if stale.MicrosandboxAdmissionReady(now) {
		t.Fatal("a stale report must not qualify admission")
	}
	noReport := Runner{OS: "linux", RunnerVersion: RunnerVersionMicrosandbox, Status: RunnerStatusOnline}
	if noReport.MicrosandboxAdmissionReady(now) {
		t.Fatal("a runner without a report must not qualify admission")
	}
}
