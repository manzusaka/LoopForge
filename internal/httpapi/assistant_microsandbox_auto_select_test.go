package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
)

func msbAutoPutAsset(t *testing.T, s *repo.Store, p domain.SandboxProfile) domain.SandboxProfile {
	t.Helper()
	if err := s.PutSandbox(p); err != nil {
		t.Fatalf("PutSandbox %s: %v", p.ID, err)
	}
	got, ok := s.Sandbox(p.ID)
	if !ok {
		t.Fatalf("sandbox %s missing after save", p.ID)
	}
	return got
}

func msbAutoNewChat(t *testing.T, repoStore *repo.Store, u domain.User, projectID, sessionID string) *AgentToolSession {
	t.Helper()
	if err := repoStore.PutAssistantSession(u.ID, domain.AssistantSession{ID: sessionID, ProjectID: projectID}); err != nil {
		t.Fatal(err)
	}
	return &AgentToolSession{
		Mode: AgentToolAssistant, ProjectID: projectID, UserID: u.ID, User: u,
		ChatSessionID: sessionID, ChatOwnerID: u.ID,
	}
}

func setConversationRunnerMSBState(t *testing.T, s *repo.Store, runnerID, state string) {
	t.Helper()
	if err := s.DB.Table("runner_microsandbox").Where("runner_id = ?", runnerID).Delete(map[string]any{}).Error; err != nil {
		t.Fatal(err)
	}
	if state == "missing" {
		got, _ := s.Runner(runnerID)
		if got.Microsandbox != nil && got.Microsandbox.CheckedAt != nil || got.Microsandbox != nil && got.Microsandbox.CountedReady {
			t.Fatalf("expected missing microsandbox report, got %+v", got.Microsandbox)
		}
		return
	}
	r, ok := s.Runner(runnerID)
	if !ok {
		t.Fatalf("runner %s missing", runnerID)
	}
	now := time.Now().UTC()
	okFlag := state != "unready"
	report := domain.MicrosandboxReport{
		OnlineSeq: r.OnlineSeq, DoctorReady: &okFlag, DockerReady: &okFlag, CheckedAt: &now,
	}
	if err := s.ApplyRunnerMicrosandboxReport(runnerID, report); err != nil {
		t.Fatal(err)
	}
	if state == "stale" {
		// Reconnect advances runners.online_seq; persisted report now belongs to an old epoch.
		if err := s.DB.Exec("UPDATE runners SET online_seq = online_seq + 1 WHERE id = ?", runnerID).Error; err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.Runner(runnerID)
	if got.Microsandbox == nil {
		t.Fatalf("expected microsandbox status for %s", state)
	}
	switch state {
	case "ready":
		if !domain.MicrosandboxEffectiveReady(got, &got.Microsandbox.MicrosandboxStatus) || !got.Microsandbox.CountedReady {
			t.Fatalf("ready state not effective-ready: %+v", got.Microsandbox)
		}
	case "unready":
		if got.Microsandbox.CheckedAt == nil || got.Microsandbox.OnlineSeq != got.OnlineSeq || domain.MicrosandboxEffectiveReady(got, &got.Microsandbox.MicrosandboxStatus) {
			t.Fatalf("unready state precondition broken: %+v", got.Microsandbox)
		}
	case "stale":
		if got.Microsandbox.CheckedAt == nil || got.Microsandbox.OnlineSeq == got.OnlineSeq || domain.MicrosandboxEffectiveReady(got, &got.Microsandbox.MicrosandboxStatus) {
			t.Fatalf("stale state not expired: %+v", got.Microsandbox)
		}
	default:
		t.Fatalf("unknown state %q", state)
	}
}

func sandboxIDs(profiles []domain.SandboxProfile) []string {
	ids := make([]string, 0, len(profiles))
	for _, p := range profiles {
		ids = append(ids, p.ID)
	}
	return ids
}

// FR-005 / AC-01, AC-02, AC-05, AC-19, AC-22 (conversation side).
// bindConversationWorkspace only persists a "waiting" workspace Run with a frozen
// snapshot; VM launch belongs to FR-007/008 and is intentionally not triggered.
func TestConversationMicrosandboxAutoSelectPreferenceDefaultAndToolchain(t *testing.T) {
	h, u, s := chatSandboxFixture(t)
	h.engine.ConfigureExecution("conv-msb-test", "conv-host", time.Minute, false)
	gw := agentToolGateway{deps: h.deps}

	runner := domain.Runner{ID: "conv-msb-runner", Name: "Conv runner", OS: "linux", Arch: "amd64", Status: domain.RunnerStatusOnline, RunnerVersion: "99.0.0", NativeSandboxAvailable: false}
	if err := h.repo.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	setConversationRunnerMSBState(t, h.repo, runner.ID, "unready")
	s.ExecutionRunnerID = runner.ID

	msbJdk := msbAutoPutAsset(t, h.repo, domain.SandboxProfile{
		ID: "conv-msb-jdk21", Name: "Micro JDK 21", ProjectID: s.ProjectID, Driver: domain.SandboxDriverMicrosandbox,
		Toolchain: "JDK 21", Dockerfile: &domain.SandboxDockerfile{Content: "FROM eclipse-temurin:21-jdk\n"},
	})
	msbGo := msbAutoPutAsset(t, h.repo, domain.SandboxProfile{
		ID: "conv-msb-go", Name: "Micro Go", ProjectID: s.ProjectID, Driver: domain.SandboxDriverMicrosandbox,
		Toolchain: "Go 1.24", Dockerfile: &domain.SandboxDockerfile{Content: "FROM golang:1.24\n"},
	})
	dockerPy := msbAutoPutAsset(t, h.repo, domain.SandboxProfile{
		ID: "conv-docker-py312", Name: "Python 3.12 Docker", ProjectID: s.ProjectID, Driver: domain.SandboxDriverDocker,
		Toolchain: "Python 3.12", Dockerfile: &domain.SandboxDockerfile{Content: "FROM python:3.12\n"},
	})

	// AC-01: preference microsandbox puts MSB first, descriptor and guide explain driver and toolchain.
	if _, err := h.repo.PutAssistantPreferences(u.ID, domain.AssistantPreferences{WorkspaceDriver: domain.SandboxDriverMicrosandbox}); err != nil {
		t.Fatal(err)
	}
	choices, preferred := gw.conversationSandboxChoices(s)
	if preferred == "" || conversationSandboxKind(choices[0]) != domain.SandboxDriverMicrosandbox {
		t.Fatalf("expected Microsandbox preferred first, got preferred=%q first=%+v", preferred, choices[0])
	}
	desc := gw.workspaceOpenDescriptorFor(s).Description
	for _, want := range []string{msbJdk.ID, "microsandbox 沙箱", "JDK 21", "倾向 Microsandbox 沙箱"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("descriptor missing %q:\n%s", want, desc)
		}
	}

	// FR-006 AC-01 跨层前提：本机无报告不启动 MSB，故原选择/快照成功断言在绑定机就绪且会话绑定该机时验证。
	setChatExecutionRunner(t, h.repo, u.ID, s.ChatSessionID, runner.ID)
	setConversationRunnerMSBState(t, h.repo, runner.ID, "ready")

	// AC-01 explicit Agent choice of JDK 21 MSB.
	boundExplicit, err := gw.bindConversationWorkspace(context.Background(), s, workspaceOpenChoice{SandboxID: msbJdk.ID})
	if err != nil || !boundExplicit.Created || boundExplicit.Run.WorkflowSnapshot.SandboxProfileID != msbJdk.ID ||
		boundExplicit.Run.WorkflowSnapshot.SandboxSnapshot == nil || boundExplicit.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox ||
		boundExplicit.Run.Status != "waiting" {
		t.Fatalf("AC-01 explicit MSB bind failed: %+v err=%v", boundExplicit, err)
	}

	// FR-006 AC-06/AC-23 更新跨层准入预期，FR-005 选型断言保留：绑定机未就绪且偏好为 MSB 时，新建环境拒绝且不降级到 Docker、不修改偏好；恢复就绪后按原偏好继续。
	sDefault := msbAutoNewChat(t, h.repo, u, s.ProjectID, "msb-chat-default")
	sDefault.ExecutionRunnerID = runner.ID
	setChatExecutionRunner(t, h.repo, u.ID, sDefault.ChatSessionID, runner.ID)
	setConversationRunnerMSBState(t, h.repo, runner.ID, "unready")
	runsBeforeDefault := len(h.repo.Runs())
	if _, unreadyErr := gw.bindConversationWorkspace(context.Background(), sDefault, workspaceOpenChoice{}); unreadyErr == nil {
		t.Fatal("FR-006 AC-06 unready bound machine must reject MSB preference workspace open")
	}
	if len(h.repo.Runs()) != runsBeforeDefault {
		t.Fatal("FR-006 AC-23 rejected default MSB open must not create Docker/other workspace runs")
	}
	setConversationRunnerMSBState(t, h.repo, runner.ID, "ready")
	boundDefault, err := gw.bindConversationWorkspace(context.Background(), sDefault, workspaceOpenChoice{})
	if err != nil || !boundDefault.Created || boundDefault.Run.WorkflowSnapshot.SandboxProfileID != preferred ||
		boundDefault.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatalf("AC-02 preference default did not pick Microsandbox after recovery: %+v err=%v (preferred=%s)", boundDefault.Run.WorkflowSnapshot, err, preferred)
	}
	if got := h.repo.AssistantPreferences(u.ID).WorkspaceDriver; got != domain.SandboxDriverMicrosandbox {
		t.Fatalf("AC-02 preference mutated to %q", got)
	}

	// AC-05: only Docker satisfies the toolchain; Agent chooses Docker while MSB preference stays unchanged.
	sToolchain := msbAutoNewChat(t, h.repo, u, s.ProjectID, "msb-chat-toolchain")
	sToolchain.ExecutionRunnerID = runner.ID
	boundDocker, err := gw.bindConversationWorkspace(context.Background(), sToolchain, workspaceOpenChoice{SandboxID: dockerPy.ID})
	if err != nil || boundDocker.Run.WorkflowSnapshot.SandboxProfileID != dockerPy.ID ||
		boundDocker.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverDocker {
		t.Fatalf("AC-05 Docker toolchain choice rejected: %+v err=%v", boundDocker, err)
	}
	if got := h.repo.AssistantPreferences(u.ID).WorkspaceDriver; got != domain.SandboxDriverMicrosandbox {
		t.Fatalf("AC-05 preference changed after Docker toolchain choice: %q", got)
	}

	// FR-006 AC-01/AC-06：Agent 主动选择 MSB 在绑定机当前周期就绪时继续（原 FR-005 AC-19 在无 ready 拦截下的未就绪建环境预期由 FR-006 AC-06 专项测试覆盖）。
	if _, err := h.repo.PutAssistantPreferences(u.ID, domain.AssistantPreferences{WorkspaceDriver: ""}); err != nil {
		t.Fatal(err)
	}
	sNoPref := msbAutoNewChat(t, h.repo, u, s.ProjectID, "msb-chat-no-pref")
	sNoPref.ExecutionRunnerID = runner.ID
	setChatExecutionRunner(t, h.repo, u.ID, sNoPref.ChatSessionID, runner.ID)
	boundNoPref, err := gw.bindConversationWorkspace(context.Background(), sNoPref, workspaceOpenChoice{SandboxID: msbGo.ID})
	if err != nil || boundNoPref.Run.WorkflowSnapshot.SandboxProfileID != msbGo.ID ||
		boundNoPref.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatalf("AC-19 proactive MSB choice failed: %+v err=%v", boundNoPref, err)
	}

	// AC-22 conversation: no explicit choice, preference, reuse, or toolchain match -> built-in Docker.
	sBuiltin := msbAutoNewChat(t, h.repo, u, s.ProjectID, "msb-chat-builtin")
	_, prefEmpty := gw.conversationSandboxChoices(sBuiltin)
	boundBuiltin, err := gw.bindConversationWorkspace(context.Background(), sBuiltin, workspaceOpenChoice{})
	if prefEmpty != "" || err != nil || boundBuiltin.Run.WorkflowSnapshot.SandboxProfileID != repo.DefaultSandboxProfileID ||
		boundBuiltin.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverDocker {
		t.Fatalf("AC-22 default Docker fallback failed: preferred=%q id=%s err=%v", prefEmpty, boundBuiltin.Run.WorkflowSnapshot.SandboxProfileID, err)
	}
}

