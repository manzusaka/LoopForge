package repo

import (
	"errors"
	"strings"
	"testing"

	"agentflow/internal/apperr"
	"agentflow/internal/domain"

	"gorm.io/gorm"
)

func seedShareTestLoop(t *testing.T, s *Store, sandboxID string, shared bool) (domain.SandboxProfile, domain.WorkflowDefinition) {
	t.Helper()
	profile := domain.SandboxProfile{
		ID: sandboxID, Name: "Sandbox " + sandboxID, ProjectID: "p-share", Driver: domain.SandboxDriverDocker,
		Shared:     shared,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	}
	if err := s.PutSandbox(profile); err != nil {
		t.Fatalf("PutSandbox: %v", err)
	}
	v := domain.WorkflowDefinition{
		ID: "wf-" + sandboxID, Name: "Original name", ProjectID: "p-share",
		SandboxProfileID: sandboxID, Shared: shared, Version: 1, Status: "draft",
	}
	if err := s.PutWorkflow(v); err != nil {
		t.Fatalf("PutWorkflow: %v", err)
	}
	stored, ok := s.Workflow(v.ID)
	if !ok {
		t.Fatal("workflow missing after seed")
	}
	storedSandbox, ok := s.Sandbox(sandboxID)
	if !ok {
		t.Fatal("sandbox missing after seed")
	}
	return storedSandbox, stored
}

