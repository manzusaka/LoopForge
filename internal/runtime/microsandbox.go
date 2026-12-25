package runtime

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"os"
	"os/exec"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentflow/internal/domain"
)

// Legacy cached capability probe retained for FR-001 call sites and the
// registration path outside the readiness round framework.
var microsandboxAvailabilityProbe = probeMicrosandboxAvailability

var microsandboxAvailability struct {
	sync.Mutex
	checked time.Time
	ok      bool
}

// microsandboxRunnerVersion is what the runner_version check compares against
// domain.RunnerVersionMicrosandbox. Tests swap it for an older version.
var microsandboxRunnerVersion = domain.RunnerVersionMicrosandbox

// microsandboxProbeBudget bounds one full readiness round: a hanging probe
// (e.g. a stuck Docker daemon) is cancelled and recorded as timeout while
// already-finished checks stay in the report.
var microsandboxProbeBudget = 15 * time.Second

// microsandboxRoundMinInterval / microsandboxRoundMaxJitter schedule the
// background loop: each round starts 150s + rand(0,30s) after the previous
// round's start.
const (
	microsandboxRoundMinInterval = 150 * time.Second
	microsandboxRoundMaxJitter   = 30 * time.Second
)

func init() {
	if raw := strings.TrimSpace(os.Getenv("AGENTFLOW_MICROSANDBOX_PROBE_BUDGET")); raw != "" {
		if seconds, err := strconv.ParseFloat(raw, 64); err == nil && seconds > 0 {
			microsandboxProbeBudget = time.Duration(seconds * float64(time.Second))
		}
	}
}

// probeMicrosandboxAvailability is the pre-FR-002 conservative one-shot probe.
// Production admission now consumes structured readiness rounds instead; the
// function stays for callers that only need a quick boolean.
func probeMicrosandboxAvailability() bool {
	if goruntime.GOOS != "linux" || (goruntime.GOARCH != "amd64" && goruntime.GOARCH != "arm64") {
		return false
	}
	kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = kvm.Close()
	if _, err := exec.LookPath("msb"); err != nil || !DockerReady() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "msb", "--version").Run() == nil
}

// MicrosandboxAvailable performs a short-lived, read-only local capability
// probe with a 30-second cache. Missing, failed, or unknown prerequisites are
// conservatively false. Structured admission decisions must instead consume
// readiness rounds via RunReadiness / RequireMicrosandboxReady or
// MicrosandboxPlatformReady.
func MicrosandboxAvailable() bool {
	microsandboxAvailability.Lock()
	defer microsandboxAvailability.Unlock()
	if time.Since(microsandboxAvailability.checked) < 30*time.Second {
		return microsandboxAvailability.ok
	}
	microsandboxAvailability.checked = time.Now()
	microsandboxAvailability.ok = microsandboxAvailabilityProbe()
	return microsandboxAvailability.ok
}

// MicrosandboxPlatformReady reports whether the platform's own latest
// readiness round passed while still within the readiness TTL. The platform
// process runs the same background loop as a Runner (see httpapi.Server), so
// admission decisions on the control plane read its report.
func MicrosandboxPlatformReady() bool {
	return defaultReadinessLoop.latestReady()
}

// MicrosandboxPlatformState derives the platform execution node's readiness
// state from its own latest report. It reuses the Runner state derivation so
// platform and runner cards render identical precedence.
func MicrosandboxPlatformState() domain.MicrosandboxState {
	defaultReadinessLoop.mu.Lock()
	last, checking := defaultReadinessLoop.last, defaultReadinessLoop.inflight != nil
	defaultReadinessLoop.mu.Unlock()
	platform := domain.Runner{
		RunnerVersion:         domain.RunnerVersionMicrosandbox,
		OS:                    goruntime.GOOS,
		Status:                domain.RunnerStatusOnline,
		MicrosandboxReadiness: last,
		MicrosandboxChecking:  checking,
	}
	return platform.MicrosandboxReadinessState(defaultReadinessLoop.now())
}

// ErrMicrosandboxNotReady is returned before a Microsandbox VM is created when
// the authoritative runner-local recheck did not pass every check.
type ErrMicrosandboxNotReady struct {
	Report *domain.MicrosandboxReadiness
}

func (e ErrMicrosandboxNotReady) Error() string {
	return "Microsandbox 就绪检测未通过：" + e.Report.Summary()
}

