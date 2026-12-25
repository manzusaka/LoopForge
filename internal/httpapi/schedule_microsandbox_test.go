package httpapi

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"
)

func TestPlanIssueDispatchCarriesMicrosandboxOverride(t *testing.T) {
	store, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := store.PutWorkflow(domain.WorkflowDefinition{ID: "dispatch-micro-wf", Name: "Dispatch", ProjectID: "platform", AutoSelectSandbox: true}); err != nil {
		t.Fatal(err)
	}
	issue := domain.Issue{ID: "dispatch-micro-issue", ProjectID: "platform", Title: "Dispatch", WorkflowID: "dispatch-micro-wf"}
	plan, err := planIssueDispatch(&deps{repo: store}, dispatchRequest{WorkflowID: issue.WorkflowID, ScheduleJobID: "micro-job", SandboxProfileID: "micro-from-request"}, issue, 1)
	if err != nil {
		t.Fatal(err)
	}
	if plan.execution.ScheduleSandboxProfileID != "micro-from-request" {
		t.Fatalf("dispatch lost the execution's sandbox override: %+v", plan.execution)
	}
}

func TestScheduleJobMicrosandboxOverrideSaveAndValidation(t *testing.T) {
	store, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	micro := domain.SandboxProfile{ID: "schedule-micro", Name: "Schedule Micro", ProjectID: "platform", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	if err := store.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	if err := store.PutWorkflow(domain.WorkflowDefinition{ID: "schedule-micro-wf", Name: "Scheduled", ProjectID: "platform", AutoSelectSandbox: true}); err != nil {
		t.Fatal(err)
	}
	api := New(store, engine.New(store, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces"))), tracker.NewService(), "", "")
	created := requestJSON[domain.ScheduleJob](t, api, http.MethodPost, "/api/schedule-jobs", map[string]any{
		"id": "schedule-micro-loop", "name": "Micro LOOP", "projectId": "platform", "workflowId": "schedule-micro-wf", "sandboxProfileId": micro.ID,
	}, http.StatusOK)
	if created.SandboxProfileID != micro.ID {
		t.Fatalf("LOOP override was not returned: %+v", created)
	}
	ai := requestJSON[domain.ScheduleJob](t, api, http.MethodPost, "/api/schedule-jobs", map[string]any{
		"id": "schedule-micro-ai", "name": "Micro AI", "projectId": "platform", "skipDispatch": true, "assistantPrompt": "inspect", "sandboxProfileId": micro.ID,
	}, http.StatusOK)
	if ai.SandboxProfileID != micro.ID {
		t.Fatalf("AI override was not returned: %+v", ai)
	}
	requestJSON[map[string]string](t, api, http.MethodPut, "/api/schedule-jobs", map[string]any{
		"id": created.ID, "name": created.Name, "projectId": created.ProjectID, "workflowId": created.WorkflowID, "sandboxProfileId": "missing-micro",
	}, http.StatusBadRequest)
	if saved, _ := store.ScheduleJob(created.ID); saved.SandboxProfileID != micro.ID {
		t.Fatalf("invalid override replaced stored job: %+v", saved)
	}
	cleared := requestJSON[domain.ScheduleJob](t, api, http.MethodPut, "/api/schedule-jobs", map[string]any{
		"id": created.ID, "name": created.Name, "projectId": created.ProjectID, "workflowId": created.WorkflowID, "sandboxProfileId": "",
	}, http.StatusOK)
	if cleared.SandboxProfileID != "" {
		t.Fatalf("empty override did not restore workflow-following behavior: %+v", cleared)
	}
}

func TestSharedScheduleSubscriptionKeepsPublishedMicrosandbox(t *testing.T) {
	store, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	micro := domain.SandboxProfile{ID: "published-micro", Name: "Published Micro", ProjectID: "platform", Shared: true, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	if err := store.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	source := domain.ScheduleJob{ID: "published-micro-source", Name: "Source", ProjectID: "platform", SkipDispatch: true, AssistantPrompt: "inspect", SandboxProfileID: micro.ID}
	if err := store.PutScheduleJob(source); err != nil {
		t.Fatal(err)
	}
	version, err := store.PublishSharedSchedule(source.ID, source.ProjectID, domain.SharedScheduleVersion{Name: "Published", Prompt: "inspect"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	source.SandboxProfileID = ""
	if err := store.PutScheduleJob(source); err != nil {
		t.Fatal(err)
	}
	api := New(store, engine.New(store, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces"))), tracker.NewService(), "", "")
	subscribed := requestJSON[domain.ScheduleJob](t, api, http.MethodPost, "/api/schedule-jobs", map[string]any{
		"id": "published-micro-subscription", "projectId": "platform", "skipDispatch": true,
		"sharedTaskId": version.ID, "sharedTaskVersion": version.Version,
	}, http.StatusOK)
	if subscribed.SandboxProfileID != micro.ID {
		t.Fatalf("subscription did not keep published sandbox: %+v", subscribed)
	}
}

func TestScheduledAIConversationCarriesMicrosandboxSelection(t *testing.T) {
	h, user := workbenchFixture(t)
	micro := domain.SandboxProfile{ID: "scheduled-ai-micro", Name: "Scheduled AI Micro", ProjectID: "workbench", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}}
	if err := h.repo.PutSandbox(micro); err != nil {
		t.Fatal(err)
	}
	h.generate = func(context.Context, string, domain.User) (string, error) { return "done", nil }
	_, sessionID, err := h.runScheduleJobPrompt(domain.ScheduleJob{
		ID: "scheduled-ai-micro-job", Name: "Micro", ProjectID: "workbench", OwnerUserID: user.ID,
		AssistantPrompt: "inspect", SandboxProfileID: micro.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	session, ok := h.repo.AssistantSession(user.ID, sessionID)
	if !ok || session.SandboxProfileID != micro.ID {
		t.Fatalf("scheduled conversation selection = %+v, ok=%v", session, ok)
	}
}
