package engine

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"math/rand"
	"slices"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
)

const autoAssignOfflineGrace = 2 * time.Minute

// A platform candidate can execute locally or on a pool runner. All of those
// backends share one admission bucket and enter the ranking as one machine.
type autoAssignCandidate struct {
	runner           domain.Runner
	shared           bool
	executorDefaults map[string]domain.AssistantDefaults
}

func (c autoAssignCandidate) bucket() string {
	if c.shared {
		return "runner:" + c.runner.ID
	}
	return repo.PlatformAdmissionBucketKey
}

func (c autoAssignCandidate) bind(ec domain.TelemetryContext) domain.TelemetryContext {
	ec.ExecutionPool = domain.ExecutionPoolProjectAuto
	ec.ExecutionRunnerID = c.runner.ID
	ec.ExecutionMode = domain.ExecutionModeCloud
	ec.RunnerWorkspaceLayout = ""
	if c.runner.ID != "" {
		ec.ExecutionMode = domain.ExecutionModeRunner
		ec.RunnerWorkspaceLayout = domain.RunnerWorkspaceLayoutShared
	}
	return ec
}

func (e *Engine) platformAutoCandidates(projectID string, includeOffline bool) []autoAssignCandidate {
	e.mu.Lock()
	pool := e.cloudPool
	e.mu.Unlock()
	serves := pool.serves(projectID)
	var candidates []autoAssignCandidate
	if serves {
		for _, runner := range e.repo.Runners() {
			if poolRunnerCapable(runner, pool.Label) && (includeOffline || runner.Status == domain.RunnerStatusOnline) {
				candidates = append(candidates, autoAssignCandidate{runner: runner})
			}
		}
		rand.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
	}
	if e.localPlatformOnline() && !(pool.Required && serves) {
		candidates = append(candidates, autoAssignCandidate{})
	}
	return candidates
}

func (e *Engine) autoAssignCandidates(ec domain.TelemetryContext, includeOffline bool) []autoAssignCandidate {
	project, ok := e.repo.Project(ec.ProjectID)
	if !ok || project.ArchivedAt != nil || !project.HasWritableMember(ec.ResponsibleUserID) {
		return nil
	}
	candidates := e.platformAutoCandidates(ec.ProjectID, includeOffline)
	for _, view := range e.repo.RunnersForUser(ec.ResponsibleUserID, ec.ProjectID) {
		runner := view.Runner
		if !view.CanUseInProject {
			continue
		}
		if includeOffline {
			// Check the protocol version even when the last heartbeat is stale.
			runner.Status = domain.RunnerStatusOnline
		}
		if runner.DefaultSelectionBlocker() == "" {
			candidates = append(candidates, autoAssignCandidate{runner: view.Runner, shared: true})
		}
	}
	return candidates
}

func autoAssignRunnerCapabilities(runner domain.Runner, wf domain.WorkflowDefinition, ec domain.TelemetryContext, repositories []domain.RepositoryContext) error {
	if runner.ID == "" {
		return nil
	}
	if err := runnerRepositoryCapabilityError(runner, repositories); err != nil {
		return err
	}
	if len(wf.ProjectCredentialIDs) > 0 && !runner.SupportsProjectCredentials() {
		return fmt.Errorf("请升级执行机器以使用项目凭据")
	}
	if (ec.SharedScheduleID != "" || ec.ScheduleJobID != "") &&
		!(runner.SupportsReportedOutputs() && runner.SupportsIntegrate()) &&
		slices.ContainsFunc(repositories, func(rc domain.RepositoryContext) bool { return strings.TrimSpace(rc.IntegrateBranch) != "" }) {
		return fmt.Errorf("请升级执行机器以合入定时任务的集成分支")
	}
	return nil
}