func TestPutWorkflowWithSharedSandboxCommitsSandboxAndLoop(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.PutProject(domain.Project{ID: "p-share", Name: "Share project"}); err != nil {
		t.Fatal(err)
	}
	_, before := seedShareTestLoop(t, s, "sb-private", false)
	v := before
	v.Name = "Shared via sandbox confirm"
	v.Shared = true

	recheckCalls := 0
	err = s.PutWorkflowWithSharedSandbox(v, "sb-private", func(_ *gorm.DB, p domain.SandboxProfile) error {
		recheckCalls++
		if p.ID != "sb-private" || p.Shared {
			t.Fatalf("recheck got unexpected profile: %+v", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("PutWorkflowWithSharedSandbox: %v", err)
	}
	if recheckCalls != 1 {
		t.Fatalf("recheck calls = %d, want 1", recheckCalls)
	}
	box, _ := s.Sandbox("sb-private")
	if !box.Shared {
		t.Fatal("sandbox must be shared after commit")
	}
	stored, ok := s.Workflow(before.ID)
	if !ok || !stored.Shared || stored.Name != "Shared via sandbox confirm" || stored.SandboxProfileID != "sb-private" {
		t.Fatalf("stored workflow mismatch: %+v ok=%v", stored, ok)
	}
	if stored.Revision != before.Revision+1 {
		t.Fatalf("revision = %d, want %d", stored.Revision, before.Revision+1)
	}
}

func TestPutWorkflowWithSharedSandboxAlreadySharedSkipsSandboxWrite(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.PutProject(domain.Project{ID: "p-share", Name: "Share project"}); err != nil {
		t.Fatal(err)
	}
	_, before := seedShareTestLoop(t, s, "sb-shared", true)
	v := before
	v.Name = "Already shared update"

	err = s.PutWorkflowWithSharedSandbox(v, "sb-shared", func(*gorm.DB, domain.SandboxProfile) error {
		return errors.New("recheck must not run when sandbox is already shared")
	})
	if err != nil {
		t.Fatalf("PutWorkflowWithSharedSandbox: %v", err)
	}
	box, _ := s.Sandbox("sb-shared")
	if !box.Shared {
		t.Fatal("sandbox must stay shared")
	}
	stored, _ := s.Workflow(before.ID)
	if stored.Name != "Already shared update" {
		t.Fatalf("workflow name = %q", stored.Name)
	}
}

func TestPutWorkflowWithSharedSandboxRecheckFailureRollsBack(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.PutProject(domain.Project{ID: "p-share", Name: "Share project"}); err != nil {
		t.Fatal(err)
	}
	_, before := seedShareTestLoop(t, s, "sb-recheck", false)
	v := before
	v.Name = "Should never land"
	v.Shared = true
	wantErr := apperr.New(apperr.Forbidden, "你没有该沙箱的共享权限，请联系沙箱维护者或选择其他已共享沙箱。").With("code", "sandbox-share-forbidden")

	err = s.PutWorkflowWithSharedSandbox(v, "sb-recheck", func(*gorm.DB, domain.SandboxProfile) error { return wantErr })
	if err == nil {
		t.Fatal("expected recheck error")
	}
	ae, ok := apperr.As(err)
	if !ok || ae.Kind != apperr.Forbidden || ae.Fields["code"] != "sandbox-share-forbidden" {
		t.Fatalf("expected 403 apperr with code, got %v", err)
	}
	box, _ := s.Sandbox("sb-recheck")
	if box.Shared {
		t.Fatal("sandbox must stay private after recheck failure")
	}
	stored, _ := s.Workflow(before.ID)
	if stored.Shared || stored.Name != "Original name" || stored.Revision != before.Revision {
		t.Fatalf("workflow must stay unchanged after recheck failure: %+v", stored)
	}
}

func TestPutWorkflowWithSharedSandboxWriteFailuresRollbackBoth(t *testing.T) {
	for _, failTable := range []string{"sandboxes", "workflows"} {
		t.Run(failTable, func(t *testing.T) {
			s, err := OpenTest()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			if err := s.PutProject(domain.Project{ID: "p-share", Name: "Share project"}); err != nil {
				t.Fatal(err)
			}
			_, before := seedShareTestLoop(t, s, "sb-"+failTable, false)
			v := before
			v.Name = "Attempted rename"
			v.Shared = true

			cbName := "test_fail_" + failTable
			if err := s.DB.Callback().Create().Before("gorm:create").Register(cbName, func(tx *gorm.DB) {
				if tx.Statement.Table == failTable {
					tx.Error = errors.New("injected write failure on " + failTable)
				}
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.DB.Callback().Create().Remove(cbName) })

			err = s.PutWorkflowWithSharedSandbox(v, "sb-"+failTable, nil)
			if err == nil || !strings.Contains(err.Error(), "injected write failure on "+failTable) {
				t.Fatalf("expected injected write failure, got %v", err)
			}
			box, _ := s.Sandbox("sb-" + failTable)
			if box.Shared {
				t.Fatalf("sandbox must remain private when %s write fails", failTable)
			}
			stored, _ := s.Workflow(before.ID)
			if stored.Shared || stored.Name != "Original name" || stored.Revision != before.Revision {
				t.Fatalf("workflow changed when %s write failed: %+v", failTable, stored)
			}
		})
	}
}

func TestPutWorkflowWithSharedSandboxRevisionConflictRollsBackSandbox(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.PutProject(domain.Project{ID: "p-share", Name: "Share project"}); err != nil {
		t.Fatal(err)
	}
	_, before := seedShareTestLoop(t, s, "sb-rev", false)
	v := before
	v.Name = "Stale revision edit"
	v.Shared = true
	v.Revision = before.Revision + 5

	err = s.PutWorkflowWithSharedSandbox(v, "sb-rev", nil)
	if err == nil || !strings.Contains(err.Error(), "revision conflict") {
		t.Fatalf("expected revision conflict after sandbox write, got %v", err)
	}
	box, _ := s.Sandbox("sb-rev")
	if box.Shared {
		t.Fatal("sandbox sharing must roll back when putWorkflow fails on revision conflict")
	}
	stored, _ := s.Workflow(before.ID)
	if stored.Shared || stored.Name != "Original name" || stored.Revision != before.Revision {
		t.Fatalf("workflow changed on conflict: %+v", stored)
	}
}

func TestPutWorkflowWithSharedSandboxMissingSandboxFails(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.PutProject(domain.Project{ID: "p-share", Name: "Share project"}); err != nil {
		t.Fatal(err)
	}
	_, before := seedShareTestLoop(t, s, "sb-keep", false)
	v := before
	v.Shared = true
	err = s.PutWorkflowWithSharedSandbox(v, "sb-does-not-exist", nil)
	if err == nil {
		t.Fatal("expected error for missing sandbox")
	}
	stored, _ := s.Workflow(before.ID)
	if stored.Shared {
		t.Fatal("workflow must not become shared when sandbox is missing")
	}
}
