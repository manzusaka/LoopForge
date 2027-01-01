package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"agentflow/internal/apperr"
	"agentflow/internal/domain"
	"agentflow/internal/gitwork"
	"agentflow/internal/locale"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
)

type SOPRunPreflight struct {
	WorkflowID         string                         `json:"workflowId"`
	ResponsibleUser    string                         `json:"responsibleUser,omitempty"`
	Steps              []SOPPreflightStep             `json:"steps,omitempty"`
	Edges              []SOPPreflightEdge             `json:"edges,omitempty"`
	Target             string                         `json:"target,omitempty"`
	Machine            string                         `json:"machine,omitempty"`
	Sandbox            string                         `json:"sandbox,omitempty"`
	AutoSandbox        bool                           `json:"autoSandbox,omitempty"`
	Executors          []SOPExecutorRequirement       `json:"executors,omitempty"`
	RepositoryBranches []SOPPreflightRepositoryBranch `json:"repositoryBranches,omitempty"`
	Repositories       []string                       `json:"repositories"`
	RequirementChecks  []SOPRequirementCheck          `json:"requirementChecks,omitempty"`
	Warnings           []string                       `json:"warnings,omitempty"`
	Blocker            string                         `json:"blocker,omitempty"`
}

type SOPPreflightRepositoryBranch struct {
	Name          string `json:"name"`
	StartBranch   string `json:"startBranch"`
	TargetBranch  string `json:"targetBranch"`
	Continue      bool   `json:"continue,omitempty"`
	ReuseCheckout bool   `json:"reuseCheckout,omitempty"`
}

// DescribeSOPRepositoryBranch reports the checkout starting point and the
// independent MR target. A shared checkout can appear after preflight.
func DescribeSOPRepositoryBranch(repository domain.RepositoryContext, reuseWorkspace bool, lang locale.Language) SOPPreflightRepositoryBranch {
	base := repositoryBaseBranch(repository)
	return SOPPreflightRepositoryBranch{
		Name:          cmp.Or(repository.Name, repository.RepositoryID, lang.Text("代码仓库", "Repository")),
		StartBranch:   cmp.Or(repository.WorkBranch, base),
		TargetBranch:  base,
		Continue:      repository.RequireExistingWorkBranch,
		ReuseCheckout: reuseWorkspace && !repository.RequireExistingWorkBranch && !repository.ExplicitBaseBranch,
	}
}

type SOPPreflightStep struct {
	ID       string                  `json:"id"`
	Name     string                  `json:"name"`
	Type     string                  `json:"type"`
	Role     string                  `json:"role,omitempty"`
	Executor *SOPExecutorRequirement `json:"executor,omitempty"`
}

type SOPPreflightEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

type SOPRequirementCheck struct {
	Key    string `json:"key"`
	NodeID string `json:"nodeId,omitempty"`
	Status string `json:"status"` // configured, missing, pending
}

func (e *Engine) checkSOPBaseBranch(ctx context.Context, userID int64, repository domain.RepositoryContext) error {
	remote := repositoryCheckoutRemote(repository)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ctx, allowed := e.sopRepositoryProbeContext(ctx, userID, repository, remote)
	if !allowed {
		return errors.New("repository host is not authorized")
	}
	return gitwork.CheckRemoteBaseBranch(ctx, remote, repository.BaseBranch)
}

// ValidateSOPBaseBranch distinguishes a confirmed missing branch from a
// repository the platform cannot verify. Only the former blocks dispatch.
func (e *Engine) ValidateSOPBaseBranch(ctx context.Context, userID int64, repository domain.RepositoryContext, lang locale.Language) (string, error) {
	if !repository.ExplicitBaseBranch {
		return "", nil
	}
	branch := DescribeSOPRepositoryBranch(repository, false, lang)
	err := e.checkSOPBaseBranch(ctx, userID, repository)
	if errors.Is(err, gitwork.ErrBaseBranchMissing) {
		message := fmt.Sprintf(lang.Text("仓库 %s 不存在基线分支 %q", "Repository %s has no base branch %q."), branch.Name, branch.StartBranch)
		return "", apperr.New(apperr.Conflict, message).With("code", domain.IssueDispatchBaseBranchMissingCode)
	}
	if err != nil {
		return fmt.Sprintf(lang.Text("平台无法核验仓库 %s 的基线分支 %q，执行机器将检出该分支。", "The platform could not verify the %s base branch %q. The runner will check it out."), branch.Name, branch.StartBranch), nil
	}
	return "", nil
}

