package runtime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentflow/internal/domain"
)

const (
	msbTargetKeyDomain = "msb-image-v1"
	msbTargetTagPrefix = "agentflow-msb-img-"
	msbTmpTagPrefix    = "agentflow-msb-tmp-"
)

// TargetImageSpec is the immutable Microsandbox target identity on one machine.
type TargetImageSpec struct {
	TargetPlatform string
	RecipeHash     string // 32 lowercase hex chars
	Ref            string
}

// MicrosandboxTargetPlatform maps a host OS/arch to the Microsandbox Linux VM
// target platform (Q2/Q3): linux/amd64 -> linux/amd64; linux/arm64 and
// darwin/arm64 -> linux/arm64. Cross-arch emulation is never implied.
func MicrosandboxTargetPlatform(goos, goarch string) (string, error) {
	goos = strings.ToLower(strings.TrimSpace(goos))
	goarch = normalizeMicrosandboxArch(goarch)
	if !domain.MicrosandboxPlatformSupported(goos, goarch) {
		return "", fmt.Errorf("当前执行机器平台 %s/%s 不支持 Microsandbox 镜像", goos, goarch)
	}
	switch goos {
	case "linux":
		switch goarch {
		case "amd64":
			return "linux/amd64", nil
		case "arm64":
			return "linux/arm64", nil
		}
	case "darwin":
		return "linux/arm64", nil
	}
	return "", fmt.Errorf("当前执行机器平台 %s/%s 不支持 Microsandbox 镜像", goos, goarch)
}

func normalizeMicrosandboxArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}

// MicrosandboxTargetSpec computes the content-addressed target identity from
// the target platform, raw Dockerfile Content and all sorted context paths and
// contents with len:value framing (AC-09, AC-10). Asset metadata, env, quotas
// and file listing order do not participate.
func MicrosandboxTargetSpec(dockerfile domain.DockerfileDefinition, targetPlatform string) TargetImageSpec {
	targetPlatform = strings.TrimSpace(targetPlatform)
	h := sha256.New()
	writeFrame := func(s string) {
		_, _ = fmt.Fprintf(h, "%d:", len(s))
		_, _ = h.Write([]byte(s))
	}
	writeFrame(msbTargetKeyDomain)
	writeFrame(targetPlatform)
	writeFrame(dockerfile.Content)
	names := make([]string, 0, len(dockerfile.Files))
	for name := range dockerfile.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		writeFrame(name)
		writeFrame(dockerfile.Files[name])
	}
	sum := hex.EncodeToString(h.Sum(nil))[:32]
	return TargetImageSpec{
		TargetPlatform: targetPlatform,
		RecipeHash:     sum,
		Ref:            msbTargetTagPrefix + sum + ":latest",
	}
}

func newMicrosandboxRandomHex() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func newMicrosandboxTmpRef() string {
	return msbTmpTagPrefix + newMicrosandboxRandomHex() + ":latest"
}

// MicrosandboxRecipeFromSpec prefers the frozen spec.Dockerfile and falls back
// to legacy spec.Profile.Dockerfile.
func MicrosandboxRecipeFromSpec(spec *domain.RunnerSandboxSpec) domain.DockerfileDefinition {
	if spec == nil {
		return domain.DockerfileDefinition{}
	}
	if spec.Dockerfile != nil {
		d := *spec.Dockerfile
		d.Files = domain.CloneStringMap(d.Files)
		return d
	}
	if spec.Profile.Dockerfile != nil {
		return domain.DockerfileDefinition{
			ID: spec.Profile.ID, Name: spec.Profile.Name,
			Content: spec.Profile.Dockerfile.Content,
			Files:   domain.CloneStringMap(spec.Profile.Dockerfile.Files),
		}
	}
	return domain.DockerfileDefinition{}
}

// --- Microsandbox target image preparer: local cache truth, singleflight, cleanup ---

type msbImageIndexRecord struct {
	Version     int    `json:"version"`
	Key         string `json:"key"`
	Ref         string `json:"ref"`
	Platform    string `json:"platform"`
	ImageDigest string `json:"imageDigest,omitempty"`
	CreatedAt   string `json:"createdAt"`
	ManagedBy   string `json:"managedBy"`
}

type msbListener struct {
	prefix string
	report func(domain.WorkspaceImageBuildProgress)
	active bool // guarded by entry.emitMu
}