func (e *Engine) planAutoAssignCandidate(candidate *autoAssignCandidate, wf domain.WorkflowDefinition, ec domain.TelemetryContext, repositories []domain.RepositoryContext) error {
	if err := autoAssignRunnerCapabilities(candidate.runner, wf, ec, repositories); err != nil {
		return err
	}
	if ec.ResponsibleUserID > 0 {
		defaults, requirements, err := e.planSOPExecutors(wf, candidate.bind(ec), true)
		if err != nil {
			return err
		}
		for _, req := range requirements {
			if !req.Configured {
				return fmt.Errorf("请在个人配置中添加可用的执行器凭据（%s）", cmp.Or(req.Name, req.Kind, "LOOP 默认执行器"))
			}
		}
		candidate.executorDefaults = defaults
	}
	return nil
}

func (e *Engine) candidateSupportsSandbox(c autoAssignCandidate, driver string) bool {
	if c.runner.ID == "" {
		switch driver {
		case domain.SandboxDriverDocker:
			return !e.executes() || runtime.DockerReady()
		case domain.SandboxDriverMicrosandbox:
			return e.executes() && microsandboxPlatformAvailable()
		default:
			return e.executes() && runtime.NativeSandboxAvailable(driver)
		}
	}
	// Repository and credential support were checked before native isolation.
	switch driver {
	case domain.SandboxDriverDocker:
		return true
	case domain.SandboxDriverMicrosandbox:
		// A heartbeat may revoke capability after this candidate was assembled.
		// A transient checking flag on top of a fresh passing report stays
		// usable: admission reads the last finished report, not the in-flight
		// round.
		current, ok := e.repo.Runner(c.runner.ID)
		return ok && current.MicrosandboxAdmissionReady(time.Now())
	default:
		return c.runner.SupportsNativeSandbox(driver)
	}
}

func (e *Engine) prepareAutoAssign(ctx context.Context, wf domain.WorkflowDefinition, ec domain.TelemetryContext, repositories []domain.RepositoryContext, input string, preflight bool) ([]autoAssignCandidate, domain.SandboxProfile, string, error) {
	var profile domain.SandboxProfile
	if !wf.AutoSelectSandbox {
		var ok bool
		if profile, ok = e.repo.WorkflowSandbox(wf.SandboxProfileID); !ok {
			return nil, profile, "", fmt.Errorf("sandbox profile %q not found", wf.SandboxProfileID)
		}
	}
	var candidates []autoAssignCandidate
	var incompatible error
	for _, candidate := range e.autoAssignCandidates(ec, false) {
		if err := e.planAutoAssignCandidate(&candidate, wf, ec, repositories); err != nil {
			if incompatible == nil {
				incompatible = err
			}
			continue
		}
		candidates = append(candidates, candidate)
	}
	if len(candidates) == 0 {
		// A Microsandbox LOOP with no online candidate must still summarize
		// one blocker per machine (offline machines included) under the
		// structured microsandbox_no_ready_runner contract instead of the
		// generic no-machine error (SPEC §5.2).
		if !wf.AutoSelectSandbox && profile.Driver == domain.SandboxDriverMicrosandbox {
			if err := e.microsandboxNoReadyRunnerError(ec, incompatible); err != nil {
				return nil, profile, "", err
			}
		}
		if incompatible != nil {
			return nil, profile, "", fmt.Errorf("没有在线执行机器可运行此 LOOP：%w", incompatible)
		}
		return nil, profile, "", fmt.Errorf("项目暂无可用的在线执行机器，请启动平台执行机器或共享一台在线机器")
	}
	if !preflight {
		if err := e.assignSOPWorkBranches(ctx, ec, repositories, input, time.Now().UTC(), candidates); err != nil {
			return nil, profile, "", err
		}
		// Repository naming can add a strict branch creation requirement.
		var branchIncompatible error
		candidates = slices.DeleteFunc(candidates, func(candidate autoAssignCandidate) bool {
			if err := autoAssignRunnerCapabilities(candidate.runner, wf, ec, repositories); err != nil {
				branchIncompatible = err
				return true
			}
			return false
		})
		if len(candidates) == 0 {
			return nil, profile, "", fmt.Errorf("没有在线执行机器可运行此 LOOP：%w", branchIncompatible)
		}
	}
	var selection string
	if wf.AutoSelectSandbox {
		// Use any compatible backend with a usable selector credential. Its
		// choice is frozen before machines are ranked or a slot is reserved.
		selectorEC := ec
		for _, c := range candidates {
			if candidateEC := c.bind(ec); e.sopExecutorAccess(candidateEC).defaults().Executor != "" {
				selectorEC = candidateEC
				break
			}
		}
		var err error
		profile, selection, err = e.selectSOPSandboxForTargets(ctx, wf, selectorEC, repositories, input, "", func(profile domain.SandboxProfile) bool {
			return slices.ContainsFunc(candidates, func(c autoAssignCandidate) bool { return e.candidateSupportsSandbox(c, profile.Driver) })
		}, nil, preflight)
		if err != nil {
			return nil, profile, "", err
		}
	}
	platformAdded := false
	compatible := candidates[:0]
	for _, candidate := range candidates {
		if (!candidate.shared && platformAdded) || !e.candidateSupportsSandbox(candidate, profile.Driver) {
			continue
		}
		compatible = append(compatible, candidate)
		platformAdded = platformAdded || !candidate.shared
	}
	if len(compatible) == 0 {
		if profile.Driver == domain.SandboxDriverMicrosandbox {
			if err := e.microsandboxNoReadyRunnerError(ec, nil); err != nil {
				return nil, profile, "", err
			}
		}
		return nil, profile, "", fmt.Errorf("没有在线执行机器支持此 LOOP 的沙箱 %s（%s），请启用兼容的沙箱或执行机器", profile.ID, profile.Driver)
	}
	return compatible, profile, selection, nil
}

