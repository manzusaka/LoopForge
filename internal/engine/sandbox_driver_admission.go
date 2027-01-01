package engine

import (
	"fmt"
	"strings"

	"agentflow/internal/apperr"
	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

// sandboxAdmissionTarget identifies one concrete execution machine. The
// runner snapshot must come from a repo read so OnlineSeq and the attached
// Microsandbox report reflect the current online epoch. Local marks the
// platform host pseudo-target (no runner record).
type sandboxAdmissionTarget struct {
	runner domain.Runner
	local  bool
}

type driverAdmissionVerdict struct {
	allowed bool
	reason  string
}

// sandboxDriverAdmission answers only whether a given target can use a given
// sandbox driver and why not. Authorization, sandbox selection, load ranking,
// capacity limits and queueing stay with their existing owners (NFR-004).
// Implementations are pure in-memory functions: no DB, model or probe calls.
type sandboxDriverAdmission interface {
	evaluate(target sandboxAdmissionTarget) driverAdmissionVerdict
}

type microsandboxDriverAdmission struct{}

func microsandboxStatusPtr(r domain.Runner) *domain.MicrosandboxStatus {
	if r.Microsandbox == nil {
		return nil
	}
	return &r.Microsandbox.MicrosandboxStatus
}

func (microsandboxDriverAdmission) evaluate(target sandboxAdmissionTarget) driverAdmissionVerdict {
	r := target.runner
	st := microsandboxStatusPtr(r)
	if domain.MicrosandboxEffectiveReady(r, st) {
		return driverAdmissionVerdict{allowed: true}
	}
	switch {
	case target.local || r.ID == "":
		return driverAdmissionVerdict{reason: "平台服务端本机未关联 Microsandbox 执行机器报告，请使用具备当前周期检查结果的就绪执行机器"}
	case r.Status != domain.RunnerStatusOnline:
		return driverAdmissionVerdict{reason: "执行机器当前不在线，无法启动 Microsandbox 环境"}
	}
	switch domain.ClassifyMicrosandboxSupport(r) {
	case domain.MicrosandboxSupportUnsupportedPlatform:
		return driverAdmissionVerdict{reason: "执行机器平台或架构不支持 Microsandbox（支持 Linux amd64/x86_64/arm64/aarch64 与原生 Apple Silicon macOS arm64/aarch64）"}
	case domain.MicrosandboxSupportRunnerUnknown:
		// Unknown version must never fall through to a Doctor/Docker failure hint.
		return driverAdmissionVerdict{reason: "无法识别执行机器的 Runner 版本，不能确认 Microsandbox 支持，请升级 Runner 至 " + domain.RunnerVersionMicrosandbox + " 或更新版本"}
	case domain.MicrosandboxSupportRunnerOutdated:
		return driverAdmissionVerdict{reason: fmt.Sprintf("执行机器 Runner 版本 %s 低于 Microsandbox 最低版本 %s，请升级 Runner 后重试", r.RunnerVersion, domain.RunnerVersionMicrosandbox)}
	}
	if st == nil || st.CheckedAt == nil || r.OnlineSeq <= 0 || st.OnlineSeq != r.OnlineSeq {
		return driverAdmissionVerdict{reason: "该执行机器尚无本次上线周期的有效 Microsandbox 检查结果，请等待当前在线周期的探测报告完成后重试"}
	}
	msg := domain.BuildMicrosandboxMessage(st.DoctorReady, st.DockerReady)
	if msg == "" {
		msg = domain.MicrosandboxMsgDoctor
	}
	return driverAdmissionVerdict{reason: "Microsandbox 未就绪：" + msg}
}

type dockerDriverAdmission struct {
	localDockerOK func() bool
}

func (d dockerDriverAdmission) evaluate(target sandboxAdmissionTarget) driverAdmissionVerdict {
	if target.local || target.runner.ID == "" {
		ok := d.localDockerOK
		if ok == nil || ok() {
			return driverAdmissionVerdict{allowed: true}
		}
		return driverAdmissionVerdict{reason: "平台当前无法连接 Docker，请修复执行环境或选择其他沙箱"}
	}
	// Docker is supported by default on remote runners, matching candidateSupportsSandbox.
	return driverAdmissionVerdict{allowed: true}
}

type nativeDriverAdmission struct {
	driver        string
	localNativeOK func(string) bool
}

func (n nativeDriverAdmission) evaluate(target sandboxAdmissionTarget) driverAdmissionVerdict {
	allowed := target.runner.SupportsNativeSandbox(n.driver)
	if target.local || target.runner.ID == "" {
		allowed = n.localNativeOK != nil && n.localNativeOK(n.driver)
	}
	if allowed {
		return driverAdmissionVerdict{allowed: true}
	}
	return driverAdmissionVerdict{reason: fmt.Sprintf("目标机器不支持沙箱「%s」", n.driver)}
}

func (e *Engine) sandboxDriverAdmission(driver string) sandboxDriverAdmission {
	switch driver {
	case domain.SandboxDriverMicrosandbox:
		return microsandboxDriverAdmission{}
	case domain.SandboxDriverDocker:
		return dockerDriverAdmission{localDockerOK: func() bool { return !e.executes() || runtime.DockerReady() }}
	default:
		return nativeDriverAdmission{driver: driver, localNativeOK: func(d string) bool {
			return e.executes() && runtime.NativeSandboxAvailable(d)
		}}
	}
}

// checkMicrosandboxRunnerAdmission reads the runner live from the repo so the
// OnlineSeq epoch and attached Microsandbox report are current.
func (e *Engine) checkMicrosandboxRunnerAdmission(runnerID string) (domain.Runner, driverAdmissionVerdict) {
	if runnerID == "" {
		return domain.Runner{}, e.sandboxDriverAdmission(domain.SandboxDriverMicrosandbox).evaluate(sandboxAdmissionTarget{local: true})
	}
	r, ok := e.repo.Runner(runnerID)
	if !ok {
		return domain.Runner{}, driverAdmissionVerdict{reason: "执行机器不存在或已被移除，无法启动 Microsandbox 环境"}
	}
	return r, e.sandboxDriverAdmission(domain.SandboxDriverMicrosandbox).evaluate(sandboxAdmissionTarget{runner: r})
}

// canViewRunnerDiagnostics gates single-machine FR-004 diagnostics by the
// viewer's conversation or project runner permission. Pool summaries never
// name individual nodes.
func (e *Engine) canViewRunnerDiagnostics(runner domain.Runner, projectID string, userID int64, conversation bool) bool {
	if conversation {
		return e.repo.CanUseConversationRunner(runner, projectID, userID)
	}
	return e.repo.CanUseRunner(runner, projectID, userID)
}

// CheckMicrosandboxRunnerStart is the exported entry used by conversation and
// other packages to verify that runnerID may start or restore a Microsandbox
// environment right now. When detailAllowed is false, FR-004 diagnostics and
// node identifiers are withheld from the error text.
func (e *Engine) CheckMicrosandboxRunnerStart(projectID string, userID int64, runnerID string, detailAllowed bool) error {
	_, verdict := e.checkMicrosandboxRunnerAdmission(runnerID)
	if verdict.allowed {
		return nil
	}
	if detailAllowed {
		return apperr.New(apperr.Conflict, verdict.reason)
	}
	return apperr.New(apperr.Conflict, "目标执行机器当前未满足 Microsandbox 启动条件，请确认机器在线且已完成当前上线周期检查；详细诊断请联系有权限查看该机器的成员")
}

// readyMicrosandboxPoolRunners lists online, pool-capable nodes in the original
// pool label and project scope that also pass current Microsandbox admission.
func (e *Engine) readyMicrosandboxPoolRunners(projectID string) []domain.Runner {
	label := e.cloudPoolLabel()
	if label == "" || !e.cloudPoolServesProject(projectID) {
		return nil
	}
	adm := e.sandboxDriverAdmission(domain.SandboxDriverMicrosandbox)
	var ready []domain.Runner
	for _, r := range e.eligiblePoolRunners(label) {
		if adm.evaluate(sandboxAdmissionTarget{runner: r}).allowed {
			ready = append(ready, r)
		}
	}
	return ready
}

func microsandboxRunnerAdmissionAllowed(r domain.Runner) bool {
	return microsandboxDriverAdmission{}.evaluate(sandboxAdmissionTarget{runner: r}).allowed
}

// checkMicrosandboxRetryAdmission rechecks a Microsandbox LOOP's frozen target
// before Retry restores checkpoints or mutates run status. Running instances are
// never checked or interrupted; Docker and Native skip this check entirely.
func (e *Engine) checkMicrosandboxRetryAdmission(r domain.Run) error {
	snapshot := r.WorkflowSnapshot.SandboxSnapshot
	if snapshot == nil || snapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		return nil
	}
	if isPoolRun(r) {
		if len(e.readyMicrosandboxPoolRunners(r.ExecutionContext.ProjectID)) == 0 {
			return apperr.New(apperr.Conflict, "平台执行机器池内暂无 Microsandbox 就绪的执行机器，无法重启或恢复 Microsandbox LOOP")
		}
		return nil
	}
	runnerID := strings.TrimSpace(r.ExecutionContext.ExecutionRunnerID)
	if runnerID == "" {
		runnerID = e.defaultExecutionRunner(r)
	}
	_, verdict := e.checkMicrosandboxRunnerAdmission(runnerID)
	if verdict.allowed {
		return nil
	}
	return apperr.New(apperr.Conflict, verdict.reason)
}