// RunReadiness joins the round already in progress on this machine or starts a
// new one. It never returns a partial report: checks that exceeded the round
// budget are recorded as timeout.
func RunReadiness(ctx context.Context) (*domain.MicrosandboxReadiness, error) {
	return defaultReadinessLoop.run(ctx), nil
}

// RequireMicrosandboxReady is the authoritative pre-launch gate executed on
// the runner before any Microsandbox VM is created.
func RequireMicrosandboxReady(ctx context.Context) error {
	report := defaultReadinessLoop.run(ctx)
	if !report.Ready() {
		return ErrMicrosandboxNotReady{Report: report}
	}
	return nil
}

// ReadinessSnapshot returns the latest finished readiness round and whether a
// round is currently in progress. Daemons attach both to heartbeats.
func ReadinessSnapshot() (*domain.MicrosandboxReadiness, bool) {
	return defaultReadinessLoop.snapshot()
}

func (l *microsandboxReadinessLoop) snapshot() (*domain.MicrosandboxReadiness, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last, l.inflight != nil
}

// StartMicrosandboxReadinessLoop runs the background readiness loop until ctx
// is cancelled. onReport fires after every completed round so the caller can
// push the report to the server.
func StartMicrosandboxReadinessLoop(ctx context.Context, onReport func(*domain.MicrosandboxReadiness)) {
	go defaultReadinessLoop.loop(ctx, onReport)
}

type readinessRound struct {
	done   chan struct{}
	report *domain.MicrosandboxReadiness
}

type microsandboxReadinessLoop struct {
	mu       sync.Mutex
	inflight *readinessRound
	last     *domain.MicrosandboxReadiness
	// clock and randSource are injectable so tests can assert scheduling.
	clock      func() time.Time
	randSource func() time.Duration
	// probes maps a check key to its implementation. Tests replace entries.
	probes map[string]func(ctx context.Context) domain.MicrosandboxCheck
	// nowHook lets tests freeze TTL checks.
	nowHook func() time.Time
}

var defaultReadinessLoop = newMicrosandboxReadinessLoop()

func newMicrosandboxReadinessLoop() *microsandboxReadinessLoop {
	return &microsandboxReadinessLoop{
		randSource: func() time.Duration { return time.Duration(rand.Int63n(int64(microsandboxRoundMaxJitter))) },
		probes: map[string]func(ctx context.Context) domain.MicrosandboxCheck{
			domain.MicrosandboxCheckOSArch:        probeOSArchCheck,
			domain.MicrosandboxCheckRunnerVersion: probeRunnerVersionCheck,
			domain.MicrosandboxCheckKVM:           probeKVMCheck,
			domain.MicrosandboxCheckRuntime:       probeRuntimeCheck,
			domain.MicrosandboxCheckDocker:        probeDockerCheck,
		},
	}
}

func (l *microsandboxReadinessLoop) now() time.Time {
	if l.nowHook != nil {
		return l.nowHook()
	}
	return time.Now()
}

// latestReady reports whether the newest finished round passed while still
// within the readiness TTL. No probe runs here.
func (l *microsandboxReadinessLoop) latestReady() bool {
	l.mu.Lock()
	last := l.last
	l.mu.Unlock()
	if last == nil {
		return false
	}
	return last.Ready() && l.now().Sub(last.CheckedAt) <= domain.MicrosandboxReadinessTTL
}

// nextStart returns when the round after start should begin: 150 seconds plus
// a random 0-30 second jitter measured from the previous round's start, so
// observed inter-round intervals always fall inside [150s, 180s].
func (l *microsandboxReadinessLoop) nextStart(start time.Time) time.Time {
	return start.Add(microsandboxRoundMinInterval + l.randSource())
}

func (l *microsandboxReadinessLoop) loop(ctx context.Context, onReport func(*domain.MicrosandboxReadiness)) {
	start := l.now()
	for {
		report := l.run(ctx)
		if report != nil && onReport != nil {
			onReport(report)
		}
		next := l.nextStart(start)
		sleep := time.Until(next)
		if sleep > 0 {
			timer := time.NewTimer(sleep)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		} else if ctx.Err() != nil {
			return
		}
		start = next
	}
}