type msbInflight struct {
	spec       TargetImageSpec
	dockerfile domain.DockerfileDefinition
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}

	waiters      int
	cancelled    bool
	finished     bool
	listeners    map[uint64]*msbListener
	nextListener uint64
	lastStepID   string
	lastStep     string

	emitMu sync.Mutex
	result ImagePrepareResult
	err    error
}

// MicrosandboxImagePreparer coordinates local Microsandbox target image
// preparation per machine state root. Safe for concurrent use across
// conversation and LOOP requests.
type MicrosandboxImagePreparer struct {
	root     string
	stateDir string
	runner   imageCommandRunner
	goos     string
	goarch   string
	logf     func(string, ...any)

	mu       sync.Mutex
	inflight map[string]*msbInflight
}

func NewMicrosandboxImagePreparer(root string) *MicrosandboxImagePreparer {
	abs := root
	if a, err := filepath.Abs(root); err == nil {
		abs = a
	}
	return &MicrosandboxImagePreparer{
		root:     abs,
		stateDir: filepath.Join(abs, sandboxLockDir, "msb-images"),
		goos:     goruntime.GOOS,
		goarch:   goruntime.GOARCH,
	}
}

func (p *MicrosandboxImagePreparer) cmd() imageCommandRunner {
	if p.runner != nil {
		return p.runner
	}
	return realImageCommandRunner{}
}

func (p *MicrosandboxImagePreparer) logger() func(string, ...any) {
	if p.logf != nil {
		return p.logf
	}
	return log.Printf
}

func (p *MicrosandboxImagePreparer) verifier() *msbLocalVerifier {
	return &msbLocalVerifier{cmd: p.cmd(), logf: p.logger()}
}

// Prepare checks the local msb runtime for a valid target image first; on miss
// joins or starts a single shared build+convert task and waits for it.
func (p *MicrosandboxImagePreparer) Prepare(ctx context.Context, req ImagePrepareRequest) (ImagePrepareResult, error) {
	if p == nil {
		return ImagePrepareResult{}, errors.New("microsandbox image preparer is nil")
	}
	if strings.TrimSpace(req.Driver) != domain.SandboxDriverMicrosandbox {
		return ImagePrepareResult{}, fmt.Errorf("镜像准备接口仅支持 microsandbox 驱动，收到 %q", req.Driver)
	}
	targetPlatform, err := MicrosandboxTargetPlatform(p.goos, p.goarch)
	if err != nil {
		return ImagePrepareResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ImagePrepareResult{}, context.Canceled
	}
	if strings.TrimSpace(req.Dockerfile.Content) == "" {
		return ImagePrepareResult{}, &MicrosandboxImageError{Stage: msbImageStageBuild, SubStage: msbSubStageInstruction, Reason: "Dockerfile 内容为空"}
	}
	if err := domain.ValidateSandboxBuildContext(req.Dockerfile.Files); err != nil {
		return ImagePrepareResult{}, newMSBError(msbImageStageBuild, msbSubStageInstruction, err, "构建上下文路径不合法", req.Dockerfile)
	}
	spec := MicrosandboxTargetSpec(req.Dockerfile, targetPlatform)

	verifier := p.verifier()
	if _, mismatch, verifyErr := verifier.verify(ctx, spec.Ref, targetPlatform); verifyErr == nil && !mismatch {
		emitMSBReuseProgress(DockerBuildProgressObserver(ctx))
		return ImagePrepareResult{Driver: domain.SandboxDriverMicrosandbox, ImageRef: spec.Ref, TargetPlatform: targetPlatform, Reused: true}, nil
	}
	if ctx.Err() != nil {
		return ImagePrepareResult{}, context.Canceled
	}

	report := DockerBuildProgressObserver(ctx)
	p.mu.Lock()
	if p.inflight == nil {
		p.inflight = map[string]*msbInflight{}
	}
	entry := p.inflight[spec.RecipeHash]
	startWorker := false
	if entry == nil || entry.cancelled {
		sharedCtx, cancel := context.WithCancel(context.Background())
		frozen := req.Dockerfile
		frozen.Files = domain.CloneStringMap(req.Dockerfile.Files)
		entry = &msbInflight{
			spec: spec, dockerfile: frozen,
			ctx: sharedCtx, cancel: cancel, done: make(chan struct{}),
			listeners: map[uint64]*msbListener{},
		}
		p.inflight[spec.RecipeHash] = entry
		startWorker = true
	}
	p.mu.Unlock()

	// Serialize registration + initial stage delivery under entry.emitMu so a
	// concurrent broadcast cannot interleave with this listener's first event.
	lid := uint64(0)
	var listener *msbListener
	entry.emitMu.Lock()
	p.mu.Lock()
	lid = entry.nextListener
	entry.nextListener++
	entry.waiters++
	var initialStep, initialStepID string
	if entry.lastStep != "" {
		initialStep, initialStepID = entry.lastStep, entry.lastStepID
	}
	p.mu.Unlock()

	if report != nil {
		prefix := newMicrosandboxRandomHex()[:10] + fmt.Sprintf("-%d", lid)
		listener = &msbListener{prefix: prefix, report: report, active: true}
		p.mu.Lock()
		entry.listeners[lid] = listener
		p.mu.Unlock()
		if initialStep != "" {
			listener.report(domain.WorkspaceImageBuildProgress{ID: prefix + "-" + initialStepID, Step: initialStep, Tool: MSBProgressTool})
		}
	}
	entry.emitMu.Unlock()

	if startWorker {
		go p.runShared(entry)
	}

	taskControl := req.TaskControl
	for {
		select {
		case <-entry.done:
			p.leaveEntry(entry, lid, false)
			if ctx.Err() != nil {
				return ImagePrepareResult{}, context.Canceled
			}
			if entry.err != nil {
				return ImagePrepareResult{}, entry.err
			}
			return entry.result, nil
		case <-ctx.Done():
			p.leaveEntry(entry, lid, true)
			return ImagePrepareResult{}, context.Canceled
		case val, ok := <-taskControl:
			if !ok {
				taskControl = nil
				continue
			}
			if strings.EqualFold(val, domain.RunnerTaskDesiredCancel) {
				p.leaveEntry(entry, lid, true)
				return ImagePrepareResult{}, context.Canceled
			}
		}
	}
}

