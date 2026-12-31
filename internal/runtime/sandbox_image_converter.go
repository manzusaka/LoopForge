package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentflow/internal/domain"
	"agentflow/internal/procwatch"
)

const (
	msbImageProgressTool = "workspace_image_prepare"

	msbImageStageBuild   = "build"
	msbImageStageArch    = "arch"
	msbImageStageImport  = "import"
	msbImageStageCleanup = "cleanup"

	msbSubStageBasePull    = "base_pull"
	msbSubStageInstruction = "instruction"

	msbManagedByMarker = "loopforge-msb-image"
)

var (
	msbURLUserinfoRe = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/@\s]+@`)
	msbBearerRe      = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]+`)
	msbTokenPrefixRe = regexp.MustCompile(`\b(?:ghp_[A-Za-z0-9]+|github_pat_[A-Za-z0-9_]+|glpat-[A-Za-z0-9_-]+|sk-[A-Za-z0-9_-]{8,})\b`)
	msbKVSecretRe    = regexp.MustCompile(`(?i)\b(token|password|passwd|secret|api[_-]?key|access[_-]?token|auth[_-]?token)\b\s*[:=]\s*[^\s,;]+`)
	msbANSIRe        = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
)

// ImagePrepareRequest carries only the frozen recipe and target facts, never
// user credentials or runtime environment variables. TaskControl optionally
// delivers LOOP task-control signals for immediate cancellation of this waiter.
type ImagePrepareRequest struct {
	Driver      string
	Dockerfile  domain.DockerfileDefinition
	TaskControl <-chan string `json:"-"`
}

type ImagePrepareResult struct {
	Driver         string `json:"driver"`
	ImageRef       string `json:"imageRef"`
	TargetPlatform string `json:"targetPlatform,omitempty"`
	Reused         bool   `json:"reused"`
}

type BuiltDockerImage struct {
	TmpRef         string
	ImageID        string
	WorkDir        string
	TargetPlatform string
}

type TargetImageResult struct {
	ImageRef       string
	TargetPlatform string
	Reused         bool
}

// ImageConverter is the standard post-build branch conversion contract (Q11).
type ImageConverter interface {
	Convert(ctx context.Context, built BuiltDockerImage) (TargetImageResult, error)
}

// MicrosandboxImageError is the single structured error formatted identically
// for conversation errors, run events and LOOP node failures.
type MicrosandboxImageError struct {
	Stage       string
	SubStage    string
	ExitCode    int
	HasExitCode bool
	ActualArch  string
	TargetArch  string
	Reason      string
	cause       error
}

func (e *MicrosandboxImageError) Error() string {
	if e == nil {
		return ""
	}
	switch e.Stage {
	case msbImageStageBuild:
		label := "构建指令"
		if e.SubStage == msbSubStageBasePull {
			label = "基础镜像拉取"
		}
		s := fmt.Sprintf("本地构建镜像失败（%s）：%s", label, e.reasonText())
		return appendMSBExit(s, e)
	case msbImageStageArch:
		actual := strings.TrimSpace(e.ActualArch)
		if actual == "" {
			actual = "未知"
		}
		target := strings.TrimSpace(e.TargetArch)
		if target == "" {
			target = "未知"
		}
		return fmt.Sprintf("Microsandbox 镜像架构不兼容：实际 %s，目标 %s", actual, target)
	case msbImageStageImport:
		return appendMSBExit("导入 Microsandbox 镜像失败："+e.reasonText(), e)
	case msbImageStageCleanup:
		return "清理 Microsandbox 镜像临时产物失败：" + e.reasonText()
	default:
		return appendMSBExit(e.reasonText(), e)
	}
}

func (e *MicrosandboxImageError) reasonText() string {
	r := strings.TrimSpace(e.Reason)
	if r == "" {
		return "未知原因"
	}
	// Enforce bounds in Error() itself so even direct struct construction keeps
	// the whole formatted error (including "(exit N)") under 300-rune display caps.
	return truncateRunesTail(redactMicrosandboxOutput(r), 220)
}