// microsandboxNoReadyRunnerError rejects a Microsandbox LOOP with one blocker
// per candidate machine, offline machines included, so the user sees every
// reason instead of a generic "no machine" error. An empty issue list means
// every enumerated machine is online and Microsandbox-ready and the loop was
// filtered out by its own repository/branch/credential constraints — the
// caller's incompatible reason is the honest failure then, not this summary.
func (e *Engine) microsandboxNoReadyRunnerError(ec domain.TelemetryContext, incompatible error) error {
	now := time.Now()
	issues := e.microsandboxSummaryIssues(ec, now)
	if len(issues) == 0 {
		return nil
	}
	if incompatible != nil {
		// A ready machine can still be dropped by loop constraints; report
		// that alongside the per-machine readiness blockers instead of hiding
		// it behind a wrong "no ready machine" claim.
		issues = append(issues, PreflightIssue{
			Severity: "blocker", Code: "microsandbox_loop_constraint",
			Message: "LOOP 约束：" + incompatible.Error(),
			Fix:     "调整 LOOP 的仓库/分支/凭据约束后重试",
		})
	}
	messages := make([]string, 0, len(issues))
	for _, issue := range issues {
		messages = append(messages, issue.Message)
	}
	return &MicrosandboxAdmissionError{
		Code:    "microsandbox_no_ready_runner",
		Message: "项目内没有在线且 Microsandbox 就绪的执行机器：" + strings.Join(messages, "；"),
		Issues:  issues,
	}
}