func (p *MicrosandboxImagePreparer) leaveEntry(entry *msbInflight, lid uint64, canceled bool) {
	p.mu.Lock()
	l := entry.listeners[lid]
	delete(entry.listeners, lid)
	if entry.waiters > 0 {
		entry.waiters--
	}
	if canceled && entry.waiters == 0 && !entry.finished {
		entry.cancelled = true
		if p.inflight[entry.spec.RecipeHash] == entry {
			delete(p.inflight, entry.spec.RecipeHash)
		}
		entry.cancel()
	}
	p.mu.Unlock()

	// Serialize with broadcast's callback loop (which holds emitMu) and clear
	// active under emitMu: broadcasts that already snapshotted l skip it once it
	// runs after us, and broadcasts currently running finish before us.
	entry.emitMu.Lock()
	if l != nil {
		l.active = false
	}
	entry.emitMu.Unlock()
}

func (p *MicrosandboxImagePreparer) broadcast(entry *msbInflight, upd domain.WorkspaceImageBuildProgress) {
	p.mu.Lock()
	if !upd.Done && strings.TrimSpace(upd.Step) != "" {
		entry.lastStepID = upd.ID
		entry.lastStep = upd.Step
	}
	listeners := make([]*msbListener, 0, len(entry.listeners))
	for _, l := range entry.listeners {
		listeners = append(listeners, l)
	}
	p.mu.Unlock()
	if len(listeners) == 0 {
		return
	}
	entry.emitMu.Lock()
	defer entry.emitMu.Unlock()
	for _, l := range listeners {
		if l == nil || l.report == nil || !l.active {
			continue
		}
		out := upd
		out.ID = l.prefix + "-" + upd.ID
		out.Tool = MSBProgressTool
		l.report(out)
	}
}

func emitMSBReuseProgress(report func(domain.WorkspaceImageBuildProgress)) {
	if report == nil {
		return
	}
	id := "msb-reuse-" + newMicrosandboxRandomHex()[:12]
	report(domain.WorkspaceImageBuildProgress{ID: id, Step: MSBStepReuse, Tool: MSBProgressTool})
	report(domain.WorkspaceImageBuildProgress{ID: id, Done: true, Tool: MSBProgressTool})
}

