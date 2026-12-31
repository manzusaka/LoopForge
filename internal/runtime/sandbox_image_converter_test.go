package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/procwatch"
)

func TestMicrosandboxTargetPlatform(t *testing.T) {
	cases := []struct {
		goos, goarch string
		want         string
		wantErr      bool
	}{
		{"linux", "amd64", "linux/amd64", false},
		{"linux", "arm64", "linux/arm64", false},
		{"darwin", "arm64", "linux/arm64", false},
		{"darwin", "amd64", "", true},
		{"windows", "amd64", "", true},
		{"linux", "386", "", true},
	}
	for _, tc := range cases {
		got, err := MicrosandboxTargetPlatform(tc.goos, tc.goarch)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("MicrosandboxTargetPlatform(%q,%q) expected error, got %q", tc.goos, tc.goarch, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("MicrosandboxTargetPlatform(%q,%q) = %q, %v; want %q", tc.goos, tc.goarch, got, err, tc.want)
		}
	}
}

func TestMicrosandboxTargetSpecRecipeHash(t *testing.T) {
	base := domainDockerfile("FROM alpine:3.20\nCOPY app /app\n", map[string]string{
		"b/config.txt": "beta",
		"a/config.txt": "alpha",
	})
	spec1 := MicrosandboxTargetSpec(base, "linux/amd64")
	if spec1.TargetPlatform != "linux/amd64" || len(spec1.RecipeHash) != 32 || spec1.Ref != "agentflow-msb-img-"+spec1.RecipeHash+":latest" {
		t.Fatalf("unexpected target spec: %+v", spec1)
	}
	// Ignore asset ID/Name/Description/Files order.
	reordered := domainDockerfile(base.Content, map[string]string{
		"a/config.txt": "alpha",
		"b/config.txt": "beta",
	})
	reordered.ID = "other-id"
	reordered.Name = "other-name"
	reordered.Description = "different description"
	if got := MicrosandboxTargetSpec(reordered, "linux/amd64"); got != spec1 {
		t.Fatalf("metadata/file order must not change spec: %+v vs %+v", got, spec1)
	}
	// Platform changes ref.
	if got := MicrosandboxTargetSpec(base, "linux/arm64"); got.RecipeHash == spec1.RecipeHash || got.Ref == spec1.Ref {
		t.Fatal("different platform must produce different key and ref")
	}
	// Every recipe mutation changes key.
	mutations := []struct {
		content string
		files   map[string]string
	}{
		{"FROM alpine:3.21\nCOPY app /app\n", base.Files},
		{"FROM alpine:3.20\nCOPY app /app\n", map[string]string{"b/config.txt": "beta", "a/config.txt": "alpha", "c": "1"}},
		{"FROM alpine:3.20\nCOPY app /app\n", map[string]string{"b/config.txt": "beta"}},
		{"FROM alpine:3.20\nCOPY app /app\n", map[string]string{"b/config.txt": "beta", "a/renamed.txt": "alpha"}},
		{"FROM alpine:3.20\nCOPY app /app\n", map[string]string{"b/config.txt": "BETA", "a/config.txt": "alpha"}},
	}
	seen := map[string]bool{spec1.RecipeHash: true}
	for i, m := range mutations {
		got := MicrosandboxTargetSpec(domainDockerfile(m.content, m.files), "linux/amd64")
		if seen[got.RecipeHash] {
			t.Fatalf("mutation %d unexpectedly reused key %s", i, got.RecipeHash)
		}
		seen[got.RecipeHash] = true
	}
	// Delimiter ambiguity: concatenation must not collide between fields.
	a := domainDockerfile("ab", map[string]string{"c": "d"})
	b := domainDockerfile("a", map[string]string{"bc": "d"})
	c := domainDockerfile("a", map[string]string{"b": "cd"})
	if MicrosandboxTargetSpec(a, "linux/amd64").RecipeHash == MicrosandboxTargetSpec(b, "linux/amd64").RecipeHash ||
		MicrosandboxTargetSpec(b, "linux/amd64").RecipeHash == MicrosandboxTargetSpec(c, "linux/amd64").RecipeHash {
		t.Fatal("field encoding must be unambiguous")
	}
}