// microsandboxSummaryIssues enumerates every machine the run may use —
// platform execution included, offline machines included — and reports one
// blocker per machine with its concrete readiness reason.
func (e *Engine) microsandboxSummaryIssues(ec domain.TelemetryContext, now time.Time) []PreflightIssue {
	var issues []PreflightIssue
	seen := map[string]bool{}
	add := func(runner domain.Runner, platform bool) {
		id, name := runner.ID, cmp.Or(runner.Name, runner.ID)
		if platform {
			id, name = "", "平台执行机器"
		}
		if seen[id] || (id == "" && seen[""]) {
			return
		}
		seen[id] = true
		var reasons []string
		if platform {
			if !microsandboxPlatformAvailable() {
				reasons = microsandboxPlatformReasons()
			}
		} else {
			reasons = microsandboxUnavailableReasons(runner, now)
		}
		if len(reasons) == 0 {
			return
		}
		issues = append(issues, PreflightIssue{
			Severity: "blocker", Code: "microsandbox_runner_unavailable",
			MachineID: id, MachineName: name,
			Message: name + "：" + strings.Join(reasons, "；"),
			Fix:     "按原因修复机器依赖后重试",
		})
	}
	if pool := e.platformAutoCandidates(ec.ProjectID, true); len(pool) > 0 || e.localPlatformOnline() {
		for _, candidate := range pool {
			// Cloud-pool candidates are real machines (R7-L-9): summarize each
			// with its own readiness report instead of collapsing them all
			// into one "平台执行机器" entry computed from the local probe.
			add(candidate.runner, candidate.runner.ID == "")
		}
		if e.localPlatformOnline() {
			add(domain.Runner{}, true)
		}
	}
	for _, view := range e.repo.RunnersForUser(ec.ResponsibleUserID, ec.ProjectID) {
		if view.CanUseInProject {
			add(view.Runner, false)
		}
	}
	return issues
}

func rankAutoAssignCandidates(candidates []autoAssignCandidate, loads map[string]domain.RunnerLoad, platformLimit int) []autoAssignCandidate {
	available := make([]autoAssignCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		limit := platformLimit
		if candidate.shared {
			limit = candidate.runner.RunLimit
		}
		load := loads[candidate.bucket()]
		if limit == 0 || (load.OccupiedRuns < limit && load.QueuedRuns == 0) {
			available = append(available, candidate)
		}
	}
	rand.Shuffle(len(available), func(i, j int) { available[i], available[j] = available[j], available[i] })
	slices.SortStableFunc(available, func(a, b autoAssignCandidate) int {
		left, right := loads[a.bucket()], loads[b.bucket()]
		return cmp.Or(cmp.Compare(left.RunningRuns, right.RunningRuns), cmp.Compare(left.OccupiedRuns, right.OccupiedRuns))
	})
	return available
}

func (e *Engine) submitAutoAssignRun(run domain.Run, candidates []autoAssignCandidate) error {
	var sharedIDs []string
	for _, candidate := range candidates {
		if candidate.shared {
			sharedIDs = append(sharedIDs, candidate.runner.ID)
		}
	}
	loads, err := e.repo.LoadSnapshots(sharedIDs)
	if err != nil {
		return err
	}
	for _, candidate := range rankAutoAssignCandidates(candidates, loads, e.repo.PlatformRunnerRunLimit()) {
		bound := run
		bound.ExecutionContext = candidate.bind(run.ExecutionContext)
		bound.WorkflowSnapshot.ExecutorDefaults = candidate.executorDefaults
		if admitted, err := e.repo.TryAdmitRunOnCandidate(bound, candidate.bucket()); err != nil || admitted {
			return err
		}
	}
	run.Events = slices.DeleteFunc(run.Events, func(event domain.RunEvent) bool { return event.Type == "run.started" })
	return e.repo.EnqueueProjectAutoRun(run)
}

