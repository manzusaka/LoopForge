package repo

import (
	"reflect"
	"testing"

	"agentflow/internal/domain"
)

func TestPutSandboxMicrosandboxRoundTripAndRejectedUpdateIsAtomic(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	original := domain.SandboxProfile{
		ID: "project-micro", Name: "Project Microsandbox", Description: "KVM", Toolchain: "go",
		ProjectID: "project-a", Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile:  &domain.SandboxDockerfile{Content: "FROM golang:1.25", Files: map[string]string{"src/main.go": "package main"}},
		Environment: map[string]string{"GOFLAGS": "-mod=readonly"}, ReadOnlyRootFS: true,
		NetworkDisabled: true, CPUMillicores: 2000, MemoryMiB: 4096, StorageMiB: 8192,
	}
	if err := s.PutSandbox(original); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Sandbox(original.ID); !ok || !reflect.DeepEqual(got, original) {
		t.Fatalf("round trip = %+v, ok=%v; want %+v", got, ok, original)
	}
	if got, err := s.ConversationSandbox(original.ProjectID, original.ID); err != nil || got.ID != original.ID {
		t.Fatalf("explicit Microsandbox selection = %+v, %v", got, err)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*domain.SandboxProfile)
	}{
		{name: "privileged", mutate: func(p *domain.SandboxProfile) { p.Privileged = true }},
		{name: "blank dockerfile", mutate: func(p *domain.SandboxProfile) { p.Dockerfile.Content = " \n" }},
		{name: "context escape", mutate: func(p *domain.SandboxProfile) { p.Dockerfile.Files = map[string]string{"../escape": "x"} }},
		{name: "negative resource", mutate: func(p *domain.SandboxProfile) { p.MemoryMiB = -1 }},
		{name: "invalid environment", mutate: func(p *domain.SandboxProfile) { p.Environment = map[string]string{"BAD=NAME": "x"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := original
			candidate.Dockerfile = &domain.SandboxDockerfile{Content: original.Dockerfile.Content, Files: map[string]string{"src/main.go": "package main"}}
			tc.mutate(&candidate)
			if err := s.PutSandbox(candidate); err == nil {
				t.Fatal("invalid update was accepted")
			}
			if got, ok := s.Sandbox(original.ID); !ok || !reflect.DeepEqual(got, original) {
				t.Fatalf("rejected update changed asset: %+v", got)
			}
		})
	}
}