func (e *Engine) prepareWorkflowForRun(wf domain.WorkflowDefinition) (domain.WorkflowDefinition, error) {
	if err := domain.ValidateWorkflowRunnerBindings(wf); err != nil {
		return wf, err
	}
	wf = defaultWorkflowSandboxProfile(wf)
	wf, err := configureBaselineAlignCLI(wf)
	if err != nil {
		return wf, err
	}
	wf, err = domain.AttachPreviewBuild(wf)
	if err != nil {
		return wf, err
	}
	return wf, validateWithStore(e.repo, wf)
}

func (e *Engine) bindSOPConversationWorkspace(lang locale.Language, ec *domain.TelemetryContext, repositories []domain.RepositoryContext) (string, error) {
	owner, err := e.sopConversationWorkspace(*ec)
	if err != nil {
		return "", err
	}
	if domain.TerminalRunStatus(owner.Status) || owner.CancelRequested {
		return "", errors.New(lang.Text("对话工作区已结束", "The conversation workspace has already ended."))
	}
	ec.ExecutionRunnerID = e.defaultExecutionRunner(owner)
	if ec.ExecutionRunnerID != "" {
		runner, ok := e.repo.Runner(ec.ExecutionRunnerID)
		if !ok || !runner.SupportsWorkspaceOwnerPreparation() || owner.ExecutionContext.RunnerWorkspaceLayout != domain.RunnerWorkspaceLayoutShared {
			return "", errors.New(lang.Text("原执行机器或工作区不支持共享检出目录，请更新执行机器并重新打开工作区", "The original runner or workspace does not support a shared checkout directory. Update the runner and reopen the workspace."))
		}
		if runner.OwnerUserID > 0 && !e.repo.CanUseRunner(runner, ec.ProjectID, ec.ResponsibleUserID) {
			return "", apperr.New(apperr.Forbidden, repo.ErrRunnerProjectDenied.Error())
		}
		if len(repositories) > 0 && !runner.SupportsConversationSOPWorkspace() {
			return "", fmt.Errorf(lang.Text("复用对话中的仓库检出需要执行机器升级至 %s", "Reusing the conversation repository checkout requires upgrading the runner to %s."), domain.RunnerVersionConversationSOPWorkspace)
		}
	}
	ec.ExecutionPinned = true
	ec.ExecutionPool = ""
	return owner.WorkflowSnapshot.SandboxProfileID, nil
}

// PreflightSOPRun uses a read-only plan to inspect locally verifiable run
// requirements for manual starts and issue dispatches.
func (e *Engine) PreflightSOPRun(ctx context.Context, workflowID string, repositories []domain.RepositoryContext, ec domain.TelemetryContext) (SOPRunPreflight, error) {
	wf, ok := e.repo.Workflow(workflowID)
	if !ok {
		return SOPRunPreflight{WorkflowID: workflowID}, errors.New(locale.FromContext(ctx).Text("LOOP 不存在", "LOOP not found."))
	}
	return e.PreflightSOPDefinition(ctx, wf, repositories, ec)
}