func (e *Engine) autoAssignPlan(run domain.Run, target string, runner *domain.Runner) (repo.AutoAssignPlan, bool) {
	wf, ec := run.WorkflowSnapshot, run.ExecutionContext
	if wf.SandboxSnapshot == nil {
		return repo.AutoAssignPlan{}, false
	}
	var candidates []autoAssignCandidate
	message := "已自动分配至" + domain.PlatformRunnerName
	if runner == nil {
		candidates = e.platformAutoCandidates(ec.ProjectID, false)
	} else if runner.DefaultSelectionBlocker() == "" && e.repo.CanUseRunner(*runner, ec.ProjectID, ec.ResponsibleUserID) {
		candidates = []autoAssignCandidate{{runner: *runner, shared: true}}
		message = "已自动分配至执行机器 " + cmp.Or(runner.Name, runner.ID)
	}
	for _, candidate := range candidates {
		if candidate.bucket() == target && !runnerExcluded(run, candidate) &&
			e.planAutoAssignCandidate(&candidate, wf, ec, run.RepositoryContexts()) == nil &&
			e.candidateSupportsSandbox(candidate, wf.SandboxSnapshot.Profile.Driver) {
			return repo.AutoAssignPlan{ExecutionContext: candidate.bind(ec), ExecutorDefaults: candidate.executorDefaults, EventMessage: message}, true
		}
	}
	return repo.AutoAssignPlan{}, false
}

// runnerExcluded reports whether a machine failed this run's pre-launch
// recheck before. Its report only re-enables it once it is newer than the
// exclusion and passes every check again.
func runnerExcluded(run domain.Run, candidate autoAssignCandidate) bool {
	if candidate.runner.ID == "" {
		return false
	}
	if !slices.Contains(run.ExecutionContext.ExcludedRunnerIDs, candidate.runner.ID) {
		return false
	}
	excludedAt := run.ExecutionContext.ExcludedRunnerAt[candidate.runner.ID]
	report := candidate.runner.MicrosandboxReadiness
	if report == nil {
		return true
	}
	return !(report.CheckedAt.After(excludedAt) && candidate.runner.MicrosandboxAdmissionReady(time.Now()))
}

func (e *Engine) checkAutoRunReachable(run domain.Run, now time.Time) string {
	wf, ec := run.WorkflowSnapshot, run.ExecutionContext
	if wf.SandboxSnapshot == nil {
		return "自动分配缺少已选沙箱，请重新启动 LOOP"
	}
	offline := false
	graceStart := run.QueueEnteredAt
	for _, candidate := range e.autoAssignCandidates(ec, true) {
		if runnerExcluded(run, candidate) ||
			e.planAutoAssignCandidate(&candidate, wf, ec, run.RepositoryContexts()) != nil {
			continue
		}
		// Offline candidates are judged before any online-only readiness
		// check (R7-M-1): a Microsandbox-ready machine that dropped offline
		// must reach the 2-minute offline grace like a Docker machine, instead
		// of MicrosandboxAdmissionReady (which requires online) filtering it
		// out and the run failing immediately with a non-offline reason.
		if candidate.runner.ID != "" && candidate.runner.Status != domain.RunnerStatusOnline {
			offline = true
			if since := runnerOfflineSince(candidate.runner); since.After(graceStart) {
				graceStart = since
			}
			continue
		}
		if !e.candidateSupportsSandbox(candidate, wf.SandboxSnapshot.Profile.Driver) {
			continue
		}
		return ""
	}
	if offline {
		if now.Sub(graceStart) <= autoAssignOfflineGrace {
			return ""
		}
		return "兼容的项目执行机器已离线超过 2 分钟，请启动执行机器后重试"
	}
	return "项目已无兼容的执行机器，请检查机器共享、沙箱和执行器凭据后重试"
}

func runnerOfflineSince(runner domain.Runner) time.Time {
	// Offline transitions stamp UpdatedAt. Edits to an offline runner can
	// also advance it, conservatively extending the grace period.
	if runner.LastSeenAt != nil && runner.LastSeenAt.After(runner.UpdatedAt) {
		return *runner.LastSeenAt
	}
	return runner.UpdatedAt
}

