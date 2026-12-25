package engine

import (
	"cmp"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

// Tests replace these narrow read-only probes; production reads the
// platform's own readiness report (the platform process runs the same
// background readiness loop as a Runner).
var (
	microsandboxPlatformAvailable = runtime.MicrosandboxPlatformReady
)

// MicrosandboxUnavailableReasons renders why a runner cannot run Microsandbox
// right now, in the shared wording used by immediate rejections, pinned-queue
// evaluation, preflight issues and conversation errors.
func MicrosandboxUnavailableReasons(runner domain.Runner, now time.Time) []string {
	reasons := microsandboxUnavailableReasons(runner, now)
	if len(reasons) == 0 {
		return nil
	}
	return reasons
}

// microsandboxUnavailableReasons returns an empty slice when the runner may
// run Microsandbox right now; callers treat empty as available. A completed
// passing report inside the readiness TTL qualifies even while a background
// round is in flight: a transient checking heartbeat must never fail a queued
// run or reject a start (the authoritative runner-local recheck before any VM
// creation protects the launch itself).
func microsandboxUnavailableReasons(runner domain.Runner, now time.Time) []string {
	if runner.MicrosandboxAdmissionReady(now) {
		return nil
	}
	if runner.Status != domain.RunnerStatusOnline {
		return []string{"执行机器离线，请先在该机器上启动执行机器服务"}
	}
	switch runner.MicrosandboxReadinessState(now) {
	case domain.MicrosandboxStateUpgradeRunner:
		version := runner.RunnerVersion
		if version == "" {
			version = "未知"
		}
		return []string{"Runner 版本 " + version + " 过低（Microsandbox 需要 " + domain.RunnerVersionMicrosandbox + " 及以上），请升级执行机器"}
	case domain.MicrosandboxStateUnknown:
		return []string{"尚未上报 Microsandbox 就绪检测结果，请升级执行机器并等待下一轮检测"}
	case domain.MicrosandboxStateUnsupported:
		return []string{"不支持 Microsandbox（仅限开启 KVM 的 Linux x86_64/arm64 执行机器）"}
	case domain.MicrosandboxStateChecking:
		return []string{"正在检测 Microsandbox 就绪状态，请稍后重试"}
	case domain.MicrosandboxStateStale:
		return []string{"Microsandbox 就绪检测结果已过期，请等待下一轮检测或手动刷新"}
	default:
		summary := runner.MicrosandboxReadiness.Summary()
		if summary == "" {
			summary = "就绪检测未通过"
		}
		return []string{summary, "修复后重试；后台就绪检测通过后即可使用"}
	}
}

// MicrosandboxUnavailableMessage renders the shared conversation-workspace
// sentence for a bound machine. Empty when the runner is ready.
func MicrosandboxUnavailableMessage(runner domain.Runner, now time.Time) string {
	reasons := microsandboxUnavailableReasons(runner, now)
	if len(reasons) == 0 {
		return ""
	}
	return microsandboxUnavailableMessage(cmp.Or(runner.Name, runner.ID), runner, now)
}

func microsandboxUnavailableMessage(runnerName string, runner domain.Runner, now time.Time) string {
	reasons := microsandboxUnavailableReasons(runner, now)
	if len(reasons) == 0 {
		return ""
	}
	fix := "修复"
	switch runner.MicrosandboxReadinessState(now) {
	case domain.MicrosandboxStateUpgradeRunner, domain.MicrosandboxStateUnknown:
		fix = "升级执行机器"
	case domain.MicrosandboxStateUnsupported:
		fix = "更换为支持 Microsandbox 的 Linux 执行机器"
	case domain.MicrosandboxStateStale, domain.MicrosandboxStateChecking:
		fix = "等待下一轮检测或刷新"
	default:
		fix = "修复以上问题"
	}
	message := "无法启动 Microsandbox：绑定的执行机器 " + runnerName + " "
	message += strings.Join(reasons, "；")
	message += "。系统不会降级为 Docker 或系统轻量隔离，" + fix + "后重试。"
	return message
}

// MicrosandboxPlatformUnavailableMessage renders why the platform execution
// node cannot start a Microsandbox workspace right now, using its own latest
// readiness report. Empty when the platform is ready.
func MicrosandboxPlatformUnavailableMessage() string {
	if microsandboxPlatformAvailable() {
		return ""
	}
	reasons := microsandboxPlatformReasons()
	fix := "修复"
	switch runtime.MicrosandboxPlatformState() {
	case domain.MicrosandboxStateUpgradeRunner, domain.MicrosandboxStateUnknown:
		fix = "升级或部署执行环境"
	case domain.MicrosandboxStateUnsupported:
		fix = "更换为支持 Microsandbox 的 Linux 执行机器"
	case domain.MicrosandboxStateStale, domain.MicrosandboxStateChecking:
		fix = "等待下一轮检测或刷新"
	}
	message := "无法启动 Microsandbox：平台执行机器 " + strings.Join(reasons, "；")
	message += "。系统不会降级为 Docker 或系统轻量隔离，" + fix + "后重试。"
	return message
}

// microsandboxPlatformReasons explains the platform node's Microsandbox
// unavailability with the same wording a Runner card would show.
func microsandboxPlatformReasons() []string {
	switch runtime.MicrosandboxPlatformState() {
	case domain.MicrosandboxStateChecking:
		return []string{"正在检测 Microsandbox 就绪状态，请稍后重试"}
	case domain.MicrosandboxStateStale:
		return []string{"Microsandbox 就绪检测结果已过期，请等待下一轮检测或手动刷新"}
	case domain.MicrosandboxStateNotReady:
		summary := runtime.MicrosandboxPlatformReport().Summary()
		if summary == "" {
			summary = "就绪检测未通过"
		}
		return []string{summary, "修复后重试；后台就绪检测通过后即可使用"}
	default:
		return []string{"当前不支持 Microsandbox（仅限开启 KVM 的 Linux x86_64/arm64 执行机器）"}
	}
}