func appendMSBExit(s string, e *MicrosandboxImageError) string {
	if e.HasExitCode && e.ExitCode >= 0 {
		return fmt.Sprintf("%s (exit %d)", s, e.ExitCode)
	}
	return s
}

func (e *MicrosandboxImageError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// newMSBError builds a sanitized, length-bounded stage error from a failed
// command. procwatch's pre-appended multi-line tail is intentionally discarded;
// only our own redacted tail slice becomes Reason.
func newMSBError(stage, subStage string, err error, tail string, recipe domain.DockerfileDefinition) *MicrosandboxImageError {
	exitCode, hasExit := msbExitCode(err)
	if stage == msbImageStageBuild && subStage == "" {
		subStage = msbSubStageInstruction
	}
	reason := strings.TrimSpace(tail)
	if reason == "" && err != nil {
		reason = err.Error()
	}
	reason = redactMSBRecipeTokens(redactMicrosandboxOutput(reason), recipe)
	// Error() also enforces a bounded reason below display caps.
	return &MicrosandboxImageError{
		Stage: stage, SubStage: subStage,
		ExitCode: exitCode, HasExitCode: hasExit,
		Reason: reason, cause: err,
	}
}

func msbExitCode(err error) (int, bool) {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
		return exitErr.ExitCode(), true
	}
	return 0, false
}

func truncateRunesTail(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(r[len(r)-max:]))
}

func redactMSBRecipeTokens(s string, recipe domain.DockerfileDefinition) string {
	if recipe.Content == "" && len(recipe.Files) == 0 {
		return s
	}
	tokens := map[string]bool{}
	add := func(text string) {
		for _, tok := range strings.FieldsFunc(text, func(r rune) bool {
			return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.')
		}) {
			if utf8.RuneCountInString(tok) >= 8 && tok != "***" {
				tokens[tok] = true
			}
		}
	}
	add(recipe.Content)
	for _, v := range recipe.Files {
		add(v)
	}
	if len(tokens) == 0 {
		return s
	}
	ordered := make([]string, 0, len(tokens))
	for tok := range tokens {
		ordered = append(ordered, tok)
	}
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	for _, tok := range ordered {
		s = strings.ReplaceAll(s, tok, "***")
	}
	return s
}

func redactMicrosandboxOutput(s string) string {
	s = msbANSIRe.ReplaceAllString(s, "")
	s = msbURLUserinfoRe.ReplaceAllString(s, "${1}***@")
	s = msbBearerRe.ReplaceAllString(s, "${1} ***")
	s = msbTokenPrefixRe.ReplaceAllString(s, "***")
	s = msbKVSecretRe.ReplaceAllString(s, "${1}=***")

	lines := strings.Split(s, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		// Drop other control characters except tab inside the line.
		clean := strings.Map(func(r rune) rune {
			if r == '\t' || (r >= 0x20 && r != 0x7f) {
				return r
			}
			return -1
		}, strings.TrimSpace(line))
		if clean != "" {
			kept = append(kept, clean)
		}
	}
	if len(kept) > 5 {
		kept = kept[len(kept)-5:]
	}
	for i, line := range kept {
		r := []rune(line)
		if len(r) > 300 {
			line = string(r[:300])
		}
		kept[i] = line
	}
	joined := strings.Join(kept, "\n")
	if r := []rune(joined); len(r) > 1200 {
		joined = string(r[len(r)-1200:])
	}
	return strings.TrimSpace(joined)
}