// run executes (or joins) one readiness round. Rounds are single-flight: the
// background loop, a manual refresh and a pre-launch gate on the same machine
// share one round of probes.
func (l *microsandboxReadinessLoop) run(ctx context.Context) *domain.MicrosandboxReadiness {
	l.mu.Lock()
	if l.inflight != nil {
		round := l.inflight
		l.mu.Unlock()
		select {
		case <-round.done:
		case <-ctx.Done():
			// The caller left, but the round itself is bounded by its own
			// budget; keep waiting so the caller never sees a partial report.
			<-round.done
		}
		return round.report
	}
	round := &readinessRound{done: make(chan struct{})}
	l.inflight = round
	l.mu.Unlock()
	round.report = l.executeRound(ctx)
	l.mu.Lock()
	l.last = round.report
	l.inflight = nil
	l.mu.Unlock()
	close(round.done)
	return round.report
}

func (l *microsandboxReadinessLoop) executeRound(ctx context.Context) *domain.MicrosandboxReadiness {
	startedAt := l.now()
	budget, cancel := context.WithTimeout(context.Background(), microsandboxProbeBudget)
	defer cancel()

	keys := make([]string, 0, len(l.probes))
	for key := range l.probes {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	// Wall-clock deadline: the report timestamps use the (injectable) clock,
	// but probe liveness must follow real time.
	deadline := time.Now().Add(microsandboxProbeBudget)
	osArch := l.probes[domain.MicrosandboxCheckOSArch](budget)
	results := map[string]domain.MicrosandboxCheck{domain.MicrosandboxCheckOSArch: osArch}
	if osArch.Status == domain.MicrosandboxCheckPassed {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for _, key := range keys {
			if key == domain.MicrosandboxCheckOSArch {
				continue
			}
			wg.Add(1)
			go func(key string) {
				defer wg.Done()
				check := l.probes[key](budget)
				// A probe returning after its budget expired lost its slot:
				// record timeout instead of a late, possibly stale result.
				if time.Now().After(deadline) && check.Status != domain.MicrosandboxCheckNotApplicable {
					check = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckTimeout, Reason: "检测超时"}
				}
				mu.Lock()
				results[key] = check
				mu.Unlock()
			}(key)
		}
		wg.Wait()
	} else {
		for _, key := range keys {
			if key == domain.MicrosandboxCheckOSArch {
				continue
			}
			results[key] = domain.MicrosandboxCheck{
				Key: key, Status: domain.MicrosandboxCheckNotApplicable,
				Reason: "仅 Linux x86_64/arm64 执行机器支持 Microsandbox",
			}
		}
	}
	// A probe that ignored its ctx (or a torn-down CLI) is still recorded as
	// timeout: it never blocks the round forever and never reads as passed.
	for _, key := range keys {
		if _, done := results[key]; !done {
			results[key] = domain.MicrosandboxCheck{
				Key: key, Status: domain.MicrosandboxCheckTimeout,
				Reason: "检测超时", Fix: "检查执行机负载后等待下一轮检测，或重启对应的守护进程",
			}
		}
	}
	finishedAt := l.now()
	checks := make([]domain.MicrosandboxCheck, 0, len(keys))
	for _, key := range keys {
		check := results[key]
		check.Key = key
		checks = append(checks, check)
	}
	report := &domain.MicrosandboxReadiness{
		StartedAt:  startedAt,
		CheckedAt:  finishedAt,
		DurationMs: finishedAt.Sub(startedAt).Milliseconds(),
		Checks:     checks,
	}
	log.Printf("microsandbox readiness round finished in %dms: problems=%d ready=%t",
		report.DurationMs, report.Problems(), report.Ready())
	return report
}

func probeOSArchCheck(ctx context.Context) domain.MicrosandboxCheck {
	if goruntime.GOOS != "linux" {
		return domain.MicrosandboxCheck{
			Status: domain.MicrosandboxCheckFailed,
			Reason: fmt.Sprintf("仅 Linux 支持 Microsandbox，当前系统为 %s", goruntime.GOOS),
			Fix:    "在 Linux x86_64/arm64 执行机器上运行 Microsandbox 任务",
		}
	}
	if goruntime.GOARCH != "amd64" && goruntime.GOARCH != "arm64" {
		return domain.MicrosandboxCheck{
			Status: domain.MicrosandboxCheckFailed,
			Reason: fmt.Sprintf("仅 x86_64/arm64 支持 Microsandbox，当前架构为 %s", goruntime.GOARCH),
			Fix:    "在 x86_64 或 arm64 执行机器上运行 Microsandbox 任务",
		}
	}
	return domain.MicrosandboxCheck{
		Status:  domain.MicrosandboxCheckPassed,
		Version: goruntime.GOOS + "/" + goruntime.GOARCH,
	}
}