// PreflightSOPDefinition evaluates a caller-authorized in-memory draft without saving it.
func (e *Engine) PreflightSOPDefinition(ctx context.Context, wf domain.WorkflowDefinition, repositories []domain.RepositoryContext, ec domain.TelemetryContext) (SOPRunPreflight, error) {
	lang := locale.FromContext(ctx)
	out := SOPRunPreflight{WorkflowID: wf.ID}
	if user, ok := e.repo.User(ec.ResponsibleUserID); ok {
		out.ResponsibleUser = cmp.Or(user.ChineseName, user.LoginName)
	}
	e.mu.Lock()
	draining := e.draining
	e.mu.Unlock()
	if draining {
		return out, ErrExecutionDisabled
	}
	if wf.Status == "archived" {
		return out, errors.New(lang.Text("该 LOOP 已归档，请先恢复或选择其他流程", "This LOOP is archived. Restore it or select another LOOP."))
	}
	if len(wf.Nodes) == 0 {
		return out, errors.New(lang.Text("LOOP 还没有步骤，请先在画布上添加步骤", "This LOOP has no steps. Add a step in the designer first."))
	}
	if wf.Generic && strings.TrimSpace(ec.ProjectID) == "" {
		return out, errors.New(lang.Text("直接运行通用模板需要先选择项目", "Select a project to run a built-in template."))
	}
	if wf.AutoSelectSandbox && !wf.Shared && !wf.Generic && wf.ProjectID != "" {
		if ec.ProjectID == "" {
			ec.ProjectID = wf.ProjectID
		}
		if ec.ProjectID != wf.ProjectID {
			return out, errors.New(lang.Text("只能在当前项目运行其私有 LOOP", "Run this private LOOP in its own project."))
		}
	}
	wf, err := e.prepareWorkflowForRun(wf)
	if err != nil {
		return out, err
	}
	nestedProject := strings.TrimSpace(ec.ProjectID)
	if nestedProject == "" {
		nestedProject = strings.TrimSpace(wf.ProjectID)
	}
	if ec.SharedScheduleID == "" {
		if err := e.validateNestedLOOPVisibility(wf, nestedProject); err != nil {
			return out, err
		}
	}
	wf = wf.LocalizedTemplate(lang)
	for _, node := range wf.Nodes {
		out.Steps = append(out.Steps, SOPPreflightStep{ID: node.ID, Name: node.Name, Type: node.Type})
	}
	for _, edge := range wf.Edges {
		out.Edges = append(out.Edges, SOPPreflightEdge{Source: edge.Source, Target: edge.Target})
	}
	repositories = normalizeRepositories(repositories)
	out.Repositories = make([]string, 0, len(repositories))
	for _, repository := range repositories {
		branch := DescribeSOPRepositoryBranch(repository, ec.WorkspaceRunID != "", lang)
		out.Repositories = append(out.Repositories, branch.Name)
		if ec.IssueID == "" {
			continue
		}
		out.RepositoryBranches = append(out.RepositoryBranches, branch)
		warning, err := e.ValidateSOPBaseBranch(ctx, ec.ResponsibleUserID, repository, lang)
		if err != nil {
			return out, err
		}
		if warning != "" {
			out.Warnings = append(out.Warnings, warning)
		}
	}
	if len(repositories) == 0 {
		unconditional := unconditionalSOPSteps(wf)
		for _, node := range wf.Nodes {
			if node.Type != "approval" && normalizeExecutionScope(node.ExecutionScope) == domain.ExecutionScopeRepositories {
				name := cmp.Or(node.Name, node.ID)
				if unconditional[node.ID] {
					return out, fmt.Errorf(lang.Text("步骤「%s」按仓库执行，请先绑定代码仓库", "Step %q runs per repository. Link a repository first."), name)
				}
				out.Warnings = append(out.Warnings, fmt.Sprintf(lang.Text("如运行到步骤「%s」，需要绑定代码仓库。", "Step %q requires a linked repository if it runs."), name))
			}
		}
	}
	var workspaceSandboxID string
	if ec.WorkspaceRunID != "" {
		workspaceSandboxID, err = e.bindSOPConversationWorkspace(lang, &ec, repositories)
		if err != nil {
			return out, err
		}
	}
	if err := e.applyWorkflowRunnerBinding(wf, &ec); err != nil {
		return out, err
	}
	autoAssign := e.selectSOPExecutionTarget(&ec, true)
	if _, err := e.ResolveRunProjectCredentialEnv(ctx, domain.Run{WorkflowSnapshot: wf, ExecutionContext: ec}); err != nil {
		return out, err
	}
	targetEC := ec
	var profile domain.SandboxProfile
	var candidates []autoAssignCandidate
	switch {
	case autoAssign:
		out.Target = "automatic"
		candidates, profile, _, err = e.prepareAutoAssign(ctx, wf, ec, repositories, "", true)
	case wf.AutoSelectSandbox:
		profile, _, err = e.selectSOPSandbox(ctx, wf, &ec, repositories, "", workspaceSandboxID, true)
	default:
		var found bool
		if profile, found = e.repo.WorkflowSandbox(wf.SandboxProfileID); !found {
			err = fmt.Errorf(lang.Text("沙箱 %q 已不可用，请在流程设置中选择可用沙箱", "Sandbox %q is unavailable. Select an available sandbox in the LOOP settings."), wf.SandboxProfileID)
		}
	}
	if err != nil {
		return out, err
	}
	out.AutoSandbox = wf.AutoSelectSandbox
	out.Sandbox = cmp.Or(profile.Name, profile.ID)
	if profile.ID == repo.GenericDockerSandboxID {
		out.Sandbox = lang.Message(out.Sandbox)
	}
	if _, err := resolveSandbox(profile); err != nil {
		return out, err
	}
	if autoAssign {
		out.Machine = cmp.Or(candidates[0].runner.Name, candidates[0].runner.ID, lang.Text("平台服务端", "Platform server"))
		ec = candidates[0].bind(ec)
	} else if ec.ExecutionPool == domain.ExecutionModeCloud {
		out.Target = "cloud_pool"
		if ec.ExecutionRunnerID == "" {
			out.Warnings = append(out.Warnings, lang.Text("平台执行机器池暂无在线机器，运行可能需要等待机器上线。", "The platform runner pool has no online machines. Runs may wait for a machine to come online."))
		} else if machine, found := e.repo.Runner(ec.ExecutionRunnerID); found {
			out.Machine = cmp.Or(machine.Name, machine.ID)
		}
	} else if ec.ExecutionRunnerID != "" {
		runner, found := e.repo.Runner(ec.ExecutionRunnerID)
		if found {
			out.Target, out.Machine = "runner", cmp.Or(runner.Name, runner.ID)
		}
		if !found || runner.Status != domain.RunnerStatusOnline {
			return out, errors.New(lang.Text("所选执行机器当前离线，请上线后重试或切换执行机器", "The selected runner is offline. Start it before retrying or select another runner."))
		}
		if runtime.NativeSandboxDriver(profile.Driver) && !runner.SupportsNativeSandbox(profile.Driver) {
			return out, fmt.Errorf(lang.Text("所选执行机器不支持沙箱「%s」", "The selected runner does not support sandbox %q."), out.Sandbox)
		}
	} else {
		out.Target = "cloud"
		if e.executes() && profile.Driver == domain.SandboxDriverDocker && !runtime.DockerReady() {
			return out, errors.New(lang.Text("平台当前无法连接 Docker，请修复执行环境或选择其他沙箱", "The platform cannot connect to Docker. Repair the execution environment or select another sandbox."))
		}
		if e.executes() && runtime.NativeSandboxDriver(profile.Driver) && !runtime.NativeSandboxAvailable(profile.Driver) {
			return out, fmt.Errorf(lang.Text("平台当前不支持沙箱「%s」", "The platform does not support sandbox %q."), out.Sandbox)
		}
	}
	if err := e.requireRunnerSandboxVersion(ec.ExecutionRunnerID, profile); err != nil {
		return out, err
	}
	if err := e.requireProjectCredentialRunner(wf, ec.ExecutionRunnerID); err != nil {
		return out, err
	}
	if err := e.requireRunnerRepositoryCapabilities(ec.ExecutionRunnerID, repositories); err != nil {
		return out, err
	}
	if err := e.requireRunnerExecutors(wf, ec); err != nil {
		return out, err
	}
	_, out.Executors, err = e.planSOPExecutorSteps(wf, ec, true, out.Steps, lang)
	if err != nil {
		return out, err
	}
	for _, executor := range out.Executors {
		if !executor.Configured {
			name := cmp.Or(executor.Name, executor.Kind, lang.Text("责任人的默认执行器", "the responsible user's default executor"))
			out.Warnings = append(out.Warnings, fmt.Sprintf(lang.Text("执行器「%s」在当前环境不可用。运行到对应步骤时会失败，可配置后重试。", "Executor %q is unavailable in this environment. Configure it before running the affected step."), name))
		}
	}
	out, err = e.applyPreflightMicrosandboxAdmission(out, wf, repositories, targetEC, autoAssign, profile, lang)
	if err != nil {
		return out, err
	}
	gitTokenStatus := "pending"
	checkedHTTPS, missingHTTPS := 0, false
	var configuredHTTP map[string]string
	if len(repositories) > 0 {
		configuredHTTP = e.repo.GitHTTPWorkspaceHosts(ec.ResponsibleUserID)
	}
	for _, repository := range repositories {
		name := cmp.Or(repository.Name, repository.RepositoryID, lang.Text("代码仓库", "Repository"))
		remote := repositoryCheckoutRemote(repository)
		if remote == "" {
			continue
		}
		if gitwork.UsesSSH(withRepositoryGit(ctx, repository)) {
			if key := e.repo.GitSSHKeysForRemotes(ec.ResponsibleUserID, []string{remote})[remote]; strings.TrimSpace(key) == "" {
				out.Warnings = append(out.Warnings, fmt.Sprintf(lang.Text("仓库「%s」未找到匹配的个人 SSH 密钥，请核对检出权限。", "Repository %q has no matching personal SSH key. Check the checkout credentials."), name))
			}
		} else if endpoint, ok := gitwork.GitHTTPRemoteEndpoint(remote); ok {
			checkedHTTPS++
			if _, configured := configuredHTTP[endpoint.Scope()]; !configured {
				missingHTTPS = true
				out.Warnings = append(out.Warnings, fmt.Sprintf(lang.Text("仓库「%s」未配置匹配主机的 Git 令牌。公开仓库可能可以读取，私有仓库检出和推送需要凭据。", "Repository %q has no Git token for its host. Public repositories may allow reads. Checking out or pushing to a private repository requires credentials."), name))
			}
		}
	}
	if missingHTTPS {
		gitTokenStatus = "missing"
	} else if checkedHTTPS > 0 && checkedHTTPS == len(repositories) {
		gitTokenStatus = "configured"
	}
	out.RequirementChecks = e.preflightSOPRequirements(wf, ec, gitTokenStatus)
	return out, nil
}