func microsandboxCommandEnv(build bool) []string {
	allowed := []string{"PATH", "HOME", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "TMPDIR"}
	env := make([]string, 0, len(allowed)+1)
	for _, key := range allowed {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	if build {
		env = append(env, "BUILDKIT_PROGRESS=plain")
	}
	return env
}

type imageCommandRunner interface {
	// Run executes under procwatch (killGroup + WaitDelay + line redaction) and
	// returns procwatch's redacted tail plus the process/watch error.
	Run(ctx context.Context, name string, args []string, env []string, opts procwatch.Options) (string, error)
	// Output runs a short query command with separate capped stdout/stderr.
	Output(ctx context.Context, name string, args []string, env []string) (stdout, stderr string, err error)
}

type realImageCommandRunner struct{}

const msbMaxCommandOutput = 4 << 20 // 4 MiB

func (realImageCommandRunner) Run(ctx context.Context, name string, args []string, env []string, opts procwatch.Options) (string, error) {
	return procwatch.Run(ctx, func(c context.Context) *exec.Cmd {
		cmd := exec.CommandContext(c, name, args...)
		cmd.Env = append([]string(nil), env...)
		return cmd
	}, opts)
}

func (realImageCommandRunner) Output(ctx context.Context, name string, args []string, env []string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append([]string(nil), env...)
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr limitedCommandBuffer
	stdout.max, stderr.max = msbMaxCommandOutput, msbMaxCommandOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.buf.String(), stderr.buf.String(), err
}

type limitedCommandBuffer struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (b *limitedCommandBuffer) Write(p []byte) (int, error) {
	orig := len(p)
	remaining := b.max - b.buf.Len()
	if remaining <= 0 {
		b.overflow = true
		return orig, nil
	}
	if len(p) > remaining {
		p = p[:remaining]
		b.overflow = true
	}
	_, _ = b.buf.Write(p)
	return orig, nil
}

// --- Driver branch converters (Q11) ---

// DockerTargetConverter adapts the existing dockerImageCache.acquire so the
// Docker branch returns its original image reference without Microsandbox
// temporary tags, imports or extra conversion progress (AC-21).
type DockerTargetConverter struct {
	cache      dockerImageCache
	workspace  string
	dockerfile domain.DockerfileDefinition
}

func NewDockerTargetConverter(root, database, workspace string, dockerfile domain.DockerfileDefinition) *DockerTargetConverter {
	return &DockerTargetConverter{cache: newDockerImageCache(root, database), workspace: workspace, dockerfile: dockerfile}
}

func (c *DockerTargetConverter) Convert(ctx context.Context, _ BuiltDockerImage) (TargetImageResult, error) {
	image, release, err := c.cache.acquire(ctx, c.workspace, c.dockerfile)
	if release != nil {
		defer release()
	}
	if err != nil {
		return TargetImageResult{}, err
	}
	return TargetImageResult{ImageRef: image}, nil
}

var (
	errMSBTargetNotLocal = errors.New("目标镜像不在本机 Microsandbox 镜像库中")
	msbBuildDirNameRe    = regexp.MustCompile(`^build-[0-9a-f]{32}$`)
)

func (c *MicrosandboxImageConverter) runner() imageCommandRunner {
	if c.Runner != nil {
		return c.Runner
	}
	return realImageCommandRunner{}
}

func (c *MicrosandboxImageConverter) logger() func(string, ...any) {
	if c.Logf != nil {
		return c.Logf
	}
	return log.Printf
}

// MicrosandboxImageConverter converts a freshly built Docker intermediate
// image into a verified local Microsandbox target image and immediately cleans
// the intermediate tag, exported archive and temporary build directory.
type MicrosandboxImageConverter struct {
	StateRoot      string // <root>/.locks/msb-images
	Runner         imageCommandRunner
	TargetRef      string
	TargetPlatform string
	Logf           func(string, ...any)
	Recipe         domain.DockerfileDefinition // used only for honeypot redaction of error reasons
}

func (c *MicrosandboxImageConverter) verifier() *msbLocalVerifier {
	return &msbLocalVerifier{cmd: c.runner(), logf: c.logger()}
}

func (c *MicrosandboxImageConverter) Convert(ctx context.Context, built BuiltDockerImage) (res TargetImageResult, err error) {
	if strings.TrimSpace(c.TargetRef) == "" || strings.TrimSpace(built.TmpRef) == "" {
		return TargetImageResult{}, &MicrosandboxImageError{Stage: msbImageStageImport, Reason: "缺少目标或中间镜像引用"}
	}
	cmd := c.runner()
	logf := c.logger()
	targetRef := c.TargetRef
	env := microsandboxCommandEnv(false)

	verifier := c.verifier()
	preExisted, listErr := verifier.listContains(ctx, targetRef)
	if listErr != nil {
		logf("microsandbox image: initial local list check failed: %s", redactMicrosandboxOutput(listErr.Error()))
		preExisted = false
	}

	var (
		loadStarted      bool
		removePartialMSB = false // evaluated by defer against loadStarted/preExisted
		skipPartialMSB   bool
	)
	removePartialMSB = !preExisted

	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		// Backstop untag of this attempt's random intermediate tag (idempotent).
		if rerr := removeMSBIntermediateTag(cleanupCtx, cmd, built.TmpRef); rerr != nil {
			logf("microsandbox image: deferred docker image rm warning: %s", redactMicrosandboxOutput(rerr.Error()))
		}
		// Backstop removal of this attempt's build-<rand> directory.
		if rerr := removeMSBBuildDir(c.StateRoot, built.WorkDir); rerr != nil {
			logf("microsandbox image: deferred temp dir cleanup warning: %s", redactMicrosandboxOutput(rerr.Error()))
		}
		if loadStarted && removePartialMSB && !skipPartialMSB && err != nil {
			_, stderr, merr := cmd.Output(cleanupCtx, "msb", []string{"image", "remove", targetRef}, microsandboxCommandEnv(false))
			if merr != nil && !isNoSuchMSBImage(stderr) {
				logf("microsandbox image: partial target removal warning: %s", redactMicrosandboxOutput(nonEmptyStr(stderr, merr.Error())))
			}
		}
		if report := DockerBuildProgressObserver(ctx); report != nil {
			report(domain.WorkspaceImageBuildProgress{ID: built.TmpRef, Done: true, Failed: err != nil, Tool: msbImageProgressTool})
		}
	}()

	report := DockerBuildProgressObserver(ctx)
	if report != nil {
		report(domain.WorkspaceImageBuildProgress{ID: built.TmpRef, Step: "导入 Microsandbox 镜像", Tool: msbImageProgressTool})
	}

	// 1. Arch compatibility check via Docker image inspect (bounded 5s inside parent ctx).
	inspectCtx, inspectCancel := context.WithTimeout(ctx, 5*time.Second)
	archOut, archErrOut, archErr := cmd.Output(inspectCtx, "docker", []string{"image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", built.TmpRef}, env)
	inspectCancel()
	if ctx.Err() != nil {
		return TargetImageResult{}, context.Canceled
	}
	if archErr != nil {
		reason := redactMicrosandboxOutput(nonEmptyStr(archErrOut, archErr.Error()))
		e := newMSBError(msbImageStageArch, "", archErr, reason, c.Recipe)
		e.ActualArch = ""
		e.TargetArch = built.TargetPlatform
		return TargetImageResult{}, e
	}
	actualPlatform := normalizeMSBPlatformLabel(strings.TrimSpace(archOut))
	if actualPlatform == "" {
		actualPlatform = "未知"
	}
	if !sameMSBPlatform(actualPlatform, built.TargetPlatform) {
		return TargetImageResult{}, &MicrosandboxImageError{Stage: msbImageStageArch, ActualArch: actualPlatform, TargetArch: built.TargetPlatform}
	}
	if strings.TrimSpace(built.ImageID) == "" {
		idCtx, idCancel := context.WithTimeout(ctx, 5*time.Second)
		idOut, _, idErr := cmd.Output(idCtx, "docker", []string{"image", "inspect", "--format", "{{.Id}}", built.TmpRef}, env)
		idCancel()
		if idErr == nil {
			built.ImageID = strings.TrimSpace(idOut)
		}
	}

	// 2. Export archive via docker save (progress stays in import stage).
	tarPath := filepath.Join(built.WorkDir, "image.tar")
	saveWatch := procwatch.Options{Stage: "msb_import", Label: "导出镜像归档", Redact: redactMicrosandboxOutput}
	saveTail, saveErr := cmd.Run(ctx, "docker", []string{"save", "-o", tarPath, built.TmpRef}, env, saveWatch)
	if saveErr != nil {
		if ctx.Err() != nil || errors.Is(saveErr, context.Canceled) {
			return TargetImageResult{}, context.Canceled
		}
		return TargetImageResult{}, newMSBError(msbImageStageImport, "", saveErr, nonEmptyStr(saveTail, saveErr.Error()), c.Recipe)
	}

	// 3. Import into local Microsandbox runtime.
	loadStarted = true
	loadWatch := procwatch.Options{Stage: "msb_import", Label: "导入 Microsandbox 镜像", Redact: redactMicrosandboxOutput}
	loadTail, loadErr := cmd.Run(ctx, "msb", []string{"load", "-i", tarPath, "-t", targetRef}, env, loadWatch)
	if loadErr != nil {
		if ctx.Err() != nil || errors.Is(loadErr, context.Canceled) {
			return TargetImageResult{}, context.Canceled
		}
		if isMSBArchMismatchText(loadTail) {
			return TargetImageResult{}, &MicrosandboxImageError{
				Stage: msbImageStageArch, ActualArch: guessMSBArchFromText(loadTail),
				TargetArch: built.TargetPlatform, cause: loadErr,
			}
		}
		return TargetImageResult{}, newMSBError(msbImageStageImport, "", loadErr, nonEmptyStr(loadTail, loadErr.Error()), c.Recipe)
	}

	// 4. Initial local verification (list then inspect).
	actual1, mismatch, verifyErr := verifier.verify(ctx, targetRef, built.TargetPlatform)
	if mismatch {
		return TargetImageResult{}, &MicrosandboxImageError{Stage: msbImageStageArch, ActualArch: actual1, TargetArch: built.TargetPlatform}
	} else if verifyErr != nil {
		if ctx.Err() != nil {
			return TargetImageResult{}, context.Canceled
		}
		return TargetImageResult{}, newMSBError(msbImageStageImport, "", verifyErr, redactMicrosandboxOutput(verifyErr.Error()), c.Recipe)
	}

	// 5. Immediately clean this attempt's intermediate tag, tar and build dir
	// using a fresh bounded cleanup context, never the cancellable caller ctx.
	cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	var normalCleanupErrs []string
	if rerr := removeMSBIntermediateTag(cleanCtx, cmd, built.TmpRef); rerr != nil {
		normalCleanupErrs = append(normalCleanupErrs, redactMicrosandboxOutput(rerr.Error()))
	}
	if rerr := removeMSBBuildDir(c.StateRoot, built.WorkDir); rerr != nil {
		normalCleanupErrs = append(normalCleanupErrs, redactMicrosandboxOutput(rerr.Error()))
	}
	cleanCancel()
	if len(normalCleanupErrs) > 0 {
		// Target itself already verified complete; keep it for future real-time
		// local reuse, but never report this attempt as clean success or write index.
		skipPartialMSB = true
		return TargetImageResult{}, &MicrosandboxImageError{Stage: msbImageStageCleanup, Reason: strings.Join(normalCleanupErrs, "; ")}
	}

	// 6. Independently resolve target reference after cleanup.
	actual2, mismatch, verifyErr := verifier.verify(ctx, targetRef, built.TargetPlatform)
	if mismatch {
		return TargetImageResult{}, &MicrosandboxImageError{Stage: msbImageStageArch, ActualArch: actual2, TargetArch: built.TargetPlatform}
	}
	if verifyErr != nil {
		if ctx.Err() != nil {
			return TargetImageResult{}, context.Canceled
		}
		return TargetImageResult{}, newMSBError(msbImageStageImport, "", verifyErr, "清理中间产物后运行时无法独立解析目标引用："+redactMicrosandboxOutput(verifyErr.Error()), c.Recipe)
	}
	if ctx.Err() != nil {
		return TargetImageResult{}, context.Canceled
	}

	return TargetImageResult{ImageRef: targetRef, TargetPlatform: built.TargetPlatform, Reused: false}, nil
}