func TestMicrosandboxImageErrorFormat(t *testing.T) {
	exit7 := realExitError(t, 7)
	cases := []struct {
		err  *MicrosandboxImageError
		want string
	}{
		{&MicrosandboxImageError{Stage: "build", SubStage: "base_pull", Reason: "failed to pull", ExitCode: 7, HasExitCode: true},
			"本地构建镜像失败（基础镜像拉取）：failed to pull (exit 7)"},
		{&MicrosandboxImageError{Stage: "build", SubStage: "instruction", Reason: "RUN failed", ExitCode: 42, HasExitCode: true},
			"本地构建镜像失败（构建指令）：RUN failed (exit 42)"},
		{&MicrosandboxImageError{Stage: "build", SubStage: "instruction", Reason: "signal: killed", ExitCode: -1, HasExitCode: false},
			"本地构建镜像失败（构建指令）：signal: killed"},
		{&MicrosandboxImageError{Stage: "arch", ActualArch: "linux/amd64", TargetArch: "linux/arm64"},
			"Microsandbox 镜像架构不兼容：实际 linux/amd64，目标 linux/arm64"},
		{&MicrosandboxImageError{Stage: "arch"},
			"Microsandbox 镜像架构不兼容：实际 未知，目标 未知"},
		{&MicrosandboxImageError{Stage: "import", Reason: "load failed", ExitCode: 3, HasExitCode: true},
			"导入 Microsandbox 镜像失败：load failed (exit 3)"},
		{&MicrosandboxImageError{Stage: "cleanup", Reason: "docker busy"},
			"清理 Microsandbox 镜像临时产物失败：docker busy"},
	}
	for i, tc := range cases {
		if got := tc.err.Error(); got != tc.want {
			t.Fatalf("case %d Error() = %q, want %q", i, got, tc.want)
		}
	}
	canceled := &MicrosandboxImageError{Stage: "import", Reason: "x", cause: context.Canceled}
	if !errors.Is(canceled, context.Canceled) {
		t.Fatal("MicrosandboxImageError must unwrap cause for errors.Is(context.Canceled)")
	}
	wrappedExit := &MicrosandboxImageError{Stage: "import", Reason: "x", cause: exit7}
	if !errors.As(wrappedExit, new(*exec.ExitError)) {
		t.Fatal("errors.As must reach wrapped ExitError")
	}
}

func TestRedactMicrosandboxOutputAndEnv(t *testing.T) {
	input := strings.Join([]string{
		"url https://user:pass123@registry.example.com/repo.git",
		"auth Bearer eyJhbGciOiJIUzI1NiJ9.secret",
		"tokens ghp_abcdefghijklmnop123456 github_pat_11ABCDEFGHIJ and sk-abcdef1234567890ABCDEF",
		"kv token=topsecret123 password: hunter2 secret=abc12345 api_key=zzz999",
	}, "\n")
	got := redactMicrosandboxOutput(input)
	for _, secret := range []string{"pass123", "eyJhbGciOiJIUzI1NiJ9", "ghp_abcdefghijklmnop123456", "github_pat_11ABCDEFGHIJ", "sk-abcdef1234567890ABCDEF", "topsecret123", "hunter2", "abc12345", "zzz999"} {
		if strings.Contains(got, secret) {
			t.Fatalf("redaction leaked %q in %q", secret, got)
		}
	}
	// Bounds: at most 5 lines, <=300 runes per line, <=1200 total runes.
	long := strings.Repeat("line\n", 40) + strings.Repeat("x", 2000)
	red := redactMicrosandboxOutput(long)
	if n := strings.Count(strings.TrimSpace(red), "\n"); n > 4 {
		t.Fatalf("too many lines retained: %d", n+1)
	}
	if len([]rune(red)) > 1200 {
		t.Fatalf("total reason too long: %d runes", len([]rune(red)))
	}

	t.Setenv("PATH", "/custom/bin")
	t.Setenv("HOME", "/custom/home")
	t.Setenv("OPENAI_API_KEY", "sk-supersecretvalue")
	t.Setenv("GH_TOKEN", "ghp_supersecrettoken123")
	t.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")
	env := microsandboxCommandEnv(true)
	joined := strings.Join(env, "\n")
	for _, bad := range []string{"OPENAI_API_KEY", "GH_TOKEN", "sk-supersecretvalue", "ghp_supersecrettoken123"} {
		if strings.Contains(joined, bad) {
			t.Fatalf("whitelist env leaked %s in %v", bad, env)
		}
	}
	allowed := map[string]bool{"PATH": true, "HOME": true, "DOCKER_HOST": true, "DOCKER_CONTEXT": true, "DOCKER_CONFIG": true, "TMPDIR": true, "BUILDKIT_PROGRESS": true}
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !allowed[k] {
			t.Fatalf("unexpected env var %q in %v", k, env)
		}
	}
	nonBuild := microsandboxCommandEnv(false)
	if strings.Contains(strings.Join(nonBuild, "\n"), "BUILDKIT_PROGRESS") {
		t.Fatal("BUILDKIT_PROGRESS only set for docker build")
	}
}