// AC-03 and AC-14 (conversation side): authorization scope and invalid/unshared/deleted rejection.
func TestConversationMicrosandboxAuthorizationScopeAndRejection(t *testing.T) {
	fx := newSelFixture(t)
	fx.f.e.ConfigureExecution("msb-scope-http", "host", time.Minute, false)
	gw := agentToolGateway{deps: &deps{repo: fx.f.s, engine: fx.f.e}}
	ctx := context.Background()

	projChat := msbAutoNewChat(t, fx.f.s, fx.owner, selProj1, "msb-scope-proj-chat")
	persChat := msbAutoNewChat(t, fx.f.s, fx.owner, "", "msb-scope-personal-chat")

	projChoices, _ := gw.conversationSandboxChoices(projChat)
	projIDs := sandboxIDs(projChoices)
	if !slices.Contains(projIDs, fx.msbA.ID) || !slices.Contains(projIDs, fx.sharedMSB.ID) || slices.Contains(projIDs, fx.foreignPriv.ID) {
		t.Fatalf("project conversation candidate scope wrong: %v", projIDs)
	}
	projDesc := gw.workspaceOpenDescriptorFor(projChat).Description
	if strings.Contains(projDesc, fx.foreignPriv.ID) {
		t.Fatal("project descriptor leaked foreign private Microsandbox")
	}

	// AC-06 (conversation side): toggling runner Microsandbox ready/unready/stale/missing does not
	// change conversation candidate IDs or order.
	convRunner := domain.Runner{ID: "conv-ac06-runner", Name: "AC06 runner", OS: "linux", Arch: "amd64", Status: domain.RunnerStatusOnline, RunnerVersion: "99.0.0", NativeSandboxAvailable: false}
	if err := fx.f.s.PutRunner(convRunner); err != nil {
		t.Fatal(err)
	}
	projChat.ExecutionRunnerID = convRunner.ID
	var baseline []string
	for _, st := range []string{"ready", "unready", "missing", "stale"} {
		setConversationRunnerMSBState(t, fx.f.s, convRunner.ID, st)
		gotChoices, _ := gw.conversationSandboxChoices(projChat)
		gotIDs := sandboxIDs(gotChoices)
		if baseline == nil {
			baseline = gotIDs
		} else if !slices.Equal(baseline, gotIDs) {
			t.Fatalf("AC-06 conversation candidates changed for state %s: %v vs %v", st, baseline, gotIDs)
		}
	}
	projChat.ExecutionRunnerID = ""

	persChoices, _ := gw.conversationSandboxChoices(persChat)
	for _, p := range persChoices {
		if !p.Shared && p.ID != repo.DefaultSandboxProfileID {
			t.Fatalf("personal conversation saw non-shared sandbox %s", p.ID)
		}
	}
	persIDs := sandboxIDs(persChoices)
	if !slices.Contains(persIDs, fx.sharedMSB.ID) || slices.Contains(persIDs, fx.msbA.ID) || slices.Contains(persIDs, fx.foreignPriv.ID) {
		t.Fatalf("personal conversation scope wrong: %v", persIDs)
	}

	// Direct foreign private ID rejected without creating runs.
	runsBefore := len(fx.f.s.Runs())
	if _, err := gw.bindConversationWorkspace(ctx, projChat, workspaceOpenChoice{SandboxID: fx.foreignPriv.ID}); err == nil {
		t.Fatal("project conversation bound foreign private Microsandbox")
	}
	if len(fx.f.s.Runs()) != runsBefore {
		t.Fatal("foreign private rejection created a Run")
	}

	// AC-14 deleted before bind rejected without new instance.
	deletedMSB := msbAutoPutAsset(t, fx.f.s, domain.SandboxProfile{
		ID: "conv-delete-target", Name: "Delete Target", ProjectID: selProj1, Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	})
	if err := fx.f.s.DeleteSandbox(deletedMSB.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.bindConversationWorkspace(ctx, projChat, workspaceOpenChoice{SandboxID: deletedMSB.ID}); err == nil {
		t.Fatal("deleted sandbox bound in conversation")
	}

	// AC-14 revoked sharing before bind rejected without new instance.
	revoked := msbAutoPutAsset(t, fx.f.s, domain.SandboxProfile{
		ID: "conv-revoke-target", Name: "Revoke Target", ProjectID: selProj2, Shared: true, Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	})
	revoked.Shared = false
	revoked.ProjectID = selProj2
	raw, _ := json.Marshal(revoked)
	if err := fx.f.s.DB.Table("sandboxes").Where("id = ?", revoked.ID).Update("payload", raw).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := gw.bindConversationWorkspace(ctx, projChat, workspaceOpenChoice{SandboxID: revoked.ID}); err == nil {
		t.Fatal("unshared foreign sandbox bound in conversation")
	}
	if len(fx.f.s.Runs()) != runsBefore {
		t.Fatalf("rejected binds created Runs: before=%d after=%d", runsBefore, len(fx.f.s.Runs()))
	}
	if got, _ := fx.f.s.AssistantSession(fx.owner.ID, projChat.ChatSessionID); got.WorkspaceRunID != "" {
		t.Fatalf("failed bind changed conversation workspace binding: %q", got.WorkspaceRunID)
	}
}

// AC-12 (conversation), AC-18 (conversation snapshot), and AC-20 (reuse keeps frozen config).
func TestConversationMicrosandboxExplicitBindingAndFrozenReuse(t *testing.T) {
	h, u, s := chatSandboxFixture(t)
	h.engine.ConfigureExecution("conv-msb-reuse", "conv-host", time.Minute, false)
	gw := agentToolGateway{deps: h.deps}
	msb := msbAutoPutAsset(t, h.repo, domain.SandboxProfile{
		ID: "conv-explicit-msb", Name: "Explicit MSB", ProjectID: s.ProjectID, Driver: domain.SandboxDriverMicrosandbox,
		Environment: map[string]string{"ORIGINAL_ENV": "frozen-value"},
		Dockerfile:  &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	})
	dockerBox := domain.SandboxProfile{
		ID: "conv-pref-docker", Name: "Preferred Docker", ProjectID: s.ProjectID, Driver: domain.SandboxDriverDocker,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM python:3.12\n"},
	}
	msbAutoPutAsset(t, h.repo, dockerBox)
	if _, err := h.repo.PutAssistantPreferences(u.ID, domain.AssistantPreferences{WorkspaceDriver: domain.SandboxDriverDocker}); err != nil {
		t.Fatal(err)
	}

	// FR-006 AC-01 跨层前提：绑定机当前周期 Microsandbox 就绪时验证会话显式选择与冻结复用。
	attachReadyMSBChatRunner(t, h.repo, u.ID, s.ChatSessionID)

	// Session-level explicit binding (s.SandboxProfileID) overrides Docker preference.
	s.SandboxProfileID = msb.ID
	bound, err := gw.bindConversationWorkspace(context.Background(), s, workspaceOpenChoice{})
	if err != nil || bound.Run.WorkflowSnapshot.SandboxProfileID != msb.ID ||
		bound.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatalf("AC-12 session explicit MSB overridden by preference: %+v err=%v", bound, err)
	}

	// Agent choice explicit MSB also overrides Docker preference on a fresh session.
	sAgent := msbAutoNewChat(t, h.repo, u, s.ProjectID, "msb-agent-explicit-chat")
	attachReadyMSBChatRunner(t, h.repo, u.ID, sAgent.ChatSessionID)
	boundAgent, err := gw.bindConversationWorkspace(context.Background(), sAgent, workspaceOpenChoice{SandboxID: msb.ID})
	if err != nil || boundAgent.Run.WorkflowSnapshot.SandboxProfileID != msb.ID {
		t.Fatalf("AC-12 Agent explicit MSB overridden by preference: %s err=%v", boundAgent.Run.WorkflowSnapshot.SandboxProfileID, err)
	}

	// AC-20: preference changes to Docker and source asset mutates; ordinary Q&A does not create runs,
	// and reusing without a new environment keeps the frozen snapshot.
	if _, err := h.repo.PutAssistantPreferences(u.ID, domain.AssistantPreferences{WorkspaceDriver: domain.SandboxDriverDocker}); err != nil {
		t.Fatal(err)
	}
	mutated := msb
	mutated.Dockerfile = &domain.SandboxDockerfile{Content: "FROM alpine:3.21\n"}
	mutated.Environment = map[string]string{"ORIGINAL_ENV": "changed-after-freeze"}
	if err := h.repo.PutSandbox(mutated); err != nil {
		t.Fatal(err)
	}
	// Ordinary Q&A never calls workbench_workspace_open: nothing runs in between.
	runsAfterEdit := len(h.repo.Runs())
	reused, err := gw.bindConversationWorkspace(context.Background(), s, workspaceOpenChoice{})
	if err != nil || !reused.Reused || reused.Created || reused.Run.ID != bound.Run.ID || len(h.repo.Runs()) != runsAfterEdit {
		t.Fatalf("AC-20 workspace not reused after preference change: %+v err=%v", reused, err)
	}
	frozen := reused.Run.WorkflowSnapshot.SandboxSnapshot
	if frozen == nil || frozen.Profile.Driver != domain.SandboxDriverMicrosandbox || frozen.Dockerfile == nil ||
		frozen.Dockerfile.Content != "FROM alpine:3.20\n" || frozen.Profile.Environment["ORIGINAL_ENV"] != "frozen-value" {
		t.Fatalf("AC-20 frozen snapshot was altered: %+v", frozen)
	}
}