func (e *Engine) preflightSOPRequirements(wf domain.WorkflowDefinition, ec domain.TelemetryContext, gitTokenStatus string) []SOPRequirementCheck {
	nodes := nodesByID(wf)
	checks := make([]SOPRequirementCheck, 0, len(wf.Requirements))
	for _, requirement := range wf.Requirements {
		check := SOPRequirementCheck{Key: requirement.Key, NodeID: requirement.NodeID, Status: "pending"}
		switch check.Key {
		case repo.RequirementGongfengGitToken:
			check.Status = gitTokenStatus
		case repo.RequirementGongfengMCP, repo.RequirementTAPDMCP:
			agent, ok := workflowAgent(e.repo, wf, nodes[check.NodeID].AgentID)
			if ok {
				check.Status = "missing"
				for _, id := range agent.MCPServers {
					server, found := e.repo.MCPServer(id)
					if found {
						found = roleMCPServerVisible(server, ec.ProjectID, ec.ResponsibleUserID)
					} else {
						server, found = e.projectMarketMCP(id, ec.ProjectID)
					}
					identity := strings.ToLower(strings.Join([]string{id, server.Name, server.MarketID, server.URL}, " "))
					alias := strings.TrimSuffix(check.Key, "-mcp")
					if found && (strings.Contains(identity, alias) || (alias == "gongfeng" && strings.Contains(identity, "工蜂"))) {
						check.Status = "configured"
						break
					}
				}
			}
		}
		checks = append(checks, check)
	}
	return checks
}

