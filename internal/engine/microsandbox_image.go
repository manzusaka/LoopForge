package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

// msbRunEventQueue serializes run event/observation writes off the caller or WS
// reader goroutine (progress callbacks must never block the runner control
// socket), and drains fully before the preparation helper returns. enqueue is
// O(1) non-blocking via a capacity-1 wake channel.
type msbRunEventQueue struct {
	mu     sync.Mutex
	wake   chan struct{}
	items  []func()
	closed bool
	done   chan struct{}
}

func newMSBRunEventQueue() *msbRunEventQueue {
	q := &msbRunEventQueue{wake: make(chan struct{}, 1), done: make(chan struct{})}
	go q.run()
	return q
}

func (q *msbRunEventQueue) run() {
	defer close(q.done)
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			fn := q.items[0]
			q.items[0] = nil
			q.items = q.items[1:]
			q.mu.Unlock()
			fn()
			continue
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return
		}
		<-q.wake
	}
}

func (q *msbRunEventQueue) push(fn func()) {
	q.mu.Lock()
	if !q.closed {
		q.items = append(q.items, fn)
	}
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *msbRunEventQueue) closeAndDrain() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	<-q.done
}

type msbStageState struct {
	mu           sync.Mutex
	stage        string // "msb_build" or "msb_import"
	sawBuild     bool
	buildDone    bool
	sawImport    bool
	importDone   bool
	reuseEmitted bool
}

func (st *msbStageState) failureStage() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.stage == "msb_build" && !st.sawImport {
		return "msb_build"
	}
	return "msb_import"
}

// incompleteStage returns the image stage that started progress but has not yet
// completed, or "" when all observed image stages completed (or none started).
func (st *msbStageState) incompleteStage() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.sawBuild && !st.buildDone {
		return "msb_build"
	}
	if st.sawImport && !st.importDone {
		return "msb_import"
	}
	return ""
}

// bridgeMSBImageProgress converts Microsandbox progress callbacks into
// e.observe telemetry and workspace.msb_* run events (AC-15) while forwarding
// every progress update to any pre-existing observer on ctx (e.g. the
// assistant's session.Notify bridge) so chat UI shows real stages or reuse.
func (e *Engine) bridgeMSBImageProgress(ctx context.Context, runID, nodeID string) (context.Context, *msbStageState, *msbRunEventQueue) {
	prevObs := runtime.DockerBuildProgressObserver(ctx)
	st := &msbStageState{}
	q := newMSBRunEventQueue()
	obs := func(u domain.WorkspaceImageBuildProgress) {
		if prevObs != nil {
			prevObs(u)
		}
		if u.Tool != runtime.MSBProgressTool {
			return
		}
		st.mu.Lock()
		switch {
		case strings.HasPrefix(u.Step, "复用") && !st.reuseEmitted:
			st.reuseEmitted = true
			q.push(func() {
				e.AppendRunEvent(runID, "workspace.msb_image.reused", runtime.MSBStepReuse)
				e.observe(runID, nodeID, domain.TelemetryEvent{Category: "sandbox", Name: "sandbox.image.ready", Phase: "finish", Message: "已复用本机 Microsandbox 镜像"})
			})
		case !u.Done && u.Step == runtime.MSBStepBuild && !st.sawBuild && !st.reuseEmitted:
			st.sawBuild = true
			st.stage = "msb_build"
			q.push(func() {
				e.AppendRunEvent(runID, "workspace.msb_build.started", runtime.MSBStepBuild)
				e.observe(runID, nodeID, domain.TelemetryEvent{Category: "sandbox", Name: "sandbox.image.building", Phase: "start", Message: runtime.MSBStepBuild})
			})
		case !u.Done && u.Step == runtime.MSBStepImport && !st.sawImport && !st.reuseEmitted:
			if st.sawBuild && !st.buildDone {
				st.buildDone = true
				q.push(func() {
					e.AppendRunEvent(runID, "workspace.msb_build.completed", "本地构建镜像完成")
				})
			}
			st.sawImport = true
			st.stage = "msb_import"
			q.push(func() {
				e.AppendRunEvent(runID, "workspace.msb_import.started", runtime.MSBStepImport)
				e.observe(runID, nodeID, domain.TelemetryEvent{Category: "sandbox", Name: "sandbox.image.importing", Phase: "start", Message: runtime.MSBStepImport})
			})
		case u.Done && !u.Failed && !st.reuseEmitted:
			if st.sawImport && !st.importDone {
				st.importDone = true
				q.push(func() {
					e.AppendRunEvent(runID, "workspace.msb_import.completed", "导入 Microsandbox 镜像完成")
					e.observe(runID, nodeID, domain.TelemetryEvent{Category: "sandbox", Name: "sandbox.image.ready", Phase: "finish", Message: "Microsandbox 镜像已就绪"})
				})
			} else if st.sawBuild && !st.buildDone {
				st.buildDone = true
				q.push(func() {
					e.AppendRunEvent(runID, "workspace.msb_build.completed", "本地构建镜像完成")
				})
			}
		}
		st.mu.Unlock()
	}
	return runtime.WithDockerBuildProgress(ctx, obs), st, q
}

