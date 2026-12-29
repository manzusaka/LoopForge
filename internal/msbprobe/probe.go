package msbprobe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"agentflow/internal/domain"
)

// CommandSpec describes one direct exec invocation (never via a shell).
type CommandSpec struct {
	Name  string
	Args  []string
	Stdin string
	Dir   string
}

type CommandOutput struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Err      error
}

type CommandRunner func(ctx context.Context, spec CommandSpec) CommandOutput

// Config configures a local Microsandbox readiness probe.
type Config struct {
	Interval         time.Duration
	Timeout          time.Duration
	MinRunnerVersion string
	MinMsbVersion    string
	RunnerVersion    string
	OS               string
	Arch             string
	ProbeToken       string
	InstanceID       string

	CommandRunner CommandRunner
	StatFunc      func(name string) (os.FileInfo, error)
	NowFunc       func() time.Time
	LookPathFunc  func(name string) (string, error)
	EnvLookup     func(key string) string
}

func (c Config) withDefaults() Config {
	if c.Interval <= 0 {
		c.Interval = 60 * time.Second
	}
	if c.Timeout <= 0 {
		c.Timeout = 30 * time.Second
	}
	if c.Timeout > c.Interval {
		c.Timeout = c.Interval
	}
	if c.MinRunnerVersion == "" {
		c.MinRunnerVersion = domain.RunnerVersionMicrosandbox
	}
	if c.MinMsbVersion == "" {
		c.MinMsbVersion = domain.MicrosandboxMinMsbVersion
	}
	if c.RunnerVersion == "" {
		c.RunnerVersion = domain.RunnerVersionMicrosandbox
	}
	if c.OS == "" {
		c.OS = runtime.GOOS
	}
	if c.Arch == "" {
		c.Arch = runtime.GOARCH
	}
	if c.NowFunc == nil {
		c.NowFunc = time.Now
	}
	if c.StatFunc == nil {
		c.StatFunc = os.Stat
	}
	if c.EnvLookup == nil {
		c.EnvLookup = os.Getenv
	}
	if c.CommandRunner == nil {
		c.CommandRunner = defaultCommandRunner
		if c.LookPathFunc == nil {
			c.LookPathFunc = exec.LookPath
		}
	} else if c.LookPathFunc == nil {
		c.LookPathFunc = func(name string) (string, error) { return name, nil }
	}
	return c
}

