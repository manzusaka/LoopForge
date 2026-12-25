package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"

	"github.com/gin-gonic/gin"
)

// readyRunnerMicrosandboxReport builds a fresh, fully passing readiness
// report: admission decisions read the report, not the legacy boolean bit.
func readyRunnerMicrosandboxReport() *domain.MicrosandboxReadiness {
	checkedAt := time.Now().UTC().Add(-time.Minute)
	return &domain.MicrosandboxReadiness{
		StartedAt: checkedAt.Add(-time.Second), CheckedAt: checkedAt,
		Checks: []domain.MicrosandboxCheck{
			{Key: domain.MicrosandboxCheckOSArch, Status: domain.MicrosandboxCheckPassed, Version: "linux/amd64"},
			{Key: domain.MicrosandboxCheckRunnerVersion, Status: domain.MicrosandboxCheckPassed, Version: domain.RunnerVersionMicrosandbox},
			{Key: domain.MicrosandboxCheckKVM, Status: domain.MicrosandboxCheckPassed},
			{Key: domain.MicrosandboxCheckRuntime, Status: domain.MicrosandboxCheckPassed, Version: "msb 0.8.6"},
			{Key: domain.MicrosandboxCheckDocker, Status: domain.MicrosandboxCheckPassed, Version: "27.0"},
		},
	}
}

func TestConversationMicrosandboxChoicesFilterBeforePreference(t *testing.T) {
	h, user, session := chatSandboxFixture(t)
	micro := domain.SandboxProfile{ID: "conversation-micro", Name: "Conversation Micro", Toolchain: "go", ProjectID: "workbench", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM golang"}}
	if err := h.repo.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	if _, err := h.repo.PutAssistantPreferences(user.ID, domain.AssistantPreferences{WorkspaceDriver: domain.SandboxDriverMicrosandbox}); err != nil {
		t.Fatal(err)
	}
	gateway := agentToolGateway{deps: h.deps}
	for _, tc := range []struct {
		name       string
		runner     domain.Runner
		compatible bool
	}{
		{name: "online capable", runner: domain.Runner{Status: "online", OS: "linux", RunnerVersion: domain.RunnerVersionMicrosandbox, MicrosandboxAvailable: true, NativeSandboxAvailable: true, MicrosandboxReadiness: readyRunnerMicrosandboxReport()}, compatible: true},
		{name: "online unreported", runner: domain.Runner{Status: "online", OS: "linux", NativeSandboxAvailable: true}, compatible: false},
		{name: "offline", runner: domain.Runner{Status: "offline", OS: "linux", MicrosandboxAvailable: true, NativeSandboxAvailable: true, MicrosandboxReadiness: readyRunnerMicrosandboxReport()}, compatible: false},
		{name: "non Linux", runner: domain.Runner{Status: "online", OS: "darwin", MicrosandboxAvailable: true, NativeSandboxAvailable: true, MicrosandboxReadiness: readyRunnerMicrosandboxReport()}, compatible: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := tc.runner
			runner.ID = "conversation-micro-runner"
			if err := h.repo.PutRunner(runner); err != nil {
				t.Fatal(err)
			}
			session.ExecutionRunnerID = runner.ID
			choices, preferred := gateway.conversationSandboxChoices(session)
			offered := slices.ContainsFunc(choices, func(profile domain.SandboxProfile) bool { return profile.ID == micro.ID })
			if offered != tc.compatible {
				t.Fatalf("Microsandbox offered=%v, want %v: %+v", offered, tc.compatible, choices)
			}
			if tc.compatible && preferred != micro.ID || !tc.compatible && preferred != "" {
				t.Fatalf("preference = %q, compatible=%v", preferred, tc.compatible)
			}
			for _, id := range []string{repo.DefaultSandboxProfileID, repo.TestNativeSandboxID} {
				if !slices.ContainsFunc(choices, func(profile domain.SandboxProfile) bool { return profile.ID == id }) {
					t.Fatalf("existing sandbox %s was filtered out: %+v", id, choices)
				}
			}
		})
	}

	oldProbe := assistantMicrosandboxPlatformAvailable
	t.Cleanup(func() { assistantMicrosandboxPlatformAvailable = oldProbe })
	session.ExecutionRunnerID = ""
	h.engine.ConfigureExecution("conversation-worker", "test", time.Minute, true)
	assistantMicrosandboxPlatformAvailable = func() bool { return true }
	if choices, _ := gateway.conversationSandboxChoices(session); !slices.ContainsFunc(choices, func(profile domain.SandboxProfile) bool { return profile.ID == micro.ID }) {
		t.Fatal("successful local probe did not offer Microsandbox")
	}
	assistantMicrosandboxPlatformAvailable = func() bool { return false }
	if choices, _ := gateway.conversationSandboxChoices(session); slices.ContainsFunc(choices, func(profile domain.SandboxProfile) bool { return profile.ID == micro.ID }) {
		t.Fatal("failed local probe offered Microsandbox")
	}
	assistantMicrosandboxPlatformAvailable = func() bool { return true }
	h.engine.ConfigureExecution("api-only", "test", time.Minute, false)
	if h.engine.LocalExecutionEnabled() {
		t.Fatal("test setup did not disable local execution")
	}
	if choices, _ := gateway.conversationSandboxChoices(session); slices.ContainsFunc(choices, func(profile domain.SandboxProfile) bool { return profile.ID == micro.ID }) {
		t.Fatal("disabled local execution offered Microsandbox")
	}
}