func isMSBArchMismatchText(tail string) bool {
	lower := strings.ToLower(tail)
	hasAmd := strings.Contains(lower, "amd64") || strings.Contains(lower, "x86_64")
	hasArm := strings.Contains(lower, "arm64") || strings.Contains(lower, "aarch64")
	hasWord := strings.Contains(lower, "mismatch") || strings.Contains(lower, "incompatible") ||
		strings.Contains(lower, "does not match") || strings.Contains(lower, "arch") || strings.Contains(lower, "架构") || strings.Contains(lower, "platform")
	return hasAmd && hasArm && hasWord
}

func guessMSBArchFromText(tail string) string {
	lower := strings.ToLower(tail)
	if strings.Contains(lower, "amd64") || strings.Contains(lower, "x86_64") {
		return "linux/amd64"
	}
	if strings.Contains(lower, "arm64") || strings.Contains(lower, "aarch64") {
		return "linux/arm64"
	}
	return ""
}

func normalizeMSBPlatformLabel(raw string) string {
	raw = strings.TrimSpace(raw)
	parts := strings.Split(raw, "/")
	if len(parts) == 2 {
		osName := strings.ToLower(strings.TrimSpace(parts[0]))
		arch := normalizeMicrosandboxArch(parts[1])
		if osName == "" || arch == "" {
			return ""
		}
		return osName + "/" + arch
	}
	return ""
}

