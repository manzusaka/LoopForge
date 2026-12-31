package httpapi

import (
	"context"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

func TestWithAssistantDockerBuildProgressHonorsToolField(t *testing.T) {
	type captured struct {
		kind string
		ev   assistantStreamEvent
	}
	var got []captured
	s := &AgentToolSession{Notify: func(kind string, payload any) {
		ev, ok := payload.(assistantStreamEvent)
		if ok {
			got = append(got, captured{kind: kind, ev: ev})
		}
	}}
	ctx := withAssistantDockerBuildProgress(context.Background(), s)
	obs := runtime.DockerBuildProgressObserver(ctx)
	if obs == nil {
		t.Fatal("observer missing")
	}
	obs(domain.WorkspaceImageBuildProgress{ID: "a", Step: "本地构建镜像", Tool: "workspace_image_prepare"})
	obs(domain.WorkspaceImageBuildProgress{ID: "a", Step: "导入 Microsandbox 镜像", Tool: "workspace_image_prepare"})
	obs(domain.WorkspaceImageBuildProgress{ID: "a", Done: true, Tool: "workspace_image_prepare"})
	obs(domain.WorkspaceImageBuildProgress{ID: "b", Step: "准备基础镜像"}) // Docker build -> empty Tool

	if len(got) != 4 {
		t.Fatalf("expected 4 notifications, got %d: %+v", len(got), got)
	}
	if got[0].ev.Tool != "workspace_image_prepare" || got[0].ev.Detail != "本地构建镜像" {
		t.Fatalf("unexpected first msb event: %+v", got[0].ev)
	}
	if got[1].ev.Tool != "workspace_image_prepare" || got[1].ev.Detail != "导入 Microsandbox 镜像" {
		t.Fatalf("unexpected second msb event: %+v", got[1].ev)
	}
	if got[2].ev.Kind != "toolDone" {
		t.Fatalf("expected toolDone, got %+v", got[2].ev)
	}
	if got[3].ev.Tool != assistantDockerBuildTool {
		t.Fatalf("empty Tool must default to workspace_docker_build: %+v", got[3].ev)
	}
}

func TestWorkspacePreparationProblemsMSBStages(t *testing.T) {
	longReason := strings.Repeat("base image pull denied ", 15)
	imgErr := (&runtime.MicrosandboxImageError{Stage: "build", SubStage: "base_pull", Reason: longReason, ExitCode: 7, HasExitCode: true})
	// Use runtime error directly (length within template cap is verified in runtime tests).
	msg := imgErr.Error()
	importMsg := (&runtime.MicrosandboxImageError{Stage: "import", Reason: "msb load failed", ExitCode: 3, HasExitCode: true}).Error()

	run := domain.Run{
		ID: "r-msb-prob", Kind: domain.RunKindWorkspace,
		Events: []domain.RunEvent{
			{Type: "workspace.msb_build.started", Message: "本地构建镜像"},
			{Type: "workspace.msb_build.failed", Message: msg},
			{Type: "workspace.msb_import.failed", Message: importMsg},
		},
	}
	problems := workspacePreparationProblems(run, "", 300)
	if len(problems) != 2 {
		t.Fatalf("expected 2 stage failures, got %+v", problems)
	}
	byName := map[string]string{}
	for _, p := range problems {
		byName[p.NodeName] = p.Reason
	}
	if byName["本地构建镜像"] != msg || byName["导入 Microsandbox 镜像"] != importMsg {
		t.Fatalf("stage problem reasons mismatch: %+v", byName)
	}
	// Retry start/completed clears failed stage.
	run.Events = append(run.Events, domain.RunEvent{Type: "workspace.msb_build.started", Message: "本地构建镜像"})
	problems = workspacePreparationProblems(run, "", 300)
	if len(problems) != 1 || problems[0].NodeName != "导入 Microsandbox 镜像" {
		t.Fatalf("expected only msb_import failure after msb_build retry, got %+v", problems)
	}
}