// A step is unconditional when successful upstream steps always select the
// inputs its join rule needs. Runtime failures and approvals are checked separately.
func unconditionalSOPSteps(wf domain.WorkflowDefinition) map[string]bool {
	nodes := nodesByID(wf)
	incoming := make(map[string][]domain.WorkflowEdge, len(nodes))
	for _, edge := range wf.Edges {
		incoming[edge.Target] = append(incoming[edge.Target], edge)
	}
	cache := make(map[string]bool, len(nodes))
	var reaches func(string) bool
	reaches = func(id string) bool {
		if result, checked := cache[id]; checked {
			return result
		}
		edges := incoming[id]
		matched := 0
		for _, edge := range edges {
			if edge.Condition == nil && nodes[edge.Source].DefaultTarget != id && reaches(edge.Source) {
				matched++
			}
		}
		result := matched == len(edges) || (matched > 0 && nodes[id].JoinRule == "none_failed_min_one_success")
		cache[id] = result
		return result
	}
	for _, node := range wf.Nodes {
		reaches(node.ID)
	}
	return cache
}

type preflightSandboxClass struct {
	determined   bool
	msbSelected  bool
	msbCandidate bool
}

// classifyPreflightSandbox distinguishes a determined Microsandbox selection
// (explicit binding, valid repository preference, or sole supported choice)
// from multiple choices still awaiting the Agent. The rank-0 preview profile
// is never enough by itself to treat selection as determined (AC-10, AC-11).
func (e *Engine) classifyPreflightSandbox(wf domain.WorkflowDefinition, projectID string, repositories []domain.RepositoryContext, profile domain.SandboxProfile, supported func(domain.SandboxProfile) bool) preflightSandboxClass {
	if !wf.AutoSelectSandbox {
		return preflightSandboxClass{determined: true, msbSelected: profile.Driver == domain.SandboxDriverMicrosandbox}
	}
	choices := e.repo.ConversationSandboxes(projectID)
	choices = slices.DeleteFunc(choices, func(p domain.SandboxProfile) bool { return !supported(p) })
	msbCandidate := slices.ContainsFunc(choices, func(p domain.SandboxProfile) bool { return p.Driver == domain.SandboxDriverMicrosandbox })
	if preferred, err := e.repositorySandboxPreference(projectID, repositories); err == nil && preferred != "" {
		return preflightSandboxClass{determined: true, msbSelected: profile.Driver == domain.SandboxDriverMicrosandbox, msbCandidate: msbCandidate}
	}
	if len(choices) == 1 {
		return preflightSandboxClass{determined: true, msbSelected: profile.Driver == domain.SandboxDriverMicrosandbox, msbCandidate: msbCandidate}
	}
	return preflightSandboxClass{determined: false, msbCandidate: msbCandidate}
}