func (p *MicrosandboxImagePreparer) runShared(entry *msbInflight) {
	defer entry.cancel()

	// Cross-process exclusive flock on this target key, cancellable via shared ctx.
	flockPath := filepath.Join(p.stateDir, entry.spec.RecipeHash+".lock")
	var flockFile *os.File
	var workDir string
	converterCleaned := false
	tmpRef := newMicrosandboxTmpRef()

	var res ImagePrepareResult
	var runErr error

	// Acquire lock before registering cleanup defer so unlock runs LAST (after cleanup).
	if err := os.MkdirAll(p.stateDir, 0o700); err != nil {
		runErr = newMSBError(msbImageStageBuild, msbSubStageInstruction, err, "创建本机镜像状态目录失败", entry.dockerfile)
	} else if f, ferr := os.OpenFile(flockPath, os.O_CREATE|os.O_RDWR, 0o600); ferr != nil {
		runErr = newMSBError(msbImageStageBuild, msbSubStageInstruction, ferr, "打开镜像准备锁失败", entry.dockerfile)
	} else {
		flockFile = f
		if ferr = flockExclusive(entry.ctx, f); ferr != nil {
			_ = f.Close()
			flockFile = nil
			if entry.ctx.Err() != nil {
				runErr = context.Canceled
			} else {
				runErr = newMSBError(msbImageStageBuild, msbSubStageInstruction, ferr, "等待本机镜像准备锁失败", entry.dockerfile)
			}
		}
	}
	if flockFile != nil {
		defer unlockFile(flockFile) // LIFO: runs AFTER cleanup defer below
	}
	defer func() {
		// 1. Clean temporary resources using a fresh bounded context (never entry.ctx).
		// Converter already performed its own cleanup pass when reached, so only
		// run backstop here when failure/cancel happened before converter completed.
		if !converterCleaned {
			cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 2*time.Minute)
			if cerr := removeMSBIntermediateTag(cleanupCtx, p.cmd(), tmpRef); cerr != nil {
				p.logger()("microsandbox image: cleanup intermediate tag warning: %s", redactMicrosandboxOutput(cerr.Error()))
			}
			if workDir != "" {
				if cerr := removeMSBBuildDir(p.stateDir, workDir); cerr != nil {
					p.logger()("microsandbox image: cleanup temp build dir warning: %s", redactMicrosandboxOutput(cerr.Error()))
				}
			}
			cancelCleanup()
		}

		// 2. Publish result/cancel after cleanup, delete map entry before waking waiters.
		p.mu.Lock()
		entry.finished = true
		if p.inflight[entry.spec.RecipeHash] == entry {
			delete(p.inflight, entry.spec.RecipeHash)
		}
		if runErr != nil {
			entry.err = runErr
			entry.result = ImagePrepareResult{}
		} else {
			entry.result = res
			entry.err = nil
		}
		close(entry.done)
		p.mu.Unlock()
	}()

	if runErr != nil {
		return
	}
	res, runErr = p.buildAndConvertUnderLock(entry, tmpRef, &workDir, &converterCleaned)
}

func (p *MicrosandboxImagePreparer) buildAndConvertUnderLock(entry *msbInflight, tmpRef string, workDirOut *string, converterCleaned *bool) (ImagePrepareResult, error) {
	if entry.ctx.Err() != nil {
		return ImagePrepareResult{}, context.Canceled
	}
	// Double-check local msb cache after acquiring cross-process flock.
	if _, mismatch, verifyErr := p.verifier().verify(entry.ctx, entry.spec.Ref, entry.spec.TargetPlatform); verifyErr == nil && !mismatch {
		emitMSBReuseProgress(func(u domain.WorkspaceImageBuildProgress) { p.broadcast(entry, u) })
		return ImagePrepareResult{Driver: domain.SandboxDriverMicrosandbox, ImageRef: entry.spec.Ref, TargetPlatform: entry.spec.TargetPlatform, Reused: true}, nil
	}

	// Build stage starts after cache miss under lock, before context materialization.
	buildProgressID := "msb-b-" + newMicrosandboxRandomHex()[:12]
	p.broadcast(entry, domain.WorkspaceImageBuildProgress{ID: buildProgressID, Step: MSBStepBuild, Tool: MSBProgressTool})

	// Isolated temporary build directory and context with frozen recipe only.
	workDir := filepath.Join(p.stateDir, "build-"+newMicrosandboxRandomHex())
	*workDirOut = workDir
	if err := os.Mkdir(workDir, 0o700); err != nil {
		return ImagePrepareResult{}, newMSBError(msbImageStageBuild, msbSubStageInstruction, err, "创建临时构建目录失败", entry.dockerfile)
	}
	contextDir := filepath.Join(workDir, "context")
	if err := writeMicrosandboxBuildContext(contextDir, entry.dockerfile); err != nil {
		return ImagePrepareResult{}, newMSBError(msbImageStageBuild, msbSubStageInstruction, err, "写入构建上下文失败："+redactMicrosandboxOutput(err.Error()), entry.dockerfile)
	}

	// Track build sub-stage (base image pull vs instruction) from whitelisted step headers.
	var subStage atomic.Value
	subStage.Store(msbSubStageBasePull)
	onStep := func(stepLabel string) {
		switch {
		case strings.HasPrefix(stepLabel, "执行 Dockerfile "):
			subStage.Store(msbSubStageInstruction)
		case strings.HasPrefix(stepLabel, "准备基础镜像"),
			strings.HasPrefix(stepLabel, "准备 Dockerfile 阶段"),
			stepLabel == "读取 Dockerfile",
			stepLabel == "读取基础镜像信息",
			stepLabel == "传输构建上下文":
			subStage.Store(msbSubStageBasePull)
		}
	}

	watch := dockerBuildWatch(entry.dockerfile)
	watch.Stage = "msb_build"
	watch.Label = "本地构建镜像"
	watch.Redact = redactMicrosandboxOutput
	watch.OnLine = nil

	buildTail, buildErr := buildDockerImageWithContext(entry.ctx, buildRecipeOptions{
		ContextDir: contextDir, Image: tmpRef, Platform: entry.spec.TargetPlatform,
		Watch: watch, Env: microsandboxCommandEnv(true), runner: p.runner,
		ProgressID: buildProgressID, Tool: MSBProgressTool,
		Step: MSBStepBuild, FixedStep: true,
		Report: func(u domain.WorkspaceImageBuildProgress) { p.broadcast(entry, u) },
		OnStep: onStep,
	})
	if buildErr != nil {
		if entry.ctx.Err() != nil || errors.Is(buildErr, context.Canceled) {
			return ImagePrepareResult{}, context.Canceled
		}
		sub, _ := subStage.Load().(string)
		return ImagePrepareResult{}, newMSBError(msbImageStageBuild, sub, buildErr, nonEmptyStr(buildTail, buildErr.Error()), entry.dockerfile)
	}
	return p.convertAndIndex(entry, tmpRef, workDir, converterCleaned)
}