func sameMSBPlatform(a, b string) bool {
	na := normalizeMSBPlatformLabel(a)
	nb := normalizeMSBPlatformLabel(b)
	return na != "" && na == nb
}

func isNoSuchMSBImage(stderrOrOut string) bool {
	s := strings.ToLower(stderrOrOut)
	return strings.Contains(s, "no such image") || strings.Contains(s, "not found") || strings.Contains(s, "image not found")
}

func removeMSBIntermediateTag(ctx context.Context, cmd imageCommandRunner, tmpRef string) error {
	if strings.TrimSpace(tmpRef) == "" {
		return nil
	}
	_, stderr, err := cmd.Output(ctx, "docker", []string{"image", "rm", tmpRef}, microsandboxCommandEnv(false))
	if err == nil || isNoSuchMSBImage(stderr) {
		return nil
	}
	if strings.TrimSpace(stderr) != "" {
		return errors.New(redactMicrosandboxOutput(stderr))
	}
	return fmt.Errorf("docker image rm 失败：%w", err)
}

func removeMSBBuildDir(stateRoot, workDir string) error {
	if strings.TrimSpace(stateRoot) == "" || strings.TrimSpace(workDir) == "" {
		return fmt.Errorf("临时目录路径为空")
	}
	rel, err := filepath.Rel(stateRoot, workDir)
	if err != nil || rel == "." || filepath.Dir(rel) != "." || strings.HasPrefix(rel, "..") || !msbBuildDirNameRe.MatchString(filepath.Base(workDir)) {
		return fmt.Errorf("拒绝清理非本次受管临时目录")
	}
	if _, err := os.Lstat(workDir); os.IsNotExist(err) {
		return nil
	}
	return os.RemoveAll(workDir)
}