func defaultCommandRunner(ctx context.Context, spec CommandSpec) CommandOutput {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	cmd.Dir = spec.Dir
	if cmd.Dir == "" {
		cmd.Dir = os.TempDir()
	}
	if spec.Stdin != "" {
		cmd.Stdin = strings.NewReader(spec.Stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return CommandOutput{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: exitCode, Err: err}
}

type cmdResult struct {
	out      CommandOutput
	timedOut bool
}

func runCommand(ctx context.Context, runner CommandRunner, budget time.Duration, name string, args []string, stdin string) cmdResult {
	runCtx := ctx
	cancel := func() {}
	if budget > 0 {
		runCtx, cancel = context.WithTimeout(ctx, budget)
	}
	defer cancel()
	out := runner(runCtx, CommandSpec{Name: name, Args: args, Stdin: stdin, Dir: os.TempDir()})
	timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded) || errors.Is(out.Err, context.DeadlineExceeded)
	return cmdResult{out: out, timedOut: timedOut}
}

var versionOutputRE = regexp.MustCompile(`\bv?(\d+\.\d+(?:\.\d+){0,2})\b`)

func parseMsbVersion(out string) string {
	m := versionOutputRE.FindStringSubmatch(out)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// Probe executes one host-only Microsandbox readiness check. It never starts a
// VM, never passes --fix, and never builds a persisted test image.
func Probe(ctx context.Context, rawCfg Config) domain.RunnerMicrosandboxReport {
	cfg := rawCfg.withDefaults()
	pctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	runnerCheck := domain.MicrosandboxCheck{
		Status: domain.MicrosandboxCheckPass, Code: domain.MicrosandboxCodeOK, Reason: "Runner 版本满足要求",
	}
	if !domain.VersionAtLeast(cfg.RunnerVersion, cfg.MinRunnerVersion) {
		runnerCheck = domain.MicrosandboxCheck{
			Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeRunnerVersionLow,
			Reason: domain.SanitizeReasonText("Runner 版本未达到 Microsandbox 最低要求（需 Runner ≥ " + cfg.MinRunnerVersion + "）"),
		}
	}

	normArch, supported, sysCode := domain.SupportedMicrosandboxHost(cfg.OS, cfg.Arch)
	if !supported {
		na := domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeNotApplicable, Reason: "当前系统或架构不支持 Microsandbox"}
		return domain.SanitizeMicrosandboxReport(domain.RunnerMicrosandboxReport{
			ProbeToken: cfg.ProbeToken, InstanceID: cfg.InstanceID, ProbedAt: cfg.NowFunc().UTC(),
			OS: cfg.OS, Arch: normArch, RunnerVersion: cfg.RunnerVersion, Ready: false,
			Checks:     domain.MicrosandboxChecks{KVM: na, Runtime: na, DockerBuild: na, RunnerVersion: runnerCheck},
			ReasonCode: sysCode, Reason: "仅支持开启 KVM 的 Linux（x86_64 / arm64）执行机器",
		})
	}

	var wg sync.WaitGroup
	var kvmCheck, runtimeCheck, dockerCheck domain.MicrosandboxCheck
	var msbVersion string
	wg.Add(2)
	go func() {
		defer wg.Done()
		kvmCheck, runtimeCheck, msbVersion = probeMsbAndKVM(pctx, cfg)
	}()
	go func() {
		defer wg.Done()
		dockerCheck = probeDocker(pctx, cfg)
	}()
	wg.Wait()

	checks := domain.MicrosandboxChecks{KVM: kvmCheck, Runtime: runtimeCheck, DockerBuild: dockerCheck, RunnerVersion: runnerCheck}
	items := []domain.MicrosandboxCheck{kvmCheck, runtimeCheck, dockerCheck, runnerCheck}
	ready := true
	var firstCode string
	var reasons []string
	for _, item := range items {
		if item.Status != domain.MicrosandboxCheckPass {
			ready = false
			if firstCode == "" {
				firstCode = item.Code
			}
			if item.Reason != "" {
				reasons = append(reasons, item.Reason)
			}
		}
	}
	if ready {
		firstCode = domain.MicrosandboxCodeOK
	}
	reasonText := strings.Join(reasons, "；")
	if ready {
		reasonText = "四项检查全部通过"
	}
	return domain.SanitizeMicrosandboxReport(domain.RunnerMicrosandboxReport{
		ProbeToken: cfg.ProbeToken, InstanceID: cfg.InstanceID, ProbedAt: cfg.NowFunc().UTC(),
		OS: cfg.OS, Arch: cfg.Arch, RunnerVersion: cfg.RunnerVersion, MsbVersion: msbVersion, Ready: ready,
		Checks: checks, ReasonCode: firstCode, Reason: reasonText,
	})
}

func probeMsbAndKVM(ctx context.Context, cfg Config) (domain.MicrosandboxCheck, domain.MicrosandboxCheck, string) {
	_, statErr := cfg.StatFunc("/dev/kvm")
	deviceMissing := errors.Is(statErr, fs.ErrNotExist) || errors.Is(statErr, os.ErrNotExist)

	if _, err := cfg.LookPathFunc("msb"); err != nil {
		kvm := domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeKVMUnconfirmed, Reason: "已检查 /dev/kvm，但未完成 KVM 访问权限自检"}
		if deviceMissing {
			kvm = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeKVMMissing, Reason: "缺少 /dev/kvm 虚拟化设备"}
		}
		rt := domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeMSBMissing, Reason: "未找到可执行的 msb CLI"}
		return kvm, rt, ""
	}

	ver := runCommand(ctx, cfg.CommandRunner, 5*time.Second, "msb", []string{"--version"}, "")
	msbMissing := errors.Is(ver.out.Err, exec.ErrNotFound) || ver.out.ExitCode == 127
	msbVersion := parseMsbVersion(ver.out.Stdout + "\n" + ver.out.Stderr)

	var docRes DoctorResult
	var docRan bool
	if !msbMissing {
		doc := runCommand(ctx, cfg.CommandRunner, 0, "msb", []string{"doctor"}, "")
		docRan = true
		docRes = ParseDoctorOutput(doc.out.Stdout, doc.out.Stderr, doc.out.ExitCode, doc.timedOut || errors.Is(ctx.Err(), context.DeadlineExceeded))
	}

	// KVM combination rules.
	var kvm domain.MicrosandboxCheck
	switch {
	case deviceMissing:
		kvm = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeKVMMissing, Reason: "缺少 /dev/kvm 虚拟化设备"}
	case docRan && docRes.KVMFailure:
		kvm = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: docRes.KVMFailureCode, Reason: docRes.KVMFailureReason}
	case docRan && !msbMissing && docRes.KVMAccessOK:
		kvm = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPass, Code: domain.MicrosandboxCodeOK, Reason: "KVM 设备与访问权限正常"}
	case docRan && !msbMissing && !docRes.TimedOut && docRes.RuntimeOK && docRes.HostReady:
		kvm = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPass, Code: domain.MicrosandboxCodeOK, Reason: "KVM 宿主机自检通过"}
	default:
		kvm = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeKVMUnconfirmed, Reason: "/dev/kvm 状态未完成访问权限自检确认"}
	}

	// Runtime combination rules.
	var rt domain.MicrosandboxCheck
	switch {
	case msbMissing:
		rt = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeMSBMissing, Reason: "未找到可执行的 msb CLI"}
	case docRan && docRes.RuntimeFailure:
		reason := "运行时组件检查未通过"
		if len(docRes.RuntimeComponents) > 0 {
			reason = "运行时组件检查未通过：" + strings.Join(docRes.RuntimeComponents, ", ")
		}
		rt = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeMSBRuntimeUnhealthy, Reason: reason}
	case msbVersion == "":
		rt = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeMSBVersionUnparsable, Reason: "msb 版本无法解析，运行时未确认通过"}
	case !domain.VersionAtLeast(msbVersion, cfg.MinMsbVersion):
		rt = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeMSBVersionLow, Reason: domain.SanitizeReasonText(fmt.Sprintf("msb 版本 %s 低于最低兼容版本 %s", msbVersion, cfg.MinMsbVersion))}
	case docRes.TimedOut:
		rt = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeMSBDoctorTimeout, Reason: "msb doctor 自检超时，运行时尚未确认"}
	case docRes.RuntimeOK:
		rt = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPass, Code: domain.MicrosandboxCodeOK, Reason: "msb 与运行时组件自检通过"}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		rt = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeMSBDoctorTimeout, Reason: "msb doctor 自检超时，运行时尚未确认"}
	default:
		rt = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeMSBDoctorUnparseable, Reason: "msb doctor 自检异常退出或输出无法解析，运行时未确认"}
	}
	return kvm, rt, msbVersion
}

