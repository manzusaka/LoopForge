package httpapi

import (
	"net/http"
	"path/filepath"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"
)

// TestWorkflowSaveRequiresExistingSandboxProfile 校验 LOOP 保存路径上的沙箱档案检查：
// 标识缺失与档案不存在都由 requireWorkflowSandbox 统一回 400，且文案保持不变。
func TestWorkflowSaveRequiresExistingSandboxProfile(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.PutProject(domain.Project{ID: "alpha", Key: "ALPHA", Name: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	h := New(s, engine.New(s, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces"))), tracker.NewService(), "", "")

	missingID := requestJSON[map[string]string](t, h, http.MethodPut, "/api/workflows", domain.WorkflowDefinition{
		ID: "alpha-flow", Name: "Alpha flow", ProjectID: "alpha",
	}, http.StatusBadRequest)
	if missingID["error"] != "workflow sandboxProfileId is required" {
		t.Fatalf("missing sandboxProfileId error = %q", missingID["error"])
	}

	unknownID := requestJSON[map[string]string](t, h, http.MethodPut, "/api/workflows", domain.WorkflowDefinition{
		ID: "alpha-flow", Name: "Alpha flow", ProjectID: "alpha", SandboxProfileID: "ghost-sandbox",
	}, http.StatusBadRequest)
	if unknownID["error"] != "sandbox profile not found" {
		t.Fatalf("unknown sandboxProfileId error = %q", unknownID["error"])
	}

	if _, exists := s.Workflow("alpha-flow"); exists {
		t.Fatal("rejected workflow must not be stored")
	}
}

func TestWorkflowSaveAuthorizesMicrosandboxReference(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, project := range []domain.Project{{ID: "alpha", Key: "ALPHA", Name: "Alpha"}, {ID: "other", Key: "OTHER", Name: "Other"}} {
		if err := s.PutProject(project); err != nil {
			t.Fatal(err)
		}
	}
	for _, profile := range []domain.SandboxProfile{
		{ID: "alpha-micro", Name: "Alpha Micro", ProjectID: "alpha", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}},
		{ID: "other-micro", Name: "Other Micro", ProjectID: "other", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}},
		{ID: "shared-micro", Name: "Shared Micro", ProjectID: "other", Shared: true, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}},
	} {
		if err := s.PutSandbox(profile); err != nil {
			t.Fatal(err)
		}
	}
	h := New(s, engine.New(s, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces"))), tracker.NewService(), "", "")
	for _, tc := range []struct {
		name, id, sandboxID string
		want                int
	}{
		{name: "project asset", id: "alpha-own-micro", sandboxID: "alpha-micro", want: http.StatusOK},
		{name: "shared asset", id: "alpha-shared-micro", sandboxID: "shared-micro", want: http.StatusOK},
		{name: "other project private asset", id: "alpha-private-micro", sandboxID: "other-micro", want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestJSON[map[string]any](t, h, http.MethodPut, "/api/workflows", domain.WorkflowDefinition{
				ID: tc.id, Name: tc.id, ProjectID: "alpha", SandboxProfileID: tc.sandboxID,
			}, tc.want)
			_, exists := s.Workflow(tc.id)
			if exists != (tc.want == http.StatusOK) {
				t.Fatalf("workflow stored=%v, want %v", exists, tc.want == http.StatusOK)
			}
		})
	}
}

func TestSandboxDeleteAndUnshareCheckWorkflowReferencesCaseInsensitively(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.PutProject(domain.Project{ID: "alpha", Key: "ALPHA", Name: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSandbox(domain.SandboxProfile{
		ID: "team-box", Name: "Team Box", ProjectID: "alpha", Shared: true, Driver: domain.SandboxDriverNative,
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate a workflow whose stored sandboxProfileId differs in casing from the
	// sandbox row id (possible under MySQL utf8mb4_unicode_ci).
	payload := `{"id":"alpha-case-wf","name":"Case Workflow","projectId":"alpha","shared":true,"version":1,"revision":1,"status":"published","sandboxProfileId":"TEAM-BOX","nodes":[],"edges":[]}`
	if err := s.DB.Table("workflows").Create(map[string]any{
		"id": "alpha-case-wf", "name": "Case Workflow", "version": 1, "revision": 1, "status": "published", "payload": payload,
	}).Error; err != nil {
		t.Fatal(err)
	}
	h := New(s, engine.New(s, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces"))), tracker.NewService(), "", "")

	// Unsharing the sandbox must be blocked even when the shared workflow differs in casing.
	requestJSON[map[string]string](t, h, http.MethodPut, "/api/sandboxes", domain.SandboxProfile{
		ID: "team-box", Name: "Team Box", ProjectID: "alpha", Shared: false, Driver: domain.SandboxDriverNative,
	}, http.StatusConflict)

	// Clear the shared flag directly so deletion reaches the workflow reference check.
	if err := s.DB.Table("workflows").Where("id = ?", "alpha-case-wf").
		Update("payload", `{"id":"alpha-case-wf","name":"Case Workflow","projectId":"alpha","shared":false,"version":1,"revision":1,"status":"published","sandboxProfileId":"TEAM-BOX","nodes":[],"edges":[]}`).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.PutSandbox(domain.SandboxProfile{
		ID: "team-box", Name: "Team Box", ProjectID: "alpha", Shared: false, Driver: domain.SandboxDriverNative,
	}); err != nil {
		t.Fatal(err)
	}
	requestJSON[map[string]string](t, h, http.MethodDelete, "/api/sandboxes?id=team-box", nil, http.StatusConflict)
	if _, ok := s.Sandbox("team-box"); !ok {
		t.Fatal("referenced sandbox was deleted despite case-differing workflow reference")
	}

	// Built-in generic-docker cannot be deleted regardless of casing.
	requestJSON[map[string]string](t, h, http.MethodDelete, "/api/sandboxes?id=GENERIC-DOCKER", nil, http.StatusConflict)
}