// --- Local msb verification (list first, inspect only after local presence) ---

type msbLocalVerifier struct {
	cmd  imageCommandRunner
	logf func(string, ...any)
}

func (v *msbLocalVerifier) logger() func(string, ...any) {
	if v.logf != nil {
		return v.logf
	}
	return log.Printf
}

func (v *msbLocalVerifier) listRefs(ctx context.Context) ([]string, error) {
	stdout, stderr, err := v.cmd.Output(ctx, "msb", []string{"image", "list", "--format", "json"}, microsandboxCommandEnv(false))
	if err != nil {
		return nil, fmt.Errorf("msb image list 失败：%s", redactMicrosandboxOutput(nonEmptyStr(stderr, err.Error())))
	}
	return parseMSBImageListRefs([]byte(stdout)), nil
}

func nonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func (v *msbLocalVerifier) listContains(ctx context.Context, ref string) (bool, error) {
	refs, err := v.listRefs(ctx)
	if err != nil {
		return false, err
	}
	for _, candidate := range refs {
		if sameMSBImageRef(candidate, ref) {
			return true, nil
		}
	}
	return false, nil
}

// verify confirms targetRef is locally listed and inspectable with compatible
// architecture when inspect reports one. Returns (actualPlatform, mismatch, err).
func (v *msbLocalVerifier) verify(ctx context.Context, ref, targetPlatform string) (string, bool, error) {
	found, err := v.listContains(ctx, ref)
	if err != nil {
		return "", false, err
	}
	if !found {
		return "", false, errMSBTargetNotLocal
	}
	stdout, stderr, err := v.cmd.Output(ctx, "msb", []string{"image", "inspect", ref, "--format", "json"}, microsandboxCommandEnv(false))
	if err != nil {
		return "", false, fmt.Errorf("msb image inspect 失败：%s", redactMicrosandboxOutput(nonEmptyStr(stderr, err.Error())))
	}
	osName, arch := parseMSBInspectOSArch([]byte(stdout))
	actual := normalizeMSBPlatformLabel(osName + "/" + arch)
	if osName == "" && arch != "" {
		actual = arch
	} else if osName != "" && arch == "" {
		actual = osName
	}
	parts := strings.Split(strings.TrimSpace(targetPlatform), "/")
	wantOS, wantArch := "", ""
	if len(parts) == 2 {
		wantOS = strings.ToLower(strings.TrimSpace(parts[0]))
		wantArch = normalizeMicrosandboxArch(parts[1])
	}
	if arch == "" {
		v.logger()("microsandbox image: inspect %s reported no architecture field; trusting pre-load docker arch check", ref)
		return actual, false, nil
	}
	if (arch != "" && wantArch != "" && arch != wantArch) || (osName != "" && wantOS != "" && osName != wantOS) {
		return actual, true, nil
	}
	return actual, false, nil
}