// AC-04: scheduled AI prompt tasks (/api/assistant/tasks) reuse the conversation selection path
// with the saver's identity, preferences, and conversation project scope.
// This verifies identity/preference/scope propagation only; external LLM CLI is not executed.
func TestAssistantTaskMicrosandboxUsesSaverIdentityAndScope(t *testing.T) {
	fx := newSelFixture(t)
	fx.f.e.ConfigureExecution("msb-task-http", "host", time.Minute, false)
	gw := agentToolGateway{deps: &deps{repo: fx.f.s, engine: fx.f.e}}

	saver := domain.User{LoginName: "msb-task-saver", ChineseName: "保存人"}
	other := domain.User{LoginName: "msb-task-other", ChineseName: "其他成员"}
	for _, u := range []*domain.User{&saver, &other} {
		if err := fx.f.s.PutUser(*u); err != nil {
			t.Fatal(err)
		}
	}
	saver, _ = fx.f.s.UserByLoginName("msb-task-saver")
	other, _ = fx.f.s.UserByLoginName("msb-task-other")
	if _, err := fx.f.s.PutAssistantPreferences(saver.ID, domain.AssistantPreferences{WorkspaceDriver: domain.SandboxDriverMicrosandbox}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.f.s.PutAssistantPreferences(other.ID, domain.AssistantPreferences{WorkspaceDriver: domain.SandboxDriverDocker}); err != nil {
		t.Fatal(err)
	}

	// Project where another user (other) is Owner and saver is a member.
	projID := "msb-task-proj"
	if err := fx.f.s.PutProject(domain.Project{
		ID: projID, Name: "Task Project", OwnerID: other.ID,
		Members: []domain.ProjectMember{{UserID: saver.ID, Role: domain.ProjectRoleMember}},
	}); err != nil {
		t.Fatal(err)
	}
	projMSB := msbAutoPutAsset(t, fx.f.s, domain.SandboxProfile{
		ID: "task-proj-msb", Name: "Task Proj MSB", ProjectID: projID, Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	})
	sharedMSB := msbAutoPutAsset(t, fx.f.s, domain.SandboxProfile{
		ID: "task-shared-msb", Name: "Task Shared MSB", ProjectID: selProj2, Shared: true, Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	})

	// Tasks are persisted and resolved through production task helpers; no task field is added
	// (git diff confirms assistant_tasks.go and domain.AssistantTask are untouched).
	for _, scope := range []struct {
		name      string
		projectID string
	}{
		{name: "project task", projectID: projID},
		{name: "personal task", projectID: ""},
	} {
		t.Run(scope.name, func(t *testing.T) {
			task := assistantTask{ID: "msb-task-" + scope.name, UserID: saver.ID, ProjectID: scope.projectID, Name: "巡检", Prompt: "检查", Enabled: true, IntervalSec: 60}
			if err := saveAssistantTask(fx.f.s, saver.ID, task); err != nil {
				t.Fatal(err)
			}
			// Real production due-task resolution (same source listDueAssistantTasks feeds tickAssistantTasks):
			// due item carries UserID = task.UserID, and executeAssistantTask loads user from task.UserID.
			dueAll := listDueAssistantTasks(fx.f.s, time.Now().UTC().Add(time.Hour))
			var due assistantDueTask
			foundDue := false
			for _, d := range dueAll {
				if d.Task.ID == task.ID {
					due, foundDue = d, true
					break
				}
			}
			if !foundDue || due.UserID != task.UserID || due.Task.ProjectID != scope.projectID {
				t.Fatalf("due task identity/project mismatch: found=%v due=%+v task=%+v", foundDue, due, task)
			}
			saverUser, ok := fx.f.s.User(due.UserID)
			if !ok {
				t.Fatal("saver user missing")
			}
			// Session ProjectID and user mirror executeAssistantTask's req construction (ProjectID: task.ProjectID,
			// AuthorID: user.ID). External LLM CLI is not invoked (see implementation report).
			sess := msbAutoNewChat(t, fx.f.s, saverUser, due.Task.ProjectID, "sess-"+due.Task.ID)
			attachReadyMSBChatRunner(t, fx.f.s, saverUser.ID, sess.ChatSessionID)
			choices, preferred := gw.conversationSandboxChoices(sess)
			if preferred == "" || conversationSandboxKind(choices[0]) != domain.SandboxDriverMicrosandbox {
				t.Fatalf("task did not inherit saver microsandbox preference: preferred=%q", preferred)
			}
			ids := sandboxIDs(choices)
			if scope.projectID != "" {
				if !slices.Contains(ids, projMSB.ID) || !slices.Contains(ids, sharedMSB.ID) || slices.Contains(ids, fx.foreignPriv.ID) {
					t.Fatalf("project task scope wrong: %v", ids)
				}
			} else if slices.Contains(ids, projMSB.ID) || !slices.Contains(ids, sharedMSB.ID) {
				t.Fatalf("personal task scope wrong: %v", ids)
			}
			bound, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{})
			if err != nil || bound.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
				t.Fatalf("task default workspace did not bind Microsandbox: %+v err=%v", bound, err)
			}
			if fx.f.s.AssistantPreferences(other.ID).WorkspaceDriver != domain.SandboxDriverDocker {
				t.Fatal("other user preference changed")
			}
		})
	}
}