func realExitError(t *testing.T, code int) *exec.ExitError {
	t.Helper()
	cmd := exec.Command("sh", "-c", "exit "+itoa(code))
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected ExitError for exit %d, got %v", code, err)
	}
	return exitErr
}

func domainDockerfile(content string, files map[string]string) domain.DockerfileDefinition {
	return domain.DockerfileDefinition{Content: content, Files: files}
}

func itoa(v int) string {
	return strconv.Itoa(v)
}

// --- Fake command runner & MicrosandboxImageConverter tests ---

type fakeCmdCall struct {
	Kind string // "Run" or "Output"
	Name string
	Args []string
	Env  []string
}

type fakeImageCommandRunner struct {
	mu              sync.Mutex
	calls           []fakeCmdCall
	dockerTags      map[string]string // tag -> imageID
	dockerPlatforms map[string]string // imageID -> os/arch
	msbImages       map[string]string // ref(with :latest) -> platform (os/arch)
	builtContexts   []map[string]string
	buildPlatforms  []string
	nextImageID     int
	buildPlatform   string // override platform returned by inspect for built tmp tags (defaults to --platform)

	onRun    func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (tail string, handled bool, err error)
	onOutput func(f *fakeImageCommandRunner, name string, args []string) (stdout, stderr string, handled bool, err error)
	// failDockerRmWith makes docker image rm fail with this output.
	failDockerRmWith string
	loadPlatform     string // platform recorded for loaded msb images (default linux/amd64)
	dockerRMs        []string
	msbRemoves       []string
}

func newFakeImageCommandRunner() *fakeImageCommandRunner {
	return &fakeImageCommandRunner{
		dockerTags:      map[string]string{},
		dockerPlatforms: map[string]string{},
		msbImages:       map[string]string{},
	}
}

func (f *fakeImageCommandRunner) Run(ctx context.Context, name string, args []string, env []string, opts procwatch.Options) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fakeCmdCall{Kind: "Run", Name: name, Args: append([]string(nil), args...), Env: append([]string(nil), env...)})
	f.mu.Unlock()
	if f.onRun != nil {
		tail, handled, err := f.onRun(ctx, f, name, args, opts)
		if handled {
			return tail, err
		}
	}
	switch {
	case name == "docker" && len(args) >= 1 && args[0] == "build":
		return f.defaultBuild(ctx, args, opts)
	case name == "docker" && len(args) >= 3 && args[0] == "save" && args[1] == "-o":
		if err := os.WriteFile(args[2], []byte("fake-image-tar"), 0o600); err != nil {
			return "", err
		}
		return "", nil
	case name == "msb" && len(args) >= 1 && args[0] == "load":
		tarPath := flagValue(args, "-i")
		if _, err := os.Stat(tarPath); err != nil {
			return "input tar missing", errors.New("load: input tar missing")
		}
		targetRef := canonicalMSBRef(flagValue(args, "-t"))
		f.mu.Lock()
		platform := f.msTargetPlatformFromArch()
		f.msbImages[targetRef] = platform
		f.mu.Unlock()
		return "", nil
	}
	return "", fmt.Errorf("unexpected fake Run command: %s %v", name, args)
}