func TestConversationMicrosandboxSnapshotSurvivesSourceAndSelectionChanges(t *testing.T) {
	h, user, session := chatSandboxFixture(t)
	for _, profile := range []domain.SandboxProfile{
		{ID: "workspace-micro-a", Name: "Micro A", ProjectID: "workbench", Driver: domain.SandboxDriverMicrosandbox, Environment: map[string]string{"VERSION": "one"}, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20", Files: map[string]string{"version.txt": "one"}}},
		{ID: "workspace-micro-b", Name: "Micro B", ProjectID: "workbench", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}},
	} {
		if err := h.repo.PutSandbox(profile); err != nil {
			t.Fatal(err)
		}
	}
	first, err := h.engine.StartConversationWorkspace("inspect", domain.TelemetryContext{ProjectID: "workbench"}, "workspace-micro-a")
	if err != nil {
		t.Fatal(err)
	}
	if first.WorkflowSnapshot.SandboxSnapshot.Profile.Environment["VERSION"] != "one" {
		t.Fatalf("initial snapshot = %+v", first.WorkflowSnapshot.SandboxSnapshot)
	}
	source, _ := h.repo.Sandbox("workspace-micro-a")
	source.Environment["VERSION"] = "two"
	source.Dockerfile.Content = "FROM alpine:3.21"
	source.Dockerfile.Files["version.txt"] = "two"
	if err := h.repo.PutSandbox(source); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]string{"sandboxProfileId": "workspace-micro-b"})
	c, rec := workbenchContext(user, "PUT", "/", bytes.NewBuffer(payload))
	c.Params = gin.Params{{Key: "id", Value: session.ChatSessionID}}
	h.sessionSandbox(c)
	if rec.Code != 200 {
		t.Fatalf("switch selection: %d %s", rec.Code, rec.Body.String())
	}
	frozen, _ := h.repo.RunState(first.ID)
	if frozen.WorkflowSnapshot.SandboxSnapshot.Profile.Environment["VERSION"] != "one" ||
		frozen.WorkflowSnapshot.SandboxSnapshot.Dockerfile.Content != "FROM alpine:3.20" ||
		frozen.WorkflowSnapshot.SandboxSnapshot.Dockerfile.Files["version.txt"] != "one" {
		t.Fatalf("history changed after source/update and selection switch: %+v", frozen.WorkflowSnapshot.SandboxSnapshot)
	}
	second, err := h.engine.StartConversationWorkspace("inspect again", domain.TelemetryContext{ProjectID: "workbench"}, "workspace-micro-a")
	if err != nil {
		t.Fatal(err)
	}
	if second.WorkflowSnapshot.SandboxSnapshot.Profile.Environment["VERSION"] != "two" || second.WorkflowSnapshot.SandboxSnapshot.Dockerfile.Files["version.txt"] != "two" {
		t.Fatalf("new workspace did not freeze the new source version: %+v", second.WorkflowSnapshot.SandboxSnapshot)
	}
}