func (e *Engine) validateAutoAssignBinding(run domain.Run) error {
	id := run.ExecutionContext.ExecutionRunnerID
	if id == "" {
		if run.ExecutionContext.ExecutionMode == domain.ExecutionModeCloud {
			return nil
		}
		return fmt.Errorf("LOOP 正在等待自动分配执行机器")
	}
	runner, ok := e.repo.Runner(id)
	if !ok || runner.Status != domain.RunnerStatusOnline {
		return fmt.Errorf("无法重连原执行环境：执行机器 %s 暂不可用", id)
	}
	if run.ConcurrencyExempt {
		if !e.repo.CanUseRunner(runner, run.ExecutionContext.ProjectID, run.ExecutionContext.ResponsibleUserID) {
			return repo.ErrRunnerProjectDenied
		}
	} else if runner.OwnerUserID != 0 {
		return fmt.Errorf("原执行机器 %s 已退出平台执行池", id)
	}
	return nil
}

func (e *Engine) autoAssignEvaluator() *repo.AutoAssignEvaluator {
	return &repo.AutoAssignEvaluator{
		EvaluateAutoRun:         e.autoAssignPlan,
		CheckAutoRunReachable:   e.checkAutoRunReachable,
		CheckPinnedRunReachable: e.checkPinnedRunReachable,
		OnAutoRunFailed:         e.publish,
	}
}

// checkPinnedRunReachable evaluates a queued run waiting on one fixed machine.
// The offline grace applies to every driver (the SPEC extends the existing
// two-minute grace to pinned queues); a Microsandbox machine that is online
// but whose latest completed report no longer passes fails immediately
// instead of transferring elsewhere. A transient checking flag never fails
// the run: while a fresh passing report exists the run stays queued (the
// runner-local pre-launch recheck stays the authority), a machine that never
// reported yet is a transient unknown that its first round will settle, and
// a stale report is refreshed by the 150-180s loop before anything is judged.
func (e *Engine) checkPinnedRunReachable(run domain.Run, runner *domain.Runner, now time.Time) string {
	if runner == nil {
		return ""
	}
	name := cmp.Or(runner.Name, runner.ID)
	if runner.Status != domain.RunnerStatusOnline {
		if now.Sub(runnerOfflineSince(*runner)) > autoAssignOfflineGrace {
			return fmt.Sprintf("执行机器 %s 已离线超过 2 分钟，排队任务已失败；机器恢复在线后请重新启动", name)
		}
		// Inside the grace period the machine may reconnect and the run is
		// then promoted normally.
		return ""
	}
	snapshot := run.WorkflowSnapshot.SandboxSnapshot
	if snapshot == nil || snapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		return ""
	}
	if runner.MicrosandboxAdmissionReady(now) {
		return ""
	}
	if runner.RunnerVersion == "" || !domain.RunnerVersionAtLeast(runner.RunnerVersion, domain.RunnerVersionMicrosandbox) {
		return fmt.Sprintf("执行机器 %s Runner 版本过低（Microsandbox 需要 %s 及以上），排队任务已失败；升级 Runner 后请重新启动",
			name, domain.RunnerVersionMicrosandbox)
	}
	if runner.MicrosandboxReadiness == nil {
		// Never reported: the first readiness round lands within minutes, so
		// this is a transient unknown, not a dependency failure.
		return ""
	}
	if now.Sub(runner.MicrosandboxReadiness.CheckedAt) <= domain.MicrosandboxReadinessTTL && !runner.MicrosandboxReadiness.CheckedAt.IsZero() {
		// A fresh report that no longer passes: the machine's dependencies
		// broke while the run was waiting.
		summary := runner.MicrosandboxReadiness.Summary()
		if summary == "" {
			summary = "就绪检测未通过"
		}
		return fmt.Sprintf("执行机器 %s Microsandbox 依赖失效：%s，请修复后重试", name, summary)
	}
	// Stale report: the background loop refreshes it; judge the fresh one.
	return ""
}

func (e *Engine) promoteQueuedRuns() {
	promoted, err := e.repo.PromoteQueuedRunsWithAuto(e.autoAssignEvaluator())
	if err != nil {
		log.Printf("promote queued runs: %v", err)
	}
	for _, id := range promoted {
		e.publish(id)
	}
}
