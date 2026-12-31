package runner

import (
	"context"
	"encoding/json"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

func TestPrepareImageWorkspaceErrorPayloadCarriesStage(t *testing.T) {
	d := &Daemon{prepareMicrosandboxImageFn: func(context.Context, runtime.ImagePrepareRequest) (runtime.ImagePrepareResult, error) {
		return runtime.ImagePrepareResult{}, &runtime.MicrosandboxImageError{Stage: "build", SubStage: "instruction", Reason: "写入构建上下文失败"}
	}}
	resp := d.readRunnerWorkspace(context.Background(), domain.RunnerWorkspaceRequest{
		RunID: "r-stage", Operation: domain.RunnerWorkspaceOperationPrepareImage,
		Sandbox: &domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{Driver: "microsandbox"}, Dockerfile: &domain.DockerfileDefinition{Content: "FROM a\n"}},
	})
	if resp.Error == "" || resp.Code != domain.WorkspaceErrorImagePrepare {
		t.Fatalf("expected image prepare error response, got %+v", resp)
	}
	var meta map[string]string
	if err := json.Unmarshal(resp.Payload, &meta); err != nil || meta["stage"] != "build" {
		t.Fatalf("error payload must carry structured stage for engine run events, got payload=%s err=%v", resp.Payload, err)
	}
}
