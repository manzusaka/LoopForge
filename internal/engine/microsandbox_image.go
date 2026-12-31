package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

// msbRunEventQueue serializes run event/observation writes off the caller or WS
// reader goroutine (progress callbacks must never block the runner control
// socket), and drains fully before the preparation helper returns.
type msbRunEventQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	items  []func()
	closed bool
	done   chan struct{}
}

func newMSBRunEventQueue() *msbRunEventQueue {
	q := &msbRunEventQueue{done: make(chan struct{})}
	q.cond = sync.NewCond(&q.mu)
	go q.run()
	return q
}

func (q *msbRunEventQueue) run() {
	defer close(q.done)
	for {
		q.mu.Lock()
		for len(q.items) == 0 && !q.closed {
			q.cond.Wait()
		}
		if len(q.items) == 0 && q.closed {
			q.mu.Unlock()
			return
		}
		fn := q.items[0]
		q.items[0] = nil
		q.items = q.items[1:]
		q.mu.Unlock()
		fn()
	}
}

func (q *msbRunEventQueue) push(fn func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.items = append(q.items, fn)
	q.cond.Signal()
}

func (q *msbRunEventQueue) closeAndDrain() {
	q.mu.Lock()
	q.closed = true
	q.cond.Broadcast()
	q.mu.Unlock()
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

// bridgeMSBImageProgress converts Runner/control progress callbacks into
// e.observe telemetry and workspace.msb_* run events (AC-15). It never emits
// simulated percentages or numbers, and reuse hits report only reuse.
func (e *Engine) bridgeMSBImageProgress(ctx context.Context, runID, nodeID string) (context.Context, *msbStageState, *msbRunEventQueue) {
	st := &msbStageState{}
	q := newMSBRunEventQueue()
	obs := func(u domain.WorkspaceImageBuildProgress) {
		if u.Tool != "workspace_image_prepare" {
			return
		}
		st.mu.Lock()
		switch {
		case strings.HasPrefix(u.Step, "复用") && !st.reuseEmitted:
			st.reuseEmitted = true
			q.push(func() {
				e.AppendRunEvent(runID, "workspace.msb_image.reused", "复用 Microsandbox 镜像")
				e.observe(runID, nodeID, domain.TelemetryEvent{Category: "sandbox", Name: "sandbox.image.ready", Phase: "finish", Message: "已复用本机 Microsandbox 镜像"})
			})
		case !u.Done && u.Step == "本地构建镜像" && !st.sawBuild && !st.reuseEmitted:
			st.sawBuild = true
			st.stage = "msb_build"
			q.push(func() {
				e.AppendRunEvent(runID, "workspace.msb_build.started", "本地构建镜像")
				e.observe(runID, nodeID, domain.TelemetryEvent{Category: "sandbox", Name: "sandbox.image.building", Phase: "start", Message: "本地构建镜像"})
			})
		case !u.Done && u.Step == "导入 Microsandbox 镜像" && !st.sawImport && !st.reuseEmitted:
			if st.sawBuild && !st.buildDone {
				st.buildDone = true
				q.push(func() {
					e.AppendRunEvent(runID, "workspace.msb_build.completed", "本地构建镜像完成")
				})
			}
			st.sawImport = true
			st.stage = "msb_import"
			q.push(func() {
				e.AppendRunEvent(runID, "workspace.msb_import.started", "导入 Microsandbox 镜像")
				e.observe(runID, nodeID, domain.TelemetryEvent{Category: "sandbox", Name: "sandbox.image.importing", Phase: "start", Message: "导入 Microsandbox 镜像"})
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

func (st *msbStageState) failureStage() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.stage == "msb_build" && !st.sawImport {
		return "msb_build"
	}
	return "msb_import"
}

func (e *Engine) emitMSBFailureEvents(runID, nodeID, stageKey, msg string) {
	e.AppendRunEvent(runID, "workspace."+stageKey+".failed", msg)
	level := "error"
	name := "sandbox.image.importing"
	if stageKey == "msb_build" {
		name = "sandbox.image.building"
	}
	e.observe(runID, nodeID, domain.TelemetryEvent{Category: "sandbox", Name: name, Phase: "finish", Level: level, Message: msg})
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
		msg := err.Error()
		e.emitMSBFailureEvents(runID, "", st.failureStage(), msg)
		return errors.New(msg)
	}
	if ctx.Err() != nil {
		return context.Canceled
	}
	return nil
}

// ensureMicrosandboxImageBeforeEnvironment prepares a Microsandbox target on
// the remote execution machine via the cancelable prepare_image workspace RPC.
// Local runs and non-Microsandbox drivers are no-ops here (local env acquisition
// handles local preparation on cache miss). Must only be called at environment
// creation boundaries, after admission/slot allocation, never in selection,
// preflight or queue waiting.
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
		e.emitMSBFailureEvents(run.ID, nodeID, st.failureStage(), msg)
		return errors.New(msg)
	}
	if rpcErr != nil {
		msg = rpcErr.Error()
		e.emitMSBFailureEvents(run.ID, nodeID, st.failureStage(), msg)
		return errors.New(msg)
	}
	return nil
}