func sameMSBImageRef(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	return strings.TrimSuffix(a, ":latest") == strings.TrimSuffix(b, ":latest")
}

func parseMSBImageListRefs(raw []byte) []string {
	var doc any
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var items []any
	switch typed := doc.(type) {
	case []any:
		items = typed
	case map[string]any:
		for _, key := range []string{"images", "Images", "data", "results"} {
			if arr, ok := typed[key].([]any); ok {
				items = arr
				break
			}
		}
	}
	seen := map[string]bool{}
	var refs []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			refs = append(refs, s)
		}
	}
	for _, item := range items {
		switch v := item.(type) {
		case string:
			add(v)
		case map[string]any:
			for _, key := range []string{"ref", "reference", "name"} {
				if s, ok := v[key].(string); ok {
					add(s)
					if tag, ok := v["tag"].(string); ok && tag != "" && !strings.Contains(lastPathSegment(s), ":") {
						add(strings.TrimSpace(s) + ":" + tag)
					}
				}
			}
			switch tags := v["tags"].(type) {
			case string:
				add(tags)
			case []any:
				for _, tv := range tags {
					if s, ok := tv.(string); ok {
						add(s)
					}
				}
			}
		}
	}
	return refs
}

func lastPathSegment(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return s[i+1:]
	}
	return s
}

func parseMSBInspectOSArch(raw []byte) (osName, arch string) {
	var doc any
	if json.Unmarshal(raw, &doc) != nil {
		return "", ""
	}
	var m map[string]any
	switch v := doc.(type) {
	case map[string]any:
		m = v
	case []any:
		if len(v) > 0 {
			if first, ok := v[0].(map[string]any); ok {
				m = first
			}
		}
	}
	if m == nil {
		return "", ""
	}
	strField := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.ToLower(strings.TrimSpace(s))
			}
		}
		return ""
	}
	osName = strField("os", "Os", "OS")
	arch = strField("architecture", "Architecture", "arch", "Arch")
	if osName == "" || arch == "" {
		if nested, ok := m["platform"].(map[string]any); ok {
			if osName == "" {
				if s, ok := nested["os"].(string); ok {
					osName = strings.ToLower(strings.TrimSpace(s))
				}
			}
			if arch == "" {
				if s, ok := nested["architecture"].(string); ok {
					arch = strings.ToLower(strings.TrimSpace(s))
				}
			}
		}
	}
	return osName, normalizeMicrosandboxArch(arch)
}