func (f *fakeImageCommandRunner) defaultBuild(ctx context.Context, args []string, opts procwatch.Options) (string, error) {
	platform := flagValue(args, "--platform")
	tag := flagValue(args, "-t")
	ctxDir := args[len(args)-1]
	snapshot := map[string]string{}
	_ = filepath.WalkDir(ctxDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(ctxDir, p)
		if err == nil {
			b, rerr := os.ReadFile(p)
			if rerr == nil {
				snapshot[filepath.ToSlash(rel)] = string(b)
			}
		}
		return nil
	})
	for _, line := range []string{"#1 [internal] load build definition from Dockerfile", "#2 [internal] load metadata for docker.io/library/alpine:3.20", "#3 [1/2] FROM docker.io/library/alpine:3.20", "#4 [2/2] COPY app /app"} {
		if opts.OnLine != nil {
			opts.OnLine(line)
		}
	}
	f.mu.Lock()
	f.nextImageID++
	id := fmt.Sprintf("sha256:img%d", f.nextImageID)
	p := f.buildPlatform
	if p == "" {
		p = platform
	}
	f.dockerTags[tag] = id
	f.dockerPlatforms[id] = p
	f.builtContexts = append(f.builtContexts, snapshot)
	f.buildPlatforms = append(f.buildPlatforms, platform)
	f.mu.Unlock()
	return "", nil
}

func (f *fakeImageCommandRunner) msTargetPlatformFromArch() string {
	if f.loadPlatform != "" {
		return f.loadPlatform
	}
	return "linux/amd64"
}

func (f *fakeImageCommandRunner) Output(ctx context.Context, name string, args []string, env []string) (string, string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fakeCmdCall{Kind: "Output", Name: name, Args: append([]string(nil), args...), Env: append([]string(nil), env...)})
	f.mu.Unlock()
	if f.onOutput != nil {
		stdout, stderr, handled, err := f.onOutput(f, name, args)
		if handled {
			return stdout, stderr, err
		}
	}
	switch {
	case name == "docker" && len(args) >= 2 && args[0] == "image" && args[1] == "inspect":
		target := args[len(args)-1]
		f.mu.Lock()
		id, exists := f.dockerTags[target]
		if !exists {
			// maybe target is imageID
			for _, knownID := range f.dockerTags {
				if knownID == target {
					id, exists = knownID, true
				}
			}
		}
		platform := f.dockerPlatforms[id]
		f.mu.Unlock()
		if !exists {
			return "", "Error: No such image: " + target, realExitErrCode1
		}
		format := flagValue(args, "--format")
		if format == "{{.Os}}/{{.Architecture}}" {
			return strings.TrimSpace(platform), "", nil
		}
		return id, "", nil
	case name == "docker" && len(args) >= 2 && args[0] == "image" && args[1] == "rm":
		tag := args[len(args)-1]
		if f.failDockerRmWith != "" {
			return "", f.failDockerRmWith, realExitErrCode1
		}
		f.mu.Lock()
		f.dockerRMs = append(f.dockerRMs, tag)
		_, ok := f.dockerTags[tag]
		delete(f.dockerTags, tag) // untag only this tag, like docker image rm <tag>
		f.mu.Unlock()
		if !ok {
			return "", "Error: No such image: " + tag, realExitErrCode1
		}
		return tag + "\n", "", nil
	case name == "msb" && len(args) >= 3 && args[0] == "image" && args[1] == "list":
		f.mu.Lock()
		refs := make([]string, 0, len(f.msbImages))
		for ref := range f.msbImages {
			refs = append(refs, ref)
		}
		f.mu.Unlock()
		b, _ := json.Marshal(refs)
		return string(b), "", nil
	case name == "msb" && len(args) >= 3 && args[0] == "image" && args[1] == "inspect":
		ref := canonicalMSBRef(args[2])
		f.mu.Lock()
		platform, ok := f.msbImages[ref]
		f.mu.Unlock()
		if !ok {
			return "", "image not found", realExitErrCode1
		}
		parts := strings.Split(platform, "/")
		return fmt.Sprintf(`{"architecture":%q,"os":%q}`, parts[len(parts)-1], parts[0]), "", nil
	case name == "msb" && len(args) >= 2 && args[0] == "image" && args[1] == "remove":
		ref := canonicalMSBRef(args[len(args)-1])
		f.mu.Lock()
		f.msbRemoves = append(f.msbRemoves, ref)
		_, ok := f.msbImages[ref]
		delete(f.msbImages, ref)
		f.mu.Unlock()
		if !ok {
			return "", "no such image", realExitErrCode1
		}
		return "", "", nil
	}
	return "", "", fmt.Errorf("unexpected fake Output command: %s %v", name, args)
}

