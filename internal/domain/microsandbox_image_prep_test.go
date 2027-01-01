package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMicrosandboxImageProgressToolAndWorkspaceOperation(t *testing.T) {
	plain, err := json.Marshal(WorkspaceImageBuildProgress{ID: "b1", Step: "构建"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), `"tool"`) {
		t.Fatalf("Docker build progress must omit empty tool: %s", plain)
	}
	msb, err := json.Marshal(WorkspaceImageBuildProgress{ID: "b2", Step: "导入 Microsandbox 镜像", Tool: "workspace_image_prepare"})
	if err != nil {
		t.Fatal(err)
	}
	var decoded WorkspaceImageBuildProgress
	if err := json.Unmarshal(msb, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Tool != "workspace_image_prepare" {
		t.Fatalf("decoded Tool = %q", decoded.Tool)
	}

	if RunnerWorkspaceOperationPrepareImage != "prepare_image" {
		t.Fatalf("PrepareImage op = %q", RunnerWorkspaceOperationPrepareImage)
	}
	if WorkspaceErrorImagePrepare != "workspace_image_prepare" {
		t.Fatalf("WorkspaceErrorImagePrepare = %q", WorkspaceErrorImagePrepare)
	}
	if !IsCancelableRunnerWorkspaceOperation(RunnerWorkspaceOperationPrepareImage) {
		t.Fatal("prepare_image must be a cancelable workspace operation")
	}
	req := RunnerWorkspaceRequest{Operation: RunnerWorkspaceOperationPrepareImage}
	if !req.CancelWithCaller() {
		t.Fatal("prepare_image must follow caller cancellation")
	}
}

func TestSupportsMicrosandboxImagePrep(t *testing.T) {
	cases := []struct {
		name string
		r    Runner
		want bool
	}{
		{"0.14.0 linux amd64", Runner{OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0"}, false},
		{"0.15.0 linux amd64", Runner{OS: "linux", Arch: "amd64", RunnerVersion: "0.15.0"}, true},
		{"v0.15.0 linux arm64", Runner{OS: "linux", Arch: "arm64", RunnerVersion: "v0.15.0"}, true},
		{"0.15.0 darwin arm64", Runner{OS: "darwin", Arch: "arm64", RunnerVersion: "0.15.0"}, true},
		{"0.15.0 windows amd64", Runner{OS: "windows", Arch: "amd64", RunnerVersion: "0.15.0"}, false},
		{"0.15.0 darwin amd64", Runner{OS: "darwin", Arch: "amd64", RunnerVersion: "0.15.0"}, false},
		{"unknown version", Runner{OS: "linux", Arch: "amd64", RunnerVersion: "latest"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.r.SupportsMicrosandboxImagePrep(); got != tc.want {
				t.Fatalf("SupportsMicrosandboxImagePrep() = %v, want %v", got, tc.want)
			}
			if tc.r.RunnerVersion == "0.14.0" && !tc.r.SupportMicrosandbox() {
				t.Fatal("FR-005/FR-006 SupportMicrosandbox must remain unchanged for 0.14.0")
			}
		})
	}
	if RunnerVersionMicrosandbox != "0.14.0" || RunnerVersionMicrosandboxImagePrep != "0.15.0" {
		t.Fatalf("unexpected versions: %s / %s", RunnerVersionMicrosandbox, RunnerVersionMicrosandboxImagePrep)
	}
}