func probeRunnerVersionCheck(ctx context.Context) domain.MicrosandboxCheck {
	if domain.RunnerVersionAtLeast(microsandboxRunnerVersion, domain.RunnerVersionMicrosandbox) {
		return domain.MicrosandboxCheck{
			Status:  domain.MicrosandboxCheckPassed,
			Version: microsandboxRunnerVersion,
		}
	}
	return domain.MicrosandboxCheck{
		Status: domain.MicrosandboxCheckFailed,
		Reason: fmt.Sprintf("Runner 版本 %s 低于最低要求 %s", microsandboxRunnerVersion, domain.RunnerVersionMicrosandbox),
		Fix:    "升级执行机器 Runner 至最低版本后重试",
	}
}

func probeKVMCheck(ctx context.Context) domain.MicrosandboxCheck {
	kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return domain.MicrosandboxCheck{
			Status: domain.MicrosandboxCheckFailed,
			Reason: "无法以读写方式打开 /dev/kvm：" + err.Error(),
			Fix:    "在开启 KVM 的 Linux 执行机器上运行，并确保 Runner 用户拥有 /dev/kvm 读写权限",
		}
	}
	_ = kvm.Close()
	return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed}
}

// probeRuntimeCheck goes beyond `msb --version`: a passing version banner does
// not prove the runtime is usable (e.g. an unprotected storage root), so a
// read-only image listing verifies the catalog works.
func probeRuntimeCheck(ctx context.Context) domain.MicrosandboxCheck {
	binary, err := exec.LookPath("msb")
	if err != nil {
		return domain.MicrosandboxCheck{
			Status: domain.MicrosandboxCheckFailed,
			Reason: "未在本机找到 Microsandbox 运行时命令 msb",
			Fix:    "在执行机器上安装 Microsandbox（msb）并加入 PATH",
		}
	}
	versionCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(versionCtx, binary, "--version").CombinedOutput()
	if err != nil {
		return msbRuntimeFailure("msb --version 执行失败："+err.Error(), output)
	}
	version := strings.TrimSpace(string(output))
	listCtx, cancelList := context.WithTimeout(ctx, 5*time.Second)
	defer cancelList()
	listOutput, err := exec.CommandContext(listCtx, binary, "image", "list").CombinedOutput()
	if err != nil {
		check := msbRuntimeFailure("msb image list 执行失败："+err.Error(), listOutput)
		if !strings.Contains(check.Reason, "msb doctor") {
			check.Fix = strings.TrimSpace(check.Fix + "；运行 msb doctor 核对存储目录权限")
		}
		return check
	}
	return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPassed, Version: version}
}

func msbRuntimeFailure(reason string, output []byte) domain.MicrosandboxCheck {
	if detail := strings.TrimSpace(string(output)); detail != "" {
		reason = reason + "：" + firstLine(detail)
	}
	return domain.MicrosandboxCheck{
		Status: domain.MicrosandboxCheckFailed,
		Reason: reason,
		Fix:    "按提示修复 Microsandbox 运行时（可用 msb doctor 诊断）",
	}
}

func firstLine(value string) string {
	value = strings.TrimSpace(value)
	if index := strings.IndexAny(value, "\r\n"); index >= 0 {
		value = strings.TrimSpace(value[:index])
	}
	if len(value) > 300 {
		value = value[:300]
	}
	return value
}

// probeDockerCheck re-checks the Docker daemon without the cached DockerReady
// value: a readiness round must reflect the current state.
func probeDockerCheck(ctx context.Context) domain.MicrosandboxCheck {
	versionCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(versionCtx, "docker", "version", "--format", "{{.Server.Version}}").CombinedOutput()
	if err != nil {
		return domain.MicrosandboxCheck{
			Status: domain.MicrosandboxCheckFailed,
			Reason: "Docker 构建环境不可用：" + err.Error(),
			Fix:    "启动 Docker 守护进程并确保 Runner 用户可访问",
		}
	}
	return domain.MicrosandboxCheck{
		Status:  domain.MicrosandboxCheckPassed,
		Version: strings.TrimSpace(string(output)),
	}
}