var realExitErrCode1 = func() *exec.ExitError {
	err := exec.Command("sh", "-c", "exit 1").Run()
	return err.(*exec.ExitError)
}()

func canonicalMSBRef(ref string) string {
	if !strings.Contains(ref[strings.LastIndex(ref, "/")+1:], ":") {
		return ref + ":latest"
	}
	return ref
}

func flagValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func (f *fakeImageCommandRunner) callCount(name string, prefixArgs ...string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Name != name || len(c.Args) < len(prefixArgs) {
			continue
		}
		match := true
		for i := range prefixArgs {
			if c.Args[i] != prefixArgs[i] {
				match = false
				break
			}
		}
		if match {
			n++
		}
	}
	return n
}

func (f *fakeImageCommandRunner) allCalls() []fakeCmdCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeCmdCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeImageCommandRunner) indexOfCall(pred func(fakeCmdCall) bool) int {
	for i, c := range f.allCalls() {
		if pred(c) {
			return i
		}
	}
	return -1
}

func TestMicrosandboxConverterSuccessCleansAndIndependentlyResolves(t *testing.T) {
	fake := newFakeImageCommandRunner()
	stateRoot := t.TempDir()
	workDir := filepath.Join(stateRoot, "build-0123456789abcdef0123456789abcdef")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tmpRef := "agentflow-msb-tmp-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa:latest"
	fake.dockerTags[tmpRef] = "sha256:abc"
	fake.dockerPlatforms["sha256:abc"] = "linux/amd64"

	var progress []domain.WorkspaceImageBuildProgress
	ctx := WithDockerBuildProgress(context.Background(), func(p domain.WorkspaceImageBuildProgress) {
		progress = append(progress, p)
	})
	c := &microsandboxImageConverter{
		stateRoot: stateRoot, runner: fake,
		targetRef: "agentflow-msb-img-11111111111111111111111111111111:latest", targetPlatform: "linux/amd64",
	}
	if err := c.convert(ctx, tmpRef, workDir); err != nil {
		t.Fatalf("convert failed: %v", err)
	}
	// Intermediate tag removed and context/tar directory gone before return.
	if _, ok := fake.dockerTags[tmpRef]; ok {
		t.Fatal("temporary Docker tag still exists")
	}
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		t.Fatalf("WorkDir not removed: %v", err)
	}
	// Order: load < docker image rm <tmpRef> < independent msb list/inspect after cleanup.
	rmIdx := fake.indexOfCall(func(c fakeCmdCall) bool {
		return c.Name == "docker" && len(c.Args) == 3 && c.Args[0] == "image" && c.Args[1] == "rm" && c.Args[2] == tmpRef
	})
	loadIdx := fake.indexOfCall(func(c fakeCmdCall) bool { return c.Name == "msb" && c.Args[0] == "load" })
	calls := fake.allCalls()
	independentListIdx := -1
	for i := rmIdx + 1; i < len(calls); i++ {
		if calls[i].Name == "msb" && len(calls[i].Args) >= 2 && calls[i].Args[0] == "image" && calls[i].Args[1] == "list" {
			independentListIdx = i
			break
		}
	}
	if rmIdx < 0 || loadIdx < 0 || rmIdx <= loadIdx || independentListIdx <= rmIdx {
		t.Fatalf("bad call order: load=%d rm=%d independentList=%d", loadIdx, rmIdx, independentListIdx)
	}
	if got := fake.callCount("docker", "image", "rm"); got != 1 {
		t.Fatalf("intermediate cleanup must run exactly once on success, got %d docker image rm calls", got)
	}
	// Never -f on rm, never --local/--remote on msb image list, inspect only after list hit.
	lastListIdx := -1
	for i, call := range fake.allCalls() {
		joined := strings.Join(call.Args, " ")
		if call.Name == "msb" && strings.Contains(joined, "image inspect") {
			if lastListIdx < 0 {
				t.Fatalf("inspect before any list: %v", call.Args)
			}
		}
		if call.Name == "msb" && strings.Contains(joined, "image list") {
			if slices.Contains(call.Args, "--local") || slices.Contains(call.Args, "--remote") {
				t.Fatalf("forbidden flag in %v", call.Args)
			}
			lastListIdx = i
		}
		for _, a := range call.Args {
			if a == "-f" || a == "--force" || a == "prune" || a == "--build-arg" {
				t.Fatalf("forbidden argument %q in %s %v", a, call.Name, call.Args)
			}
		}
	}
	if len(progress) == 0 || progress[0].Step != "导入 Microsandbox 镜像" || progress[0].Tool != MSBProgressTool {
		t.Fatalf("unexpected converter progress: %+v", progress)
	}
}

