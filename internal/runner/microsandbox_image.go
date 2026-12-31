package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

func (d *Daemon) msbImagePreparer() *runtime.MicrosandboxImagePreparer {
	d.msbImageMu.Lock()
	defer d.msbImageMu.Unlock()
	if d.msbImagePrep == nil {
		d.msbImagePrep = runtime.NewMicrosandboxImagePreparer(d.cfg.DefaultWorkspaceRoot)
	}
	return d.msbImagePrep
}

func (d *Daemon) prepareMicrosandboxImageForSpec(ctx context.Context, spec *domain.RunnerSandboxSpec, taskControl <-chan string) (runtime.ImagePrepareResult, error) {
	if spec == nil || domain.SandboxDriverKey(spec.Profile.Driver) != domain.SandboxDriverMicrosandbox {
		return runtime.ImagePrepareResult{}, fmt.Errorf("prepare_image requires a frozen microsandbox sandbox spec")
	}
	recipe := runtime.MicrosandboxRecipeFromSpec(spec)
	if strings.TrimSpace(recipe.Content) == "" {
		return runtime.ImagePrepareResult{}, fmt.Errorf("Microsandbox 沙箱快照缺少 Dockerfile")
	}
	req := runtime.ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: recipe, TaskControl: taskControl}
	if d.prepareMicrosandboxImageFn != nil {
		return d.prepareMicrosandboxImageFn(ctx, req)
	}
	return d.msbImagePreparer().Prepare(ctx, req)
}

// handlePrepareImageWorkspace runs pure target image preparation without
// workspace checkout, preparation scripts, requestGate fencing or workspace
// existence requirements.
func (d *Daemon) handlePrepareImageWorkspace(ctx context.Context, request domain.RunnerWorkspaceRequest) domain.RunnerWorkspaceResponse {
	if request.Sandbox == nil {
		return domain.RunnerWorkspaceResponse{Status: http.StatusBadRequest, Error: "frozen sandbox spec is required for prepare_image"}
	}
	res, err := d.prepareMicrosandboxImageForSpec(ctx, request.Sandbox, nil)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return domain.RunnerWorkspaceResponse{Status: http.StatusConflict, Error: context.Canceled.Error(), Code: domain.WorkspaceErrorCheckoutCanceled}
		}
		resp := domain.RunnerWorkspaceResponse{Status: http.StatusConflict, Error: err.Error(), Code: domain.WorkspaceErrorImagePrepare}
		var imgErr *runtime.MicrosandboxImageError
		if errors.As(err, &imgErr) {
			resp.Payload, _ = json.Marshal(map[string]string{"stage": imgErr.Stage})
		}
		return resp
	}
	return runnerWorkspacePayload(res)
}

func sandboxAcquireErrorResult(ctx context.Context, err error) execResult {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return execResult{status: domain.RunnerTaskCanceled, errMsg: "runner stopped"}
	}
	var imgErr *runtime.MicrosandboxImageError
	if errors.As(err, &imgErr) {
		return execResult{status: domain.RunnerTaskFailed, errMsg: imgErr.Error(), omitExitCode: true}
	}
	return execResult{status: domain.RunnerTaskFailed, errMsg: fmt.Sprintf("create runner sandbox: %v", err)}
}