func msbStageKeyForError(err error, fallback string) string {
	var imgErr *runtime.MicrosandboxImageError
	if errors.As(err, &imgErr) {
		if imgErr.Stage == "build" {
			return "msb_build"
		}
		return "msb_import"
	}
	return fallback
}

func msbStageKeyFromPayload(payload json.RawMessage, fallback string) string {
	if len(payload) == 0 {
		return fallback
	}
	var meta struct {
		Stage string `json:"stage"`
	}
	if json.Unmarshal(payload, &meta) == nil && meta.Stage != "" {
		if meta.Stage == "build" {
			return "msb_build"
		}
		return "msb_import"
	}
	return fallback
}

func (e *Engine) emitMSBFailureEvents(runID, nodeID, stageKey, msg string) {
	e.AppendRunEvent(runID, "workspace."+stageKey+".failed", msg)
	name := "sandbox.image.importing"
	if stageKey == "msb_build" {
		name = "sandbox.image.building"
	}
	e.observe(runID, nodeID, domain.TelemetryEvent{Category: "sandbox", Name: name, Phase: "finish", Level: "error", Message: msg})
}

func localMSBRecipe(profile domain.SandboxProfile, resources runtime.SandboxResources) domain.DockerfileDefinition {
	if strings.TrimSpace(resources.Dockerfile.Content) != "" {
		d := resources.Dockerfile
		d.Files = domain.CloneStringMap(d.Files)
		return d
	}
	return runtime.MicrosandboxRecipeFromSpec(&domain.RunnerSandboxSpec{Profile: profile})
}

// prepareLocalMicrosandboxImage prepares the Microsandbox target on this host
// before AcquireRunIn, with stage progress bridged to run events/telemetry.
func (e *Engine) prepareLocalMicrosandboxImage(ctx context.Context, runID string, recipe domain.DockerfileDefinition) error {
	progressCtx, st, q := e.bridgeMSBImageProgress(ctx, runID, "")
	_, err := e.sandboxes.PrepareMicrosandboxImage(progressCtx, recipe)
	q.closeAndDrain()
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return context.Canceled
		}
		e.emitMSBFailureEvents(runID, "", msbStageKeyForError(err, st.failureStage()), err.Error())
		return err
	}
	if ctx.Err() != nil {
		return context.Canceled
	}
	return nil
}