func TestMicrosandboxConverterArchMismatchSkipsLoadAndCleansTag(t *testing.T) {
	fake := newFakeImageCommandRunner()
	workDir := filepath.Join(t.TempDir(), "build-0123456789abcdef0123456789abcdef")
	os.MkdirAll(workDir, 0o700)
	tmp := "agentflow-msb-tmp-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb:latest"
	fake.dockerTags[tmp] = "sha256:x86"
	fake.dockerPlatforms["sha256:x86"] = "linux/amd64"
	c := &microsandboxImageConverter{
		stateRoot: filepath.Dir(workDir), runner: fake,
		targetRef: "agentflow-msb-img-22222222222222222222222222222222:latest", targetPlatform: "linux/arm64",
	}
	err := c.convert(context.Background(), tmp, workDir)
	if err == nil {
		t.Fatal("expected arch failure, got nil error")
	}
	var imgErr *MicrosandboxImageError
	if !errors.As(err, &imgErr) || imgErr.Stage != "arch" {
		t.Fatalf("expected Stage=arch, got %T %v", err, err)
	}
	if !strings.Contains(err.Error(), "linux/amd64") || !strings.Contains(err.Error(), "linux/arm64") {
		t.Fatalf("arch error must show actual and target arch: %s", err.Error())
	}
	if fake.callCount("msb", "load") != 0 || fake.callCount("docker", "save") != 0 {
		t.Fatal("arch mismatch must not call docker save or msb load")
	}
	if _, ok := fake.dockerTags[tmp]; ok {
		t.Fatal("intermediate tag must be cleaned on arch failure")
	}
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		t.Fatalf("WorkDir must be removed: %v", err)
	}
	if got := fake.callCount("docker", "image", "rm"); got != 1 {
		t.Fatalf("intermediate cleanup must run exactly once on arch failure, got %d", got)
	}
}