func TestConversationAgentCannotSelectFilteredMicrosandbox(t *testing.T) {
	h, _, session := chatSandboxFixture(t)
	micro := domain.SandboxProfile{ID: "agent-filtered-micro", Name: "Filtered Micro", ProjectID: "workbench", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	if err := h.repo.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	runner := domain.Runner{ID: "agent-filtered-runner", Status: "online", OS: "linux", RunnerVersion: domain.RunnerVersionMicrosandbox, MicrosandboxAvailable: false}
	if err := h.repo.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	session.ExecutionRunnerID = runner.ID
	gateway := agentToolGateway{deps: h.deps}
	// The workspace gate for a platform target reads the platform node's own
	// readiness report; stub it so this test exercises the runner binding.
	oldProbe := assistantMicrosandboxPlatformAvailable
	assistantMicrosandboxPlatformAvailable = func() bool { return true }
	t.Cleanup(func() { assistantMicrosandboxPlatformAvailable = oldProbe })
	before := len(h.repo.Runs())
	if _, err := gateway.bindConversationWorkspace(context.Background(), session, workspaceOpenChoice{SandboxID: micro.ID}); err == nil {
		t.Fatal("Agent selected a Microsandbox that was filtered from its candidates")
	}
	if after := len(h.repo.Runs()); after != before {
		t.Fatalf("rejected Agent selection created a workspace: before=%d after=%d", before, after)
	}

	runner.MicrosandboxAvailable = true
	runner.MicrosandboxReadiness = readyRunnerMicrosandboxReport()
	if err := h.repo.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	if _, err := gateway.bindConversationWorkspace(context.Background(), session, workspaceOpenChoice{SandboxID: micro.ID}); err != nil {
		t.Fatalf("compatible Agent selection failed: %v", err)
	}
	runner.MicrosandboxAvailable = false
	// Capabilities broke: a real runner reports a failing round, which the
	// freshness window honours immediately (a nil report would keep the last
	// passing one for the TTL).
	runner.MicrosandboxReadiness = readyRunnerMicrosandboxReport()
	runner.MicrosandboxReadiness.Checks[4] = domain.MicrosandboxCheck{Key: domain.MicrosandboxCheckDocker, Status: domain.MicrosandboxCheckFailed, Reason: "Docker 构建环境不可用"}
	if err := h.repo.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	if _, err := gateway.bindConversationWorkspace(context.Background(), session, workspaceOpenChoice{SandboxID: micro.ID}); err == nil {
		t.Fatal("Agent reused an existing workspace after its Microsandbox became incompatible")
	}
	if got := len(h.repo.Runs()); got != before+1 {
		t.Fatalf("rejected workspace reuse changed run count: got=%d want=%d", got, before+1)
	}
}

func TestSessionMicrosandboxSelectionAuthorizesPersonalAndLockedConversations(t *testing.T) {
	h, user, projectSession := chatSandboxFixture(t)
	for _, profile := range []domain.SandboxProfile{
		{ID: "project-micro", Name: "Project Micro", ProjectID: "workbench", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}},
		{ID: "shared-micro", Name: "Shared Micro", ProjectID: "other", Shared: true, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}},
		{ID: "private-micro", Name: "Private Micro", ProjectID: "other", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}},
	} {
		if err := h.repo.PutSandbox(profile); err != nil {
			t.Fatal(err)
		}
	}
	selectSandbox := func(sessionID, sandboxID string) int {
		payload, _ := json.Marshal(map[string]string{"sandboxProfileId": sandboxID})
		c, rec := workbenchContext(user, "PUT", "/", bytes.NewBuffer(payload))
		c.Params = gin.Params{{Key: "id", Value: sessionID}}
		h.sessionSandbox(c)
		return rec.Code
	}
	for _, tc := range []struct {
		sessionID, sandboxID string
		want                 int
	}{
		{projectSession.ChatSessionID, "project-micro", 200},
		{projectSession.ChatSessionID, "shared-micro", 200},
		{projectSession.ChatSessionID, "private-micro", 400},
	} {
		if got := selectSandbox(tc.sessionID, tc.sandboxID); got != tc.want {
			t.Fatalf("project session selecting %s: got %d, want %d", tc.sandboxID, got, tc.want)
		}
	}
	if err := h.repo.PutAssistantSession(user.ID, domain.AssistantSession{ID: "personal-micro-chat"}); err != nil {
		t.Fatal(err)
	}
	if got := selectSandbox("personal-micro-chat", "shared-micro"); got != 200 {
		t.Fatalf("personal conversation could not select shared Microsandbox: %d", got)
	}
	if got := selectSandbox("personal-micro-chat", "private-micro"); got != 400 {
		t.Fatalf("personal conversation selected a private Microsandbox: %d", got)
	}
	if saved, _ := h.repo.AssistantSession(user.ID, "personal-micro-chat"); saved.SandboxProfileID != "shared-micro" {
		t.Fatalf("rejected private selection changed personal conversation: %+v", saved)
	}

	for _, session := range []domain.AssistantSession{
		{ID: "task-micro-chat", ProjectID: "workbench", RunID: "task-run"},
		{ID: "shared-micro-chat", ProjectID: "workbench", Shared: true},
	} {
		if err := h.repo.PutAssistantSession(user.ID, session); err != nil {
			t.Fatal(err)
		}
		if got := selectSandbox(session.ID, "project-micro"); got != 403 {
			t.Fatalf("locked session %s selection status = %d", session.ID, got)
		}
	}
	if err := h.repo.BeginAssistantGeneration(domain.AssistantGeneration{ID: "micro-generation", SessionID: projectSession.ChatSessionID, UserID: user.ID, Status: "running", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	before, _ := h.repo.AssistantSession(user.ID, projectSession.ChatSessionID)
	if got := selectSandbox(projectSession.ChatSessionID, "project-micro"); got != 409 {
		t.Fatalf("running generation selection status = %d", got)
	}
	after, _ := h.repo.AssistantSession(user.ID, projectSession.ChatSessionID)
	if after.SandboxProfileID != before.SandboxProfileID {
		t.Fatal("running generation rejection changed the session selection")
	}
}