func probeDocker(ctx context.Context, cfg Config) domain.MicrosandboxCheck {
	if _, err := cfg.LookPathFunc("docker"); err != nil {
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeDockerCLIMissing, Reason: "未找到 Docker CLI"}
	}
	endpoint := strings.TrimSpace(cfg.EnvLookup("DOCKER_HOST"))
	if endpoint == "" {
		insp := runCommand(ctx, cfg.CommandRunner, 5*time.Second, "docker", []string{"context", "inspect", "--format", "{{.Endpoints.docker.Host}}"}, "")
		if insp.out.ExitCode == 0 && insp.out.Err == nil {
			endpoint = strings.TrimSpace(strings.SplitN(insp.out.Stdout, "\n", 2)[0])
		} else if strings.TrimSpace(cfg.EnvLookup("DOCKER_CONTEXT")) != "" {
			if insp.timedOut || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeDockerProbeTimeout, Reason: "Docker 上下文探测超时"}
			}
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeDockerDaemonStopped, Reason: "指定 Docker 上下文不可用，无法连接本机守护进程"}
		}
	}
	if endpoint == "" {
		endpoint = "unix:///var/run/docker.sock"
	}
	if !strings.HasPrefix(endpoint, "unix://") {
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeDockerRemoteOnly, Reason: "当前 Docker 上下文指向非本机 unix socket，需使用本机 Docker 守护进程"}
	}

	info := runCommand(ctx, cfg.CommandRunner, 8*time.Second, "docker", []string{"info", "--format", "{{.ServerVersion}}|{{.OSType}}|{{.Driver}}"}, "")
	if info.out.ExitCode != 0 || info.out.Err != nil {
		combined := strings.ToLower(info.out.Stdout + "\n" + info.out.Stderr)
		if strings.Contains(combined, "permission denied") {
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeDockerPermission, Reason: "当前执行身份无 Docker socket 访问权限，请加入 docker 用户组或授权后重试"}
		}
		if info.timedOut || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeDockerProbeTimeout, Reason: "Docker 守护进程状态探测超时"}
		}
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeDockerDaemonStopped, Reason: "无法连接本机 Docker 守护进程或获取状态失败"}
	}
	if strings.TrimSpace(strings.SplitN(info.out.Stdout, "|", 2)[0]) == "" {
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeDockerDaemonStopped, Reason: "本机 Docker 守护进程未返回有效服务版本"}
	}

	bx := runCommand(ctx, cfg.CommandRunner, 5*time.Second, "docker", []string{"buildx", "version"}, "")
	if bx.out.ExitCode != 0 || bx.out.Err != nil {
		if bx.timedOut || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeDockerProbeTimeout, Reason: "Docker buildx 探测超时"}
		}
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeDockerBuild, Reason: "Docker buildx 构建插件不可用"}
	}

	buildBudget := 15 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		rem := time.Until(dl)
		if rem < buildBudget {
			buildBudget = rem
		}
	}
	build := runCommand(ctx, cfg.CommandRunner, buildBudget, "docker",
		[]string{"buildx", "build", "--call=check", "--progress=plain", "-o", "type=oci,dest=/dev/null", "-"}, "FROM scratch\n")
	if build.timedOut || errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(build.out.Err, context.DeadlineExceeded) {
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeDockerCheckTimeout, Reason: "Docker 构建与导出检查超时，结果未确认"}
	}
	if build.out.ExitCode != 0 || build.out.Err != nil {
		lower := strings.ToLower(build.out.Stdout + "\n" + build.out.Stderr)
		earlyFail := strings.Contains(lower, "load build definition") || strings.Contains(lower, "load dockerfile")
		if !earlyFail && (strings.Contains(lower, "exporting") || strings.Contains(lower, "exporter") || strings.Contains(lower, "sending tarball")) {
			return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeDockerExport, Reason: "Docker OCI 导出能力不可用"}
		}
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: domain.MicrosandboxCodeDockerBuild, Reason: "Docker 本地构建能力不可用"}
	}
	return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPass, Code: domain.MicrosandboxCodeOK, Reason: "本机 Docker 守护进程、构建与导出能力正常"}
}