func TestMicrosandboxConverterLoadFailureCleansPartialTargetAndIntermediate(t *testing.T) {
	fake := newFakeImageCommandRunner()
	workDir := filepath.Join(t.TempDir(), "build-0123456789abcdef0123456789abcdef")
	os.MkdirAll(workDir, 0o700)
	tmp := "agentflow-msb-tmp-cccccccccccccccccccccccccccccccc:latest"
	fake.dockerTags[tmp] = "sha256:1"
	fake.dockerPlatforms["sha256:1"] = "linux/amd64"
	target := "agentflow-msb-img-33333333333333333333333333333333:latest"
	exit3 := realExitError(t, 3)
	fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
		if name == "msb" && args[0] == "load" {
			// Simulate partially written tag left behind by failed load.
			f.mu.Lock()
			f.msbImages[canonicalMSBRef(flagValue(args, "-t"))] = "linux/amd64"
			f.mu.Unlock()
			return "load error: token=tokensecret999 manifest invalid", true, exit3
		}
		return "", false, nil
	}
	c := &microsandboxImageConverter{stateRoot: filepath.Dir(workDir), runner: fake, targetRef: target, targetPlatform: "linux/amd64"}
	err := c.convert(context.Background(), tmp, workDir)
	var imgErr *MicrosandboxImageError
	if !errors.As(err, &imgErr) || imgErr.Stage != msbImageStageImport {
		t.Fatalf("expected Stage=import, got %v", err)
	}
	if !strings.Contains(err.Error(), "(exit 3)") || strings.Count(err.Error(), "(exit ") != 1 {
		t.Fatalf("expected single exit code: %s", err.Error())
	}
	if strings.Contains(err.Error(), "tokensecret999") {
		t.Fatalf("secret leaked in error: %s", err.Error())
	}
	// Partial target removed via guarded msb image remove (no -f), intermediate untagged.
	if _, ok := fake.msbImages[target]; ok {
		t.Fatal("partial target tag must be removed after failed import")
	}
	if _, ok := fake.dockerTags[tmp]; ok {
		t.Fatal("intermediate Docker tag must be removed")
	}
	if fake.callCount("msb", "image", "remove") == 0 {
		t.Fatal("expected msb image remove for partial load")
	}
	if got := fake.callCount("docker", "image", "rm"); got != 1 {
		t.Fatalf("intermediate cleanup must run exactly once on load failure, got %d", got)
	}
}

func TestMicrosandboxConverterCleanupErrorNotReportedAsSuccess(t *testing.T) {
	fake := newFakeImageCommandRunner()
	fake.failDockerRmWith = "Error response from daemon: image is being used"
	workDir := filepath.Join(t.TempDir(), "build-0123456789abcdef0123456789abcdef")
	os.MkdirAll(workDir, 0o700)
	tmp := "agentflow-msb-tmp-dddddddddddddddddddddddddddddddd:latest"
	fake.dockerTags[tmp] = "sha256:1"
	fake.dockerPlatforms["sha256:1"] = "linux/amd64"
	target := "agentflow-msb-img-44444444444444444444444444444444:latest"
	c := &microsandboxImageConverter{stateRoot: filepath.Dir(workDir), runner: fake, targetRef: target, targetPlatform: "linux/amd64"}
	err := c.convert(context.Background(), tmp, workDir)
	var imgErr *MicrosandboxImageError
	if !errors.As(err, &imgErr) || imgErr.Stage != msbImageStageCleanup {
		t.Fatalf("expected Stage=cleanup error, got %v", err)
	}
	if got := fake.callCount("docker", "image", "rm"); got != 1 {
		t.Fatalf("failed cleanup must not be retried by another backstop, got %d docker image rm calls", got)
	}
	// Step 4 verified target stays in local msb runtime (not removed on Docker cleanup failure).
	if _, ok := fake.msbImages[target]; !ok {
		t.Fatal("verified target must be kept when Docker intermediate cleanup fails")
	}
}

func TestMicrosandboxVerifierListAndInspectContract(t *testing.T) {
	fake := newFakeImageCommandRunner()
	target := "agentflow-msb-img-55555555555555555555555555555555:latest"
	// Not in list -> inspect must never be called.
	_, _, err := (&msbLocalVerifier{cmd: fake}).verify(context.Background(), target, "linux/amd64")
	if err == nil {
		t.Fatal("expected not-found error")
	}
	if fake.callCount("msb", "image", "inspect") != 0 {
		t.Fatal("inspect must not run before list confirms local presence")
	}
	// Present in list without :latest in list entry, inspect returns x86_64 alias.
	delete(fake.msbImages, target)
	fake.msbImages[strings.TrimSuffix(target, ":latest")] = "linux/amd64"
	// Custom list returns {"images":[{"ref":"...:latest"}]} object form.
	fake.onOutput = func(f *fakeImageCommandRunner, name string, args []string) (string, string, bool, error) {
		if name == "msb" && args[1] == "list" {
			return `{"images":[{"ref":` + strconv.Quote(target) + `}]}`, "", true, nil
		}
		if name == "msb" && args[1] == "inspect" {
			return `{"Architecture":"x86_64","Os":"linux"}`, "", true, nil
		}
		return "", "", false, nil
	}
	if _, mismatch, err := (&msbLocalVerifier{cmd: fake}).verify(context.Background(), target, "linux/amd64"); err != nil || mismatch {
		t.Fatalf("expected verify pass, got mismatch=%v err=%v", mismatch, err)
	}
	// Arch mismatch via inspect.
	fake.onOutput = func(f *fakeImageCommandRunner, name string, args []string) (string, string, bool, error) {
		if name == "msb" && args[1] == "list" {
			return `["` + target + `"]`, "", true, nil
		}
		if name == "msb" && args[1] == "inspect" {
			return `{"arch":"aarch64","os":"linux"}`, "", true, nil
		}
		return "", "", false, nil
	}
	actual, mismatch, err := (&msbLocalVerifier{cmd: fake}).verify(context.Background(), target, "linux/amd64")

	if !mismatch || actual != "linux/arm64" {
		t.Fatalf("expected arch mismatch linux/arm64, got actual=%q mismatch=%v err=%v", actual, mismatch, err)
	}
}