// applyPreflightMicrosandboxAdmission is read-only: it never calls the model,
// enqueues runs, reserves slots or changes candidate order. Returns (nil, nil)
// when Microsandbox is not involved.
func (e *Engine) applyPreflightMicrosandboxAdmission(out SOPRunPreflight, wf domain.WorkflowDefinition, repositories []domain.RepositoryContext, targetEC domain.TelemetryContext, autoAssign bool, profile domain.SandboxProfile, lang locale.Language) (SOPRunPreflight, error) {
	var supported func(domain.SandboxProfile) bool
	var general []autoAssignCandidate
	if autoAssign {
		var err error
		general, err = e.generalAutoAssignCandidates(wf, targetEC, repositories)
		if err != nil {
			return out, nil
		}
		supported = func(p domain.SandboxProfile) bool {
			return slices.ContainsFunc(general, func(c autoAssignCandidate) bool { return e.candidateSupportsSandbox(c, p.Driver) })
		}
	} else {
		supported, _ = e.sopSandboxSupportFilter(wf, &targetEC, repositories)
	}
	cls := e.classifyPreflightSandbox(wf, targetEC.ProjectID, repositories, profile, supported)
	if !(cls.determined && cls.msbSelected || !cls.determined && cls.msbCandidate) {
		return out, nil
	}

	readyCount := 0
	wouldQueue := false
	blockerReason := ""
	msbAdmission := e.sandboxDriverAdmission(domain.SandboxDriverMicrosandbox)
	switch {
	case autoAssign:
		var readyCandidates []autoAssignCandidate
		for _, c := range general {
			if msbAdmission.evaluate(sandboxAdmissionTarget{runner: c.runner}).allowed {
				readyCandidates = append(readyCandidates, c)
			}
		}
		readyCount = len(readyCandidates)
		if readyCount > 0 {
			var sharedIDs []string
			for _, c := range readyCandidates {
				if c.shared {
					sharedIDs = append(sharedIDs, c.runner.ID)
				}
			}
			if loads, err := e.repo.LoadSnapshots(sharedIDs); err == nil {
				wouldQueue = len(rankAutoAssignCandidates(readyCandidates, loads, e.repo.PlatformRunnerRunLimit())) == 0
			}
		}
		blockerReason = lang.Text("当前允许范围内没有 Microsandbox 就绪的执行机器：请确认目标机器在线、Runner 版本不低于 "+domain.RunnerVersionMicrosandbox+"、已完成当前上线周期检查并通过 msb doctor 与 Docker 检查", "No Microsandbox-ready runner is available in the allowed scope: verify the runner is online, on Runner "+domain.RunnerVersionMicrosandbox+"+, has a current-epoch check report, and passes msb doctor and Docker checks.")
	case targetEC.ExecutionPool == domain.ExecutionModeCloud && !targetEC.ExecutionPinned && !targetEC.WorkflowRunnerPinned:
		readyPool := e.readyMicrosandboxPoolRunners(targetEC.ProjectID)
		readyCount = len(readyPool)
		if readyCount > 0 {
			if loads, err := e.repo.LoadSnapshots(nil); err == nil {
				limit := e.repo.PlatformRunnerRunLimit()
				load := loads[repo.PlatformAdmissionBucketKey]
				wouldQueue = limit > 0 && (load.OccupiedRuns >= limit || load.QueuedRuns > 0)
			}
		}
		// Pool blockers use aggregate wording and never identify individual nodes.
		blockerReason = lang.Text("平台执行机器池内暂无 Microsandbox 就绪的执行机器，请等待池节点完成当前上线周期检查并通过 msb doctor 与 Docker 检查后重试", "No Microsandbox-ready runner in the platform pool right now. Wait for pool nodes to pass current-epoch msb doctor and Docker checks.")
	default:
		runner, verdict := e.checkMicrosandboxRunnerAdmission(targetEC.ExecutionRunnerID)
		if verdict.allowed {
			readyCount = 1
			if loads, err := e.repo.LoadSnapshots([]string{runner.ID}); err == nil {
				key, limit := repo.PlatformAdmissionBucketKey, e.repo.PlatformRunnerRunLimit()
				if runner.OwnerUserID > 0 {
					key, limit = "runner:"+runner.ID, runner.RunLimit
				}
				load := loads[key]
				wouldQueue = limit > 0 && (load.OccupiedRuns >= limit || load.QueuedRuns > 0)
			}
		}
		detailAllowed := runner.OwnerUserID == 0 || e.canViewRunnerDiagnostics(runner, targetEC.ProjectID, targetEC.ResponsibleUserID, false)
		if detailAllowed {
			blockerReason = verdict.reason
		} else {
			blockerReason = lang.Text("目标执行机器未满足 Microsandbox 启动条件，请确认机器状态或联系有权限成员查看诊断", "The target runner does not meet Microsandbox readiness conditions. Check its status or ask an authorized member for diagnostics.")
		}
	}

	if cls.determined && cls.msbSelected {
		if readyCount == 0 {
			out.Blocker = blockerReason
			return out, errors.New(blockerReason)
		}
		if wouldQueue {
			out.Warnings = append(out.Warnings, lang.Text("提交后可能排队：当前 Microsandbox 就绪的执行机器运行名额已满或已有排队任务，提交后任务将进入队列等待名额。", "Submission may queue: Microsandbox-ready runners are at capacity or already have queued tasks; the run will wait in the queue."))
		}
		return out, nil
	}
	if readyCount == 0 {
		out.Warnings = append(out.Warnings, lang.Text("潜在风险：多个沙箱候选仍待运行时 Agent 选择，其中包含 Microsandbox，但当前允许范围内暂无 Microsandbox 就绪执行机器；若 Agent 选定 Microsandbox 可能无法启动。本次预检不阻塞其他沙箱选型。", "Potential risk: multiple sandbox candidates await runtime Agent selection, including Microsandbox, but no Microsandbox-ready runner is currently available in scope. Preflight does not block other sandbox choices."))
	}
	return out, nil
}
