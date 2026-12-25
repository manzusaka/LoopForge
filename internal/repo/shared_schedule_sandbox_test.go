package repo

import (
	"errors"
	"testing"

	"agentflow/internal/domain"
)

func TestSharedSchedulePinsDirectSandboxReference(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, profile := range []domain.SandboxProfile{
		{ID: "shared-micro", Name: "Shared Micro", ProjectID: "source", Shared: true, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}},
		{ID: "private-micro", Name: "Private Micro", ProjectID: "source", Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine"}},
	} {
		if err := s.PutSandbox(profile); err != nil {
			t.Fatal(err)
		}
	}
	sharedJob := domain.ScheduleJob{ID: "shared-sandbox-job", Name: "Shared", ProjectID: "source", SkipDispatch: true, AssistantPrompt: "inspect", SandboxProfileID: "shared-micro"}
	if err := s.PutScheduleJob(sharedJob); err != nil {
		t.Fatal(err)
	}
	preview, err := s.PreviewSharedSchedulePublish(sharedJob.ID, sharedJob.ProjectID)
	if err != nil || !preview.CanPublish {
		t.Fatalf("shared sandbox preview = %+v, %v", preview, err)
	}
	version, err := s.PublishSharedSchedule(sharedJob.ID, sharedJob.ProjectID, domain.SharedScheduleVersion{Name: "Shared", Prompt: "inspect"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if version.SandboxProfileID != "shared-micro" || !version.HasAsset("sandbox", "shared-micro") || len(version.References) != 0 {
		t.Fatalf("published sandbox reference = %+v", version)
	}
	if err := s.ValidateSharedScheduleAssets(version); err != nil {
		t.Fatal(err)
	}

	privateJob := domain.ScheduleJob{ID: "private-sandbox-job", Name: "Private", ProjectID: "source", SkipDispatch: true, AssistantPrompt: "inspect", SandboxProfileID: "private-micro"}
	if err := s.PutScheduleJob(privateJob); err != nil {
		t.Fatal(err)
	}
	preview, err = s.PreviewSharedSchedulePublish(privateJob.ID, privateJob.ProjectID)
	if err != nil || preview.CanPublish || len(preview.Blockers) != 1 || preview.Blockers[0].Type != "sandbox" || preview.Blockers[0].ID != "private-micro" {
		t.Fatalf("private sandbox preview = %+v, %v", preview, err)
	}
	if _, err := s.PublishSharedSchedule(privateJob.ID, privateJob.ProjectID, domain.SharedScheduleVersion{Name: "Private", Prompt: "inspect"}, 0); !errors.Is(err, ErrSharedScheduleReferences) {
		t.Fatalf("private sandbox publish error = %v", err)
	}

	legacyJob := domain.ScheduleJob{ID: "legacy-sandbox-job", Name: "Legacy", ProjectID: "source", SkipDispatch: true, AssistantPrompt: "inspect"}
	if err := s.PutScheduleJob(legacyJob); err != nil {
		t.Fatal(err)
	}
	legacy, err := s.PublishSharedSchedule(legacyJob.ID, legacyJob.ProjectID, domain.SharedScheduleVersion{Name: "Legacy", Prompt: "inspect"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.SandboxProfileID != "" || legacy.HasAsset("sandbox", "shared-micro") {
		t.Fatalf("legacy schedule gained a sandbox override: %+v", legacy)
	}
}