func TestDockerBranchAcquireReturnsOriginalPresetReferenceAC21(t *testing.T) {
	binDir := t.TempDir()
	logFile := filepath.Join(binDir, "argv.log")
	dockerScript := `#!/bin/sh
echo "docker $@" >> ` + shellQuote(logFile) + `
if [ "$1" = "image" ] && [ "$2" = "inspect" ]; then
  exit 0
fi
exit 1
`
	msbScript := `#!/bin/sh
echo "msb $@" >> ` + shellQuote(logFile) + `
exit 99
`
	os.WriteFile(filepath.Join(binDir, "docker"), []byte(dockerScript), 0o755)
	os.WriteFile(filepath.Join(binDir, "msb"), []byte(msbScript), 0o755)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AGENTFLOW_ISOLATED_IMAGE", "preloaded-isolated:keep")

	// Production Docker path acquires through Manager.imageCache directly (Q11/D2):
	// original preset reference, no tmp tag conversion and no Microsandbox import.
	m := NewManager(t.TempDir())
	image, release, err := m.imageCache.acquire(context.Background(), t.TempDir(), domain.DockerfileDefinition{Content: IsolatedDockerfile})
	if release != nil {
		defer release()
	}
	if err != nil || image != "preloaded-isolated:keep" {
		t.Fatalf("Docker branch must return original preset reference: %q %v", image, err)
	}
	raw, _ := os.ReadFile(logFile)
	logText := string(raw)
	if strings.Contains(logText, "build") || strings.Contains(logText, "save") || strings.Contains(logText, "msb ") || strings.Contains(logText, "msb-") {
		t.Fatalf("Docker branch must not build extra tmp tags or import via msb: %s", logText)
	}
}

func TestMicrosandboxConverterLoadArchMismatchTextNormalized(t *testing.T) {
	fake := newFakeImageCommandRunner()
	workDir := filepath.Join(t.TempDir(), "build-0123456789abcdef0123456789abcdef")
	os.MkdirAll(workDir, 0o700)
	tmp := "agentflow-msb-tmp-eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee:latest"
	fake.dockerTags[tmp] = "sha256:1"
	fake.dockerPlatforms["sha256:1"] = "linux/arm64"
	exit1 := realExitError(t, 1)
	fake.onRun = func(ctx context.Context, f *fakeImageCommandRunner, name string, args []string, opts procwatch.Options) (string, bool, error) {
		if name == "msb" && args[0] == "load" {
			return "image architecture amd64 does not match host arm64 platform", true, exit1
		}
		return "", false, nil
	}
	c := &microsandboxImageConverter{stateRoot: filepath.Dir(workDir), runner: fake, targetRef: "agentflow-msb-img-66666666666666666666666666666666:latest", targetPlatform: "linux/arm64"}
	err := c.convert(context.Background(), tmp, workDir)
	var imgErr *MicrosandboxImageError
	if !errors.As(err, &imgErr) || imgErr.Stage != msbImageStageArch || !strings.Contains(err.Error(), "amd64") {
		t.Fatalf("expected msb load arch mismatch mapped to Stage=arch, got %v", err)
	}
}