// NFR-002 (HTTP side): model prompt only serializes minimal candidate metadata and redacts secrets.
func TestSOPSandboxSelectionPromptRedactsAndOmitsSandboxSecrets(t *testing.T) {
	user := domain.User{ID: 77, LoginName: "prompt-owner", CodeBuddyAPIKey: "SECRET_PROMPT_KEY_998877"}
	const envSecret = "SECRET_ENV_998877"
	const dockerSecret = "SECRET_DOCKERFILE_BODY_998877"
	profile := domain.SandboxProfile{
		ID: "msb-prompt-source", Name: "MSB JDK21", ProjectID: "proj-prompt",
		Driver: domain.SandboxDriverMicrosandbox, Toolchain: "JDK 21",
		Environment: map[string]string{"API_TOKEN": envSecret},
		Dockerfile:  &domain.SandboxDockerfile{Content: "FROM eclipse-temurin:21-jdk\n# " + dockerSecret + "\n"},
	}
	// Preconditions: source profile really carries the sensitive values; the user key really appears in Task.
	if !strings.Contains(profile.Environment["API_TOKEN"], envSecret) || !strings.Contains(profile.Dockerfile.Content, dockerSecret) {
		t.Fatal("source profile secret precondition broken")
	}
	sel := engine.SOPSandboxSelection{
		WorkflowName: "Build", Task: "compile with " + user.CodeBuddyAPIKey + " safely",
		DefaultSandboxID: repo.DefaultSandboxProfileID,
		Candidates: []engine.SOPSandboxCandidate{
			// Same metadata projection as SOPSandboxCandidate: profile carries env/Dockerfile, candidate must not.
			{ID: profile.ID, Name: profile.Name, Driver: profile.Driver, Toolchain: profile.Toolchain, Project: true},
		},
	}
	prompt := sopSandboxSelectionPrompt(sel, user)
	if prompt == "" {
		t.Fatal("empty prompt")
	}
	if !strings.Contains(prompt, "compile with ") || strings.Contains(prompt, user.CodeBuddyAPIKey) {
		t.Fatalf("user secret key was not redacted from Task: %s", prompt)
	}
	for _, leak := range []string{envSecret, dockerSecret, "eclipse-temurin", "API_TOKEN"} {
		if strings.Contains(prompt, leak) {
			t.Fatalf("prompt leaked sandbox recipe/secret %q: %s", leak, prompt)
		}
	}
	if !strings.Contains(prompt, `"driver":"microsandbox"`) || !strings.Contains(prompt, `"toolchain":"JDK 21"`) {
		t.Fatalf("prompt missing microsandbox driver/toolchain metadata: %s", prompt)
	}
	var decoded struct {
		Candidates []map[string]any `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(prompt), &decoded); err != nil || len(decoded.Candidates) != 1 {
		t.Fatalf("prompt candidates JSON decode: %v", err)
	}
	allowedKeys := map[string]bool{"id": true, "name": true, "driver": true, "toolchain": true, "projectSandbox": true}
	for key := range decoded.Candidates[0] {
		if !allowedKeys[key] {
			t.Fatalf("candidate JSON contains non-metadata field %q", key)
		}
	}
}

// AC-11, AC-12, AC-13, AC-18 HTTP side across /api/runs(/preflight) and /api/issues/:id/dispatch(-preflight).
func TestMicrosandboxAutoSelectionRunAndPreflightHTTP(t *testing.T) {
	fx := newSelFixture(t)
	fx.f.e.ConfigureExecution("msb-http-test", "host", time.Minute, false)

	runner := domain.Runner{
		ID: "msb-http-pinned-runner", Name: "HTTP Pinned MSB Host", OS: "linux", Arch: "amd64",
		Status: domain.RunnerStatusOnline, RunnerVersion: "99.0.0", NativeSandboxAvailable: false, OwnerUserID: fx.owner.ID,
	}
	if err := fx.f.s.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	if err := fx.f.s.SetRunnerSharedProjects(runner.ID, fx.owner.ID, []string{selProj1}); err != nil {
		t.Fatal(err)
	}
	setConversationRunnerMSBState(t, fx.f.s, runner.ID, "unready")

	// Auto-select LOOP bound to runner on its script node, and preferred repo pointing at another MSB.
	autoWF := domain.WorkflowDefinition{
		ID: "msb-http-auto-wf", Name: "MSB Auto HTTP", ProjectID: selProj1, Status: "published", Version: 1,
		AutoSelectSandbox: true,
		Nodes:             []domain.WorkflowNode{{ID: "build", Name: "Build", Type: "script", ScriptLanguage: "shell", Script: "true", ExecutionRunnerID: runner.ID}},
	}
	if err := fx.f.s.PutWorkflow(autoWF); err != nil {
		t.Fatal(err)
	}
	dockerOther := msbAutoPutAsset(t, fx.f.s, domain.SandboxProfile{
		ID: "msb-http-other-docker", Name: "Other Docker", ProjectID: selProj1, Driver: domain.SandboxDriverDocker,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	})
	repoDef := domain.Repository{
		ID: "msb-http-repo", ProjectID: selProj1, Name: "MSB HTTP Repo", Provider: domain.RepositoryProviderHTTPS,
		CloneURL: "https://git.example.test/msb-http.git", DefaultBranch: "main", PreferredSandboxID: dockerOther.ID,
	}
	if err := fx.f.s.PutRepository(repoDef); err != nil {
		t.Fatal(err)
	}

	// AC-12 explicit fixed MSB LOOP (with repo preferred different) must never call model.
	explicitWF := autoWF
	explicitWF.ID = "msb-http-explicit-wf"
	explicitWF.AutoSelectSandbox = false
	explicitWF.SandboxProfileID = fx.msbA.ID
	explicitWF.Nodes = []domain.WorkflowNode{{ID: "build", Name: "Build", Type: "script", ScriptLanguage: "shell", Script: "true", ExecutionRunnerID: runner.ID}}
	if err := fx.f.s.PutWorkflow(explicitWF); err != nil {
		t.Fatal(err)
	}

	modelCalls := 0
	returnMSB := true
	fx.f.e.SelectSOPSandbox = func(_ context.Context, sel engine.SOPSandboxSelection) string {
		modelCalls++
		if !slices.ContainsFunc(sel.Candidates, func(c engine.SOPSandboxCandidate) bool { return c.Driver == domain.SandboxDriverMicrosandbox }) {
			t.Errorf("no microsandbox candidate in HTTP model selection: %+v", sel.Candidates)
		}
		if returnMSB {
			for _, c := range sel.Candidates {
				if c.ID == fx.msbB.ID {
					return c.ID
				}
			}
		}
		return ""
	}

	// AC-13 / AC-11 preflight without preferred interference: unready MSB on runner, model calls 0, no Run rows.
	// AC-13: preflight with preferred MSB unready on runner: model calls 0, no Run rows.
	repoPrefMSB := repoDef
	repoPrefMSB.ID = "msb-http-msb-pref-repo"
	repoPrefMSB.Name = "MSB Pref Repo"
	repoPrefMSB.CloneURL = "https://git.example.test/msb-pref.git"
	repoPrefMSB.PreferredSandboxID = fx.msbB.ID
	if err := fx.f.s.PutRepository(repoPrefMSB); err != nil {
		t.Fatal(err)
	}
	callsBeforePref := modelCalls
	runsBefore := len(fx.f.s.Runs())
	preAuto := requestJSONAuthed[engine.SOPRunPreflight](t, fx.f.h, fx.owner, http.MethodPost, "/api/runs/preflight",
		map[string]any{"workflowId": autoWF.ID, "projectId": selProj1, "repositoryId": repoPrefMSB.ID}, http.StatusOK)
	// FR-006 AC-10 更新跨层准入预期，FR-005 选型断言保留：首选 MSB 未就绪预检阻塞但 Sandbox 仍指向 MSB、模型调用 0、run 数不变。
	if preAuto.Blocker == "" || preAuto.Sandbox != fx.msbB.Name || modelCalls != callsBeforePref || len(fx.f.s.Runs()) != runsBefore {
		t.Fatalf("FR-006 AC-10 unready MSB preferred preflight must block with MSB and no model/run: blocker=%q sandbox=%q callsDelta=%d runsDelta=%d", preAuto.Blocker, preAuto.Sandbox, modelCalls-callsBeforePref, len(fx.f.s.Runs())-runsBefore)
	}

	// Preflight invalid preferred -> HTTP 200 with Blocker, model not called.
	badPrefRepo := repoDef
	badPrefRepo.ID = "msb-http-bad-pref-repo"
	badPrefRepo.Name = "Bad Pref Repo"
	badPrefRepo.CloneURL = "https://git.example.test/msb-bad-pref.git"
	badPrefRepo.PreferredSandboxID = "msb-http-deleted-preferred"
	deletedPref := msbAutoPutAsset(t, fx.f.s, domain.SandboxProfile{
		ID: "msb-http-deleted-preferred", Name: "Deleted Pref", ProjectID: selProj1, Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	})
	if err := fx.f.s.PutRepository(badPrefRepo); err != nil {
		t.Fatal(err)
	}
	if err := fx.f.s.DeleteSandbox(deletedPref.ID); err != nil {
		t.Fatal(err)
	}
	callsBeforeBadPre := modelCalls
	blockedRunPre := requestJSONAuthed[engine.SOPRunPreflight](t, fx.f.h, fx.owner, http.MethodPost, "/api/runs/preflight",
		map[string]any{"workflowId": autoWF.ID, "projectId": selProj1, "repositoryId": badPrefRepo.ID}, http.StatusOK)
	if !strings.Contains(blockedRunPre.Blocker, "首选沙箱") || modelCalls != callsBeforeBadPre {
		t.Fatalf("AC-11 /api/runs/preflight blocker=%q callsDelta=%d", blockedRunPre.Blocker, modelCalls-callsBeforeBadPre)
	}

	// Issue bound to runner and repository for dispatch-preflight and dispatch.
	issue := domain.Issue{
		ID: "msb-http-issue", ProjectID: selProj1, Title: "Use JDK 21 MSB", Status: "todo",
		WorkflowID: autoWF.ID, RepositoryID: repoDef.ID, ExecutionRunnerID: runner.ID,
	}
	if err := fx.f.s.PutIssue(issue); err != nil {
		t.Fatal(err)
	}
	issueBadPref := domain.Issue{
		ID: "msb-http-issue-bad-pref", ProjectID: selProj1, Title: "Bad pref issue", Status: "todo",
		WorkflowID: autoWF.ID, RepositoryID: badPrefRepo.ID,
	}
	if err := fx.f.s.PutIssue(issueBadPref); err != nil {
		t.Fatal(err)
	}

	// AC-11 dispatch-preflight with deleted preferred sandbox: Blocker HTTP 200, model not called.
	blockedDispatchPre := requestJSONAuthed[engine.SOPRunPreflight](t, fx.f.h, fx.owner, http.MethodPost, "/api/issues/"+issueBadPref.ID+"/dispatch-preflight", map[string]any{}, http.StatusOK)
	if !strings.Contains(blockedDispatchPre.Blocker, "首选沙箱") || modelCalls != callsBeforeBadPre {
		t.Fatalf("AC-11 dispatch-preflight blocker=%q callsDelta=%d", blockedDispatchPre.Blocker, modelCalls-callsBeforeBadPre)
	}

	// AC-13 dispatch-preflight on issue with unready MSB repository preference resolves MSB with
	// Blocker == "" and never calls model or creates runs.
	issuePrefMSB := domain.Issue{
		ID: "msb-http-issue-msb-pref", ProjectID: selProj1, Title: "MSB pref preflight", Status: "todo",
		WorkflowID: autoWF.ID, RepositoryID: repoPrefMSB.ID, ExecutionRunnerID: runner.ID,
	}
	if err := fx.f.s.PutIssue(issuePrefMSB); err != nil {
		t.Fatal(err)
	}
	runsBeforeIssuePre := len(fx.f.s.Runs())
	callsBeforeIssuePre := modelCalls
	issuePre := requestJSONAuthed[engine.SOPRunPreflight](t, fx.f.h, fx.owner, http.MethodPost, "/api/issues/"+issuePrefMSB.ID+"/dispatch-preflight", map[string]any{}, http.StatusOK)
	// FR-006 AC-10 更新跨层准入预期，FR-005 选型断言保留：派发预检首选 MSB 未就绪阻塞，仍解析出 MSB 且不调用模型/建 run。
	if issuePre.Blocker == "" || issuePre.Sandbox != fx.msbB.Name || modelCalls != callsBeforeIssuePre || len(fx.f.s.Runs()) != runsBeforeIssuePre {
		t.Fatalf("FR-006 AC-10 dispatch-preflight must block unready MSB while keeping MSB with no model/run: sandbox=%q blocker=%q callsDelta=%d", issuePre.Sandbox, issuePre.Blocker, modelCalls-callsBeforeIssuePre)
	}

	// FR-006 AC-14 更新跨层准入预期，FR-005 选型断言保留：后续 201/冻结快照端到端断言在目标机恢复当前周期就绪后原样执行（未就绪拒绝由 FR-006 AC-13/AC-23 专项测试覆盖）。
	setConversationRunnerMSBState(t, fx.f.s, runner.ID, "ready")

	// AC-12 explicit binding via /api/runs and /api/issues/:id/dispatch skips model.
	explicitBody := map[string]any{"workflowId": explicitWF.ID, "projectId": selProj1}
	explicitRun := requestJSONAuthed[domain.Run](t, fx.f.h, fx.owner, http.MethodPost, "/api/runs", explicitBody, http.StatusCreated)
	if explicitRun.WorkflowSnapshot.SandboxProfileID != fx.msbA.ID || explicitRun.WorkflowSnapshot.SandboxSnapshot == nil ||
		explicitRun.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatalf("AC-12 /api/runs explicit snapshot wrong: %+v", explicitRun.WorkflowSnapshot)
	}
	explicitIssue := issue
	explicitIssue.ID = "msb-http-explicit-issue"
	explicitIssue.WorkflowID = explicitWF.ID
	if err := fx.f.s.PutIssue(explicitIssue); err != nil {
		t.Fatal(err)
	}
	explicitTask := requestJSONAuthed[domain.Task](t, fx.f.h, fx.owner, http.MethodPost, "/api/issues/"+explicitIssue.ID+"/dispatch", map[string]any{}, http.StatusCreated)
	explicitDispatched := requestJSONAuthed[domain.Run](t, fx.f.h, fx.owner, http.MethodGet, "/api/runs/"+explicitTask.RunID, nil, http.StatusOK)
	if explicitDispatched.WorkflowSnapshot.SandboxProfileID != fx.msbA.ID ||
		explicitDispatched.ExecutionContext.ExecutionRunnerID != runner.ID {
		t.Fatalf("AC-12 explicit dispatch lost MSB or machine binding: sb=%s runner=%s",
			explicitDispatched.WorkflowSnapshot.SandboxProfileID, explicitDispatched.ExecutionContext.ExecutionRunnerID)
	}
	if modelCalls != callsBeforeBadPre {
		t.Fatalf("explicit binding invoked model: delta=%d", modelCalls-callsBeforeBadPre)
	}

	// AC-18 auto mode: repository preferred points to Microsandbox (switch repo preferred to fx.msbB.ID), unready runner,
	// POST /api/runs and /api/issues/:id/dispatch select MSB, keep runner constraint, and freeze driver.
	repoDef.PreferredSandboxID = fx.msbB.ID
	if err := fx.f.s.PutRepository(repoDef); err != nil {
		t.Fatal(err)
	}
	callsBeforeStart := modelCalls
	autoRun := requestJSONAuthed[domain.Run](t, fx.f.h, fx.owner, http.MethodPost, "/api/runs",
		map[string]any{"workflowId": autoWF.ID, "projectId": selProj1, "repositoryId": repoDef.ID}, http.StatusCreated)
	if autoRun.WorkflowSnapshot.SandboxProfileID != fx.msbB.ID || autoRun.WorkflowSnapshot.SandboxSnapshot == nil ||
		autoRun.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox ||
		autoRun.ExecutionContext.ExecutionRunnerID != runner.ID {
		t.Fatalf("AC-18 /api/runs auto MSB snapshot/machine wrong: id=%s runner=%s snapshot=%+v",
			autoRun.WorkflowSnapshot.SandboxProfileID, autoRun.ExecutionContext.ExecutionRunnerID, autoRun.WorkflowSnapshot.SandboxSnapshot)
	}
	if modelCalls != callsBeforeStart {
		t.Fatalf("repository preferred auto selection called model: delta=%d", modelCalls-callsBeforeStart)
	}

	// Auto mode with model selecting MSB on a fresh issue bound to a repository without preferred sandbox.
	modelRepo := domain.Repository{
		ID: "msb-http-model-repo", ProjectID: selProj1, Name: "Model Repo", Provider: domain.RepositoryProviderHTTPS,
		CloneURL: "https://git.example.test/msb-model.git", DefaultBranch: "main",
	}
	if err := fx.f.s.PutRepository(modelRepo); err != nil {
		t.Fatal(err)
	}
	autoProjWF := domain.WorkflowDefinition{
		ID: "msb-http-model-auto-wf", Name: "MSB Model Auto", ProjectID: selProj1, Status: "published", Version: 1, AutoSelectSandbox: true,
		Nodes: []domain.WorkflowNode{{ID: "build", Name: "Build", Type: "script", ScriptLanguage: "shell", Script: "true", ExecutionRunnerID: runner.ID}},
	}
	if err := fx.f.s.PutWorkflow(autoProjWF); err != nil {
		t.Fatal(err)
	}
	issueAuto := issue
	issueAuto.RepositoryID = modelRepo.ID
	issueAuto.RepositoryIDs = nil
	issueAuto.WorkflowID = autoProjWF.ID
	issueAuto.ID = "msb-http-model-auto-issue"
	if err := fx.f.s.PutIssue(issueAuto); err != nil {
		t.Fatal(err)
	}
	task := requestJSONAuthed[domain.Task](t, fx.f.h, fx.owner, http.MethodPost, "/api/issues/"+issueAuto.ID+"/dispatch", map[string]any{}, http.StatusCreated)
	dispatched := requestJSONAuthed[domain.Run](t, fx.f.h, fx.owner, http.MethodGet, "/api/runs/"+task.RunID, nil, http.StatusOK)
	if dispatched.WorkflowSnapshot.SandboxProfileID != fx.msbB.ID || dispatched.WorkflowSnapshot.SandboxSnapshot == nil ||
		dispatched.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox ||
		dispatched.ExecutionContext.ExecutionRunnerID != runner.ID {
		t.Fatalf("AC-18 dispatch selected snapshot wrong: %+v runner=%s", dispatched.WorkflowSnapshot, dispatched.ExecutionContext.ExecutionRunnerID)
	}
	hasEvent := slices.ContainsFunc(dispatched.Events, func(ev domain.RunEvent) bool {
		return ev.Type == domain.RunEventSandboxSelected && strings.Contains(ev.Message, fx.msbB.ID)
	})
	if !hasEvent {
		t.Fatalf("dispatch missing sandbox.selected event with MSB ID: %+v", dispatched.Events)
	}
	if modelCalls <= callsBeforeStart {
		t.Fatalf("expected model to select for repository without preference: calls before=%d after=%d", callsBeforeStart, modelCalls)
	}
}

func setChatExecutionRunner(t *testing.T, s *repo.Store, userID int64, sessionID, runnerID string) {
	t.Helper()
	stored, ok := s.AssistantSession(userID, sessionID)
	if !ok {
		t.Fatalf("session %s missing", sessionID)
	}
	stored.ExecutionTarget = &domain.AssistantExecutionTarget{Pool: domain.ExecutionModeRunner, RunnerID: runnerID}
	if err := s.PutAssistantSession(userID, stored); err != nil {
		t.Fatal(err)
	}
}

func attachReadyMSBChatRunner(t *testing.T, s *repo.Store, userID int64, sessionID string) string {
	t.Helper()
	rid := "msb-chat-bound-" + sessionID
	r := domain.Runner{ID: rid, Name: rid, OwnerUserID: userID, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0", Status: domain.RunnerStatusOnline}
	if err := s.RegisterRunner(r, false); err != nil {
		t.Fatal(err)
	}
	setConversationRunnerMSBState(t, s, rid, "ready")
	stored, ok := s.AssistantSession(userID, sessionID)
	if !ok {
		t.Fatalf("session %s missing", sessionID)
	}
	stored.ExecutionTarget = &domain.AssistantExecutionTarget{Pool: domain.ExecutionModeRunner, RunnerID: rid}
	if err := s.PutAssistantSession(userID, stored); err != nil {
		t.Fatal(err)
	}
	return rid
}