// requestWorkspacePrepareRPC runs the Runner workspace Prepare RPC with
// Microsandbox progress bridging (so progress comes from Runner's actual
// sandbox-creation branch after it checks reusable running sandboxes).
// Structured image-prepare errors emit their payload stage; other errors only
// emit a failure event while an observed image stage is still incomplete.
func (e *Engine) requestWorkspacePrepareRPC(ctx context.Context, run domain.Run, request domain.RunnerWorkspaceRequest) (domain.RunnerWorkspaceResponse, error) {
	isMSB := request.Sandbox != nil && domain.SandboxDriverKey(request.Sandbox.Profile.Driver) == domain.SandboxDriverMicrosandbox
	if !isMSB {
		return e.requestWorkspaceCheckpoint(ctx, run, request)
	}
	progressCtx, st, q := e.bridgeMSBImageProgress(ctx, run.ID, "")
	response, err := e.requestWorkspaceCheckpoint(progressCtx, run, request)
	q.closeAndDrain()

	canceled := ctx.Err() != nil || errors.Is(err, context.Canceled)
	msg := strings.TrimSpace(response.Error)
	if msg == "" && err != nil {
		msg = err.Error()
	}
	if canceled || msg == "" {
		return response, err
	}
	if response.Code == domain.WorkspaceErrorImagePrepare {
		// Use stage carried in structured error payload if present, else stage from progress.
		stageKey := msbStageKeyFromPayload(response.Payload, st.failureStage())
		e.emitMSBFailureEvents(run.ID, "", stageKey, msg)
		return response, err
	}
	// Non-structured failure after all image stages completed belongs to later
	// workspace steps (e.g. repository checkout or preparation script), not to
	// Microsandbox import; only attribute while an image stage is incomplete (AC-16).
	if stageKey := st.incompleteStage(); stageKey != "" {
		e.emitMSBFailureEvents(run.ID, "", stageKey, msg)
	}
	return response, err
}

// ensureMicrosandboxImageBeforeEnvironment prepares a Microsandbox target on
// the remote execution machine via the cancelable prepare_image workspace RPC.
// Unlike Prepare RPC, prepare_image verifies the local target cache directly
// without checking for reusable running sandboxes (cache hit skips build/import
// and only emits reuse progress). Local runs and non-Microsandbox drivers are
// no-ops here (local env acquisition handles local preparation on cache miss).
// Must only be called at environment creation boundaries, after admission/slot
// allocation, never in selection, preflight or queue waiting.
func (e *Engine) ensureMicrosandboxImageBeforeEnvironment(ctx context.Context, run domain.Run, nodeID string) error {
	profile, _, err := e.workspaceSandboxProfile(run)
	if err != nil {
		return err
	}
	if domain.SandboxDriverKey(profile.Driver) != domain.SandboxDriverMicrosandbox {
		return nil
	}
	runnerID := e.defaultExecutionRunner(run)
	if runnerID == "" {
		return nil
	}
	if runner, ok := e.repo.Runner(runnerID); ok && !runner.SupportsMicrosandboxImagePrep() {
		return fmt.Errorf("执行机器 Runner 需升级至 %s 才能准备 Microsandbox 镜像", domain.RunnerVersionMicrosandboxImagePrep)
	}
	request, err := e.preparedWorkspaceRequest(run, domain.RunnerWorkspaceRequest{RunID: run.ID, Operation: domain.RunnerWorkspaceOperationPrepareImage})
	if err != nil {
		return err
	}
	if request.Sandbox == nil {
		return fmt.Errorf("Microsandbox 镜像准备缺少冻结沙箱配置")
	}
	recipe := runtime.MicrosandboxRecipeFromSpec(run.WorkflowSnapshot.SandboxSnapshot)
	if strings.TrimSpace(recipe.Content) == "" {
		recipe = localMSBRecipe(profile, sandboxResourcesFromSnapshot(run.WorkflowSnapshot.SandboxSnapshot))
	}
	recipe.Files = domain.CloneStringMap(recipe.Files)
	request.Sandbox.Dockerfile = &recipe
	request.RefreshCleanRepositories = false

	progressCtx, st, q := e.bridgeMSBImageProgress(ctx, run.ID, nodeID)
	response, rpcErr := e.requestWorkspaceCheckpoint(progressCtx, run, request)
	q.closeAndDrain()

	canceled := ctx.Err() != nil || errors.Is(rpcErr, context.Canceled)
	msg := strings.TrimSpace(response.Error)
	if msg == "" && rpcErr != nil {
		msg = rpcErr.Error()
	}
	if canceled {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return context.Canceled
	}
	if msg != "" {
		e.emitMSBFailureEvents(run.ID, nodeID, msbStageKeyFromPayload(response.Payload, st.failureStage()), msg)
		return errors.New(msg)
	}
	return nil
}