func (p *MicrosandboxImagePreparer) convertAndIndex(entry *msbInflight, tmpRef, workDir string, converterCleaned *bool) (ImagePrepareResult, error) {
	// Best-effort ImageID for managed index diagnostics.
	var imageID string
	if out, _, err := p.cmd().Output(entry.ctx, "docker", []string{"image", "inspect", "--format", "{{.Id}}", tmpRef}, microsandboxCommandEnv(false)); err == nil {
		imageID = strings.TrimSpace(out)
	}
	built := BuiltDockerImage{TmpRef: tmpRef, ImageID: imageID, WorkDir: workDir, TargetPlatform: entry.spec.TargetPlatform}
	var converter ImageConverter = &MicrosandboxImageConverter{
		StateRoot: p.stateDir, runner: p.runner,
		TargetRef: entry.spec.Ref, TargetPlatform: entry.spec.TargetPlatform,
		Logf: p.logger(), Recipe: entry.dockerfile, cleanupDone: converterCleaned,
	}
	convertCtx := WithDockerBuildProgress(entry.ctx, func(u domain.WorkspaceImageBuildProgress) {
		p.broadcast(entry, u)
	})
	tres, cerr := converter.Convert(convertCtx, built)
	if cerr != nil {
		if entry.ctx.Err() != nil || errors.Is(cerr, context.Canceled) {
			return ImagePrepareResult{}, context.Canceled
		}
		return ImagePrepareResult{}, cerr
	}
	if entry.ctx.Err() != nil {
		return ImagePrepareResult{}, context.Canceled
	}
	if err := writeMSBIndexRecord(p.stateDir, entry.spec, imageID); err != nil {
		return ImagePrepareResult{}, &MicrosandboxImageError{Stage: msbImageStageCleanup, Reason: "登记本机镜像索引失败：" + redactMicrosandboxOutput(err.Error())}
	}
	return ImagePrepareResult{Driver: domain.SandboxDriverMicrosandbox, ImageRef: tres.ImageRef, TargetPlatform: tres.TargetPlatform, Reused: false}, nil
}

func writeMSBIndexRecord(stateDir string, spec TargetImageSpec, imageID string) error {
	record := msbImageIndexRecord{
		Version: 1, Key: spec.RecipeHash, Ref: spec.Ref, Platform: spec.TargetPlatform,
		ImageDigest: imageID, CreatedAt: time.Now().UTC().Format(time.RFC3339), ManagedBy: msbManagedByMarker,
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(stateDir, "."+spec.RecipeHash+".tmp-"+newMicrosandboxRandomHex())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(stateDir, spec.RecipeHash+".json")); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
