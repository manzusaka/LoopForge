package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentflow/internal/domain"
)

// installFakeMSB writes a fake msb CLI on PATH that logs every argv line to
// MSB_LOG and fails or succeeds per MSB_* controls.
func installFakeMSB(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "msb.log")
	script := filepath.Join(bin, "msb")
	content := `#!/bin/sh
echo "$@" >> "$MSB_LOG"
case "$1" in
  inspect) if [ "$MSB_INSPECT" = "exists" ]; then printf '%s' "$MSB_INSPECT_JSON"; else echo "sandbox not found" >&2; exit 1; fi ;;
  image)
    case "$2" in
      inspect) [ "$MSB_IMAGE" = "preset" ] || { echo "image not found" >&2; exit 1; } ;;
      list) [ "$MSB_LIST_FAIL" = "1" ] && { echo "catalog ancestor / permits path substitution" >&2; exit 1; } ;;
    esac ;;
  create) [ "$MSB_CREATE_FAIL" = "1" ] && { echo "$MSB_CREATE_STDERR" >&2; exit 1; } ;;
  exec) [ "$MSB_EXEC_FAIL" = "1" ] && { echo "exec failed" >&2; exit 1; }
     [ -n "$MSB_GUEST_CLI" ] && echo "$MSB_GUEST_CLI"
     ;;
esac
exit 0
`
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MSB_LOG", log)
	t.Setenv("MSB_IMAGE", "preset")
	t.Setenv("MSB_INSPECT", "missing")
	msbBinary = syncOnceValuePath(script)
	t.Cleanup(func() { msbBinary = syncOnceValuePath("msb") })
	return log
}

func syncOnceValuePath(path string) func() (string, error) {
	var once struct {
		done  bool
		value string
		mu    sync.Mutex
	}
	return func() (string, error) {
		once.mu.Lock()
		defer once.mu.Unlock()
		if !once.done {
			once.done, once.value = true, path
		}
		return once.value, nil
	}
}

func msbLogLines(t *testing.T, log string) []string {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func usePassingReadinessLoop(t *testing.T) {
	t.Helper()
	old := defaultReadinessLoop
	defaultReadinessLoop = newTestReadinessLoop()
	t.Cleanup(func() { defaultReadinessLoop = old })
}

func useFailingReadinessLoop(t *testing.T, key, reason string) {
	t.Helper()
	old := defaultReadinessLoop
	loop := newTestReadinessLoop()
	loop.probes[key] = func(ctx context.Context) domain.MicrosandboxCheck {
		return domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFailed, Reason: reason}
	}
	defaultReadinessLoop = loop
	t.Cleanup(func() { defaultReadinessLoop = old })
}

func testMSBProfile() (domain.SandboxProfile, domain.DockerfileDefinition) {
	profile := domain.SandboxProfile{ID: "msb-test", Name: "msb-test", Driver: domain.SandboxDriverMicrosandbox}
	dockerfile := domain.DockerfileDefinition{ID: "df", Content: "FROM python:3.12-slim\n"}
	return profile, dockerfile
}

func TestCreateMicrosandboxGatesOnReadinessBeforeAnyVM(t *testing.T) {
	log := installFakeMSB(t)
	useFailingReadinessLoop(t, domain.MicrosandboxCheckRuntime, "msb image list 执行失败")
	profile, dockerfile := testMSBProfile()
	_, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err == nil {
		t.Fatal("a failing readiness report must reject the sandbox")
	}
	var notReady ErrMicrosandboxNotReady
	if !asErr(err, &notReady) {
		t.Fatalf("error %v is not ErrMicrosandboxNotReady", err)
	}
	if lines := msbLogLines(t, log); len(lines) != 0 {
		t.Fatalf("no msb call may happen before the gate passes, got %v", lines)
	}
}

func TestMSBSandboxCreateArgvCarriesManagedIdentity(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	workspace := t.TempDir()
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1/node-a", workspace, profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	msb := sandbox.(*msbSandbox)
	msb.msbBin = "msb"
	if _, err := sandbox.Exec(context.Background(), CommandSpec{Argv: []string{"pwd"}}, nil); err != nil {
		t.Fatal(err)
	}
	lines := msbLogLines(t, log)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "agentflow-msb-run-1node-a") {
		t.Fatalf("instance name must be dedicated and safe: %s", joined)
	}
	if !strings.Contains(joined, "--label agentflow.managed=true") ||
		!strings.Contains(joined, "--label agentflow.sandbox=run-1node-a") {
		t.Fatalf("create must carry managed labels: %s", joined)
	}
	if !strings.Contains(joined, "--mount-dir "+workspace+":/workspace") {
		t.Fatalf("create must mount the task workspace: %s", joined)
	}
	if strings.Contains(joined, " list ") || strings.Contains(joined, "list\n") {
		t.Fatalf("the driver must never call msb list: %s", joined)
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "create") && strings.Contains(line, "image") && strings.Contains(line, "list") {
			t.Fatalf("create must not list images: %s", line)
		}
	}
	var createLine string
	for _, line := range lines {
		if strings.HasPrefix(line, "create") {
			createLine = line
		}
	}
	if !strings.Contains(createLine, "--security restricted") ||
		!strings.Contains(createLine, "--deployment-profile multi-tenant") {
		t.Fatalf("restricted security profile required: %s", createLine)
	}
	if !strings.Contains(createLine, "agentflow/") {
		t.Fatalf("create must use the imported image tag: %s", createLine)
	}
}

// FR-002 isolation boundary: no host port publishing at all. The driver runs
// `msb create --deployment-profile multi-tenant`, where `-p` mappings never
// open host ports, so the create argv must not carry any `-p` flag and each
// VM keeps its ports inside its own network namespace.
func TestMSBSandboxCreatePublishesNoHostPorts(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	first, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	second, err := createMicrosandbox(context.Background(), "run-2", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := first.Exec(ctx, CommandSpec{Argv: []string{"pwd"}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Exec(ctx, CommandSpec{Argv: []string{"pwd"}}, nil); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(msbLogLines(t, log), "\n")
	if strings.Contains(joined, " -p ") {
		t.Fatalf("Microsandbox sandboxes must not publish host ports (multi-tenant profile ignores -p): %s", joined)
	}
	if !strings.Contains(joined, "--deployment-profile multi-tenant") {
		t.Fatalf("create must keep the multi-tenant deployment profile: %s", joined)
	}
}

func TestMSBSecretsNeverAppearInArgv(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	secret := "super-secret-token-value"
	command := CommandSpec{Argv: []string{"claude", "--print"}}
	command.projectCredentialEnv = map[string]string{"ANTHROPIC_API_KEY": secret}
	command.credentialEnvKeys = []string{"ANTHROPIC_API_KEY"}
	if _, err := sandbox.Exec(context.Background(), command, nil); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(msbLogLines(t, log), "\n")
	if strings.Contains(joined, secret) {
		t.Fatalf("secret value leaked into argv: %s", joined)
	}
	if !strings.Contains(joined, "copy") || !strings.Contains(joined, msbSecretsMount) {
		t.Fatalf("secrets must travel through the tmpfs copy channel: %s", joined)
	}
	// The secrets launcher must never push the secret file into $0: the
	// command name after shift is the real argv[0], not the file path.
	if !strings.Contains(joined, "msb-secret-launch") {
		t.Fatalf("secrets wrapper must reserve $0 for the launcher name: %s", joined)
	}
}

// TestMSBSecretsLaunchScriptActuallyExecutesCommand runs the exact composed
// secrets-launcher argv with the host shell: the script must source the file
// at $1, delete it from the tmpfs, and exec the original command with the
// secret exported — none of which a pure argv recorder can prove.
func TestMSBSecretsLaunchScriptActuallyExecutesCommand(t *testing.T) {
	dir := t.TempDir()
	guestFile := filepath.Join(dir, "secrets.env")
	// stageSecrets writes the key as a bare identifier and quotes only the
	// value; a quoted key would not source as an assignment.
	if err := os.WriteFile(guestFile, []byte("MSB_TEST_SECRET=value123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(dir, "out")
	argv := msbSecretsArgv(guestFile, []string{"sh", "-c", `printf '%s' "$MSB_TEST_SECRET" > "` + outFile + `"`})
	cmd := exec.Command(argv[0], argv[1:]...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("secrets launcher failed: %v: %s", err, output)
	}
	content, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "value123" {
		t.Fatalf("command must see the secret variable, got %q (argv: %v)", content, argv)
	}
	for _, item := range argv {
		if strings.Contains(item, "value123") {
			t.Fatal("secret value leaked into the exec argv")
		}
	}
	if _, err := os.Stat(guestFile); !os.IsNotExist(err) {
		t.Fatalf("the tmpfs secret file must be removed after sourcing, stat err=%v", err)
	}
}

func TestMSBCloseOnlyTouchesItsOwnName(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := sandbox.Exec(ctx, CommandSpec{Argv: []string{"pwd"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := sandbox.Close(ctx); err != nil {
		t.Fatal(err)
	}
	lines := msbLogLines(t, log)
	for _, line := range lines {
		if strings.Contains(line, " list") || strings.Contains(line, "prune") {
			t.Fatalf("Close must never batch-clean through list/prune: %s", line)
		}
	}
	var stop, rm bool
	for _, line := range lines {
		if strings.HasPrefix(line, "stop agentflow-msb-run-1") {
			stop = true
		}
		if strings.HasPrefix(line, "rm agentflow-msb-run-1") {
			rm = true
		}
	}
	if !stop || !rm {
		t.Fatalf("Close must stop and remove its own instance: %v", lines)
	}
}

func TestMSBCreateResourceExhaustionIsTyped(t *testing.T) {
	installFakeMSB(t)
	usePassingReadinessLoop(t)
	t.Setenv("MSB_CREATE_FAIL", "1")
	t.Setenv("MSB_CREATE_STDERR", "error: failed to reserve memory: cannot allocate 2048 MiB for the sandbox")
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	_, execErr := sandbox.Exec(context.Background(), CommandSpec{Argv: []string{"pwd"}}, nil)
	var exhausted ErrSandboxResourcesExhausted
	if !errors.As(execErr, &exhausted) {
		t.Fatalf("msb create OOM must map to ErrSandboxResourcesExhausted, got %v", execErr)
	}
	if exhausted.AvailableMiB <= 0 {
		t.Fatal("the error must read the host memory headroom")
	}
}

// TestMSBRefusesForeignSameNameInstance: a same-name instance without the
// platform's managed labels is never taken over.
func TestMSBRefusesForeignSameNameInstance(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	t.Setenv("MSB_INSPECT", "exists")
	t.Setenv("MSB_INSPECT_JSON", `{"labels":{"other":"1"}}`)
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sandbox.Exec(context.Background(), CommandSpec{Argv: []string{"pwd"}}, nil); err == nil || !strings.Contains(err.Error(), "受管标签") {
		t.Fatalf("a foreign same-name instance must be refused, got %v", err)
	}
	for _, line := range msbLogLines(t, log) {
		if strings.HasPrefix(line, "create") || strings.HasPrefix(line, "stop") || strings.HasPrefix(line, "rm") {
			t.Fatalf("a foreign instance must not be created, stopped or removed: %s", line)
		}
	}
}

// TestMSBCloseCleansPartiallyCreatedInstance: a create that failed after the
// VM may exist must still be stop+rm'ed by Close.
func TestMSBCloseCleansPartiallyCreatedInstance(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	t.Setenv("MSB_CREATE_FAIL", "1")
	t.Setenv("MSB_CREATE_STDERR", "error: internal error after create")
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sandbox.Exec(context.Background(), CommandSpec{Argv: []string{"pwd"}}, nil); err == nil {
		t.Fatal("the failing create must surface")
	}
	if err := sandbox.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	var stop, rm bool
	for _, line := range msbLogLines(t, log) {
		if strings.HasPrefix(line, "stop agentflow-msb-run-1") {
			stop = true
		}
		if strings.HasPrefix(line, "rm agentflow-msb-run-1") {
			rm = true
		}
	}
	if !stop || !rm {
		t.Fatalf("Close must clean up after a failed create: %v", msbLogLines(t, log))
	}
}

func TestMSBDriverResolvesFromProfile(t *testing.T) {
	installFakeMSB(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	sandbox, err := OpenRemoteSandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, SandboxResources{Dockerfile: dockerfile})
	if err != nil {
		t.Fatal(err)
	}
	msb, ok := sandbox.(*msbSandbox)
	if !ok {
		t.Fatalf("OpenRemoteSandbox returned %T, want *msbSandbox", sandbox)
	}
	if msb.Driver() != domain.SandboxDriverMicrosandbox {
		t.Fatalf("driver=%q, want microsandbox", msb.Driver())
	}
}

func TestMSBSandboxClosedBeforeStartIsNoop(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	if err := sandbox.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lines := msbLogLines(t, log); len(lines) != 0 {
		t.Fatalf("Close before first Exec must not touch the runtime: %v", lines)
	}
}

// installFakeMSBCopying writes a fake msb CLI whose `copy` really copies the
// host file into a simulated guest tmpfs rooted at MSB_GUEST_ROOT, so tests
// can exercise the staged-secret path end to end (stage → source → rm).
func installFakeMSBCopying(t *testing.T) (string, string) {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "msb.log")
	guestRoot := filepath.Join(t.TempDir(), "guest")
	script := filepath.Join(bin, "msb")
	content := `#!/bin/sh
echo "$@" >> "$MSB_LOG"
case "$1" in
  inspect) if [ "$MSB_INSPECT" = "exists" ]; then printf '%s' "$MSB_INSPECT_JSON"; else echo "sandbox not found" >&2; exit 1; fi ;;
  image)
    case "$2" in
      inspect) [ "$MSB_IMAGE" = "preset" ] || { echo "image not found" >&2; exit 1; } ;;
      list) ;;
    esac ;;
  create) ;;
  copy)
    src="$2"
    guest="$MSB_GUEST_ROOT${3#*:}"
    mkdir -p "$(dirname "$guest")"
    cat "$src" > "$guest"
    ;;
esac
exit 0
`
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MSB_LOG", log)
	t.Setenv("MSB_GUEST_ROOT", guestRoot)
	msbBinary = syncOnceValuePath(script)
	t.Cleanup(func() { msbBinary = syncOnceValuePath("msb") })
	return log, guestRoot
}

// fakeGuestPath maps a guest path reported by stageSecrets onto the simulated
// tmpfs the copying fake msb maintains.
func fakeGuestPath(guestRoot, guestPath string) string {
	return filepath.Join(guestRoot, filepath.FromSlash(strings.TrimPrefix(guestPath, "/")))
}

// R4 regression: stageSecrets on a shared sandbox must give every concurrent
// Exec its own guest file. A fixed name would let two racing execs overwrite
// or delete each other's staged secret file inside the shared tmpfs.
func TestMSBStageSecretsGuestPathsAreUniquePerExec(t *testing.T) {
	_, _ = installFakeMSBCopying(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	s := sandbox.(*msbSandbox)
	ctx := context.Background()
	pathA, cleanupA, err := s.stageSecrets(ctx, mustMSBBinary(t), map[string]string{"API_KEY": "secretA"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupA()
	pathB, cleanupB, err := s.stageSecrets(ctx, mustMSBBinary(t), map[string]string{"API_KEY": "secretB"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupB()
	if pathA == pathB {
		t.Fatalf("concurrent execs must not share one guest secret path: %s", pathA)
	}
}

// R4 regression: two interleaved Execs carrying different secrets must each
// source their own staged file — no cross-leak, no silently missing secret.
// The scripts run against the simulated guest tmpfs of the copying fake msb.
func TestMSBInterleavedSecretStagesStayIsolated(t *testing.T) {
	_, guestRoot := installFakeMSBCopying(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	s := sandbox.(*msbSandbox)
	ctx := context.Background()

	const rounds = 8
	var wg sync.WaitGroup
	results := make([]string, rounds)
	errs := make([]error, rounds)
	for i := 0; i < rounds; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			secret := fmt.Sprintf("secret-%d", i)
			guestPath, cleanup, err := s.stageSecrets(ctx, mustMSBBinary(t), map[string]string{"MSB_TEST_SECRET": secret})
			if err != nil {
				errs[i] = err
				return
			}
			defer cleanup()
			outFile := filepath.Join(t.TempDir(), "out")
			// Inside the VM $1 is the guest path; the fake tmpfs mirrors it.
			argv := msbSecretsArgv(fakeGuestPath(guestRoot, guestPath), []string{"sh", "-c",
				`printf '%s' "$MSB_TEST_SECRET" > "` + outFile + `"`})
			cmd := exec.Command(argv[0], argv[1:]...)
			if output, err := cmd.CombinedOutput(); err != nil {
				errs[i] = fmt.Errorf("round %d: %v: %s", i, err, output)
				return
			}
			content, err := os.ReadFile(outFile)
			if err != nil {
				errs[i] = err
				return
			}
			results[i] = string(content)
		}(i)
	}
	wg.Wait()
	for i := 0; i < rounds; i++ {
		if errs[i] != nil {
			t.Fatalf("round %d failed: %v", i, errs[i])
		}
		if want := fmt.Sprintf("secret-%d", i); results[i] != want {
			t.Fatalf("round %d saw %q, want its own secret %q", i, results[i], want)
		}
	}
}

// The secrets launcher fails closed: when the staged file is missing (broken
// tmpfs, lost copy), the command must not run silently without credentials.
func TestMSBSecretsLaunchFailsClosedOnMissingFile(t *testing.T) {
	dir := t.TempDir()
	argv := msbSecretsArgv(filepath.Join(dir, "does-not-exist.env"), []string{"sh", "-c", "echo should-not-run"})
	cmd := exec.Command(argv[0], argv[1:]...)
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("a missing secret file must fail the launcher, output: %s", output)
	}
	if !strings.Contains(string(output), "secret file is missing") {
		t.Fatalf("failure must explain the missing secret file: %s", output)
	}
	if _, err := os.Stat(filepath.Join(dir, "should-not-run")); err == nil {
		t.Fatal("the wrapped command must not have executed")
	}
}

// mustMSBBinary returns the fake msb path the environment pinned, failing the
// test when it cannot be resolved.
func mustMSBBinary(t *testing.T) string {
	t.Helper()
	binary, err := msbBinary()
	if err != nil {
		t.Fatalf("fake msb binary: %v", err)
	}
	return binary
}

// R6-M-8: a network-isolated command (evolution replay gates) must fail
// closed on the Microsandbox driver exactly like the local/process drivers:
// the VM either has full network or none, so silently running the command
// with the VM's normal network would break the isolation contract.
func TestMSBExecRejectsNetworkIsolatedCommand(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	_, err = sandbox.Exec(context.Background(), CommandSpec{Argv: []string{"sh", "-c", "curl example.invalid"}, NetworkIsolated: true}, nil)
	if err == nil {
		t.Fatal("network-isolated commands must fail closed on the Microsandbox driver")
	}
	if !strings.Contains(err.Error(), "网络隔离命令执行需要非特权 Docker 沙箱") {
		t.Fatalf("unexpected error: %v", err)
	}
	if !errors.Is(err, ErrProcessNotStarted) {
		t.Fatalf("error must be a process-not-started failure: %v", err)
	}
	if lines := msbLogLines(t, log); len(lines) != 0 {
		t.Fatalf("a rejected command must not create any VM, got %v", lines)
	}
}

// R6-M-4: the exec wrapper must cd to the per-command guest workdir instead
// of the hardcoded /workspace, so -w and the actual cwd agree for WorkingDir
// paths under workspace subdirectories.
func TestMSBExecWorkdirWrapperMatchesGuestPath(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	workspace := t.TempDir()
	sub := filepath.Join(workspace, "subrepo")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", workspace, profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sandbox.Exec(context.Background(), CommandSpec{Argv: []string{"pwd"}, WorkingDir: sub}, nil); err != nil {
		t.Fatal(err)
	}
	var execLine string
	for _, line := range msbLogLines(t, log) {
		// The exec argv embeds a multi-line launch script; only the invocation
		// head identifies the actual msb exec call.
		if strings.HasPrefix(line, "exec agentflow-msb-") {
			execLine = line
		}
	}
	if !strings.Contains(execLine, "-w /workspace/subrepo") {
		t.Fatalf("exec must set -w to the guest workdir: %s", execLine)
	}
	if !strings.Contains(execLine, "cd '/workspace/subrepo' || exit") {
		t.Fatalf("the wrapper cd must match -w instead of the hardcoded /workspace: %s", execLine)
	}
	// The default workspace cwd keeps the plain /workspace mapping.
	if _, err := sandbox.Exec(context.Background(), CommandSpec{Argv: []string{"pwd"}, WorkingDir: workspace}, nil); err != nil {
		t.Fatal(err)
	}
	execLine = ""
	for _, line := range msbLogLines(t, log) {
		if strings.HasPrefix(line, "exec agentflow-msb-") {
			execLine = line
		}
	}
	if !strings.Contains(execLine, "-w /workspace") || !strings.Contains(execLine, "cd '/workspace' || exit") {
		t.Fatalf("workspace-root workdir must map to /workspace: %s", execLine)
	}
}

// R6-H-1 support: a conversation root changes the VM's mount set, so the
// create argv carries the durable conversation state 1:1 (home/tmp) plus the
// run workspace at <root>/ws; attaching a different root recreates the VM.
func TestMSBConversationRootMountsOnCreateAndRecreatesOnChange(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	workspace := t.TempDir()
	root := t.TempDir()
	for _, dir := range []string{"home", "tmp", "ws"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "conv-1", workspace, profile,
		SandboxRequirements{ConversationRoot: root}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	if err := ConfigureConversationSandbox(context.Background(), sandbox, root); err != nil {
		t.Fatalf("re-attaching the same conversation root must be a no-op: %v", err)
	}
	if _, err := sandbox.Exec(context.Background(), CommandSpec{Argv: []string{"pwd"}, WorkingDir: filepath.Join(root, "ws")}, nil); err != nil {
		t.Fatal(err)
	}
	var createLine, execLine string
	for _, line := range msbLogLines(t, log) {
		if strings.HasPrefix(line, "create ") {
			createLine = line
		}
		if strings.HasPrefix(line, "exec agentflow-msb-") {
			execLine = line
		}
	}
	for _, mount := range []string{
		"--mount-dir " + filepath.Join(root, "home") + ":" + filepath.Join(root, "home"),
		"--mount-dir " + filepath.Join(root, "tmp") + ":" + filepath.Join(root, "tmp"),
		"--mount-dir " + workspace + ":" + filepath.Join(root, "ws"),
	} {
		if !strings.Contains(createLine, mount) {
			t.Fatalf("create must carry conversation mount %q: %s", mount, createLine)
		}
	}
	// The conversation cwd resolves at its host path inside the VM (1:1 mount).
	if !strings.Contains(execLine, "-w "+filepath.ToSlash(filepath.Join(root, "ws"))) {
		t.Fatalf("conversation cwd must use the mounted conversation path: %s", execLine)
	}
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "home"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ConfigureConversationSandbox(context.Background(), sandbox, other); err != nil {
		t.Fatalf("attaching a different conversation root must recreate: %v", err)
	}
	joined := strings.Join(msbLogLines(t, log), "\n")
	if !strings.Contains(joined, "stop agentflow-msb-conv-1") || !strings.Contains(joined, "rm agentflow-msb-conv-1") {
		t.Fatalf("a changed conversation root must recreate the VM: %s", joined)
	}
}

// R6-L-1: the secrets cleanup must also remove the guest tmpfs copy so a host
// disconnect that kills the VM-side launcher cannot leave plaintext
// credentials in the shared tmpfs.
func TestMSBStageSecretsCleanupRemovesGuestCopy(t *testing.T) {
	log := installFakeMSB(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	command := CommandSpec{Argv: []string{"claude", "--print"}}
	command.projectCredentialEnv = map[string]string{"ANTHROPIC_API_KEY": "secret"}
	command.credentialEnvKeys = []string{"ANTHROPIC_API_KEY"}
	if _, err := sandbox.Exec(context.Background(), command, nil); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(msbLogLines(t, log), "\n")
	if !strings.Contains(joined, "-- rm -f "+msbSecretsMount+"/secrets-") {
		t.Fatalf("cleanup must best-effort remove the guest secret copy: %s", joined)
	}
}

// R6-L-6: a transient probe failure (cancelled context) must not permanently
// cache "supervisor unsupported" for the whole sandbox lifetime.
func TestMSBSuperviseProbeTransientFailureIsNotCached(t *testing.T) {
	installFakeMSB(t)
	usePassingReadinessLoop(t)
	profile, dockerfile := testMSBProfile()
	sandbox, err := createMicrosandbox(context.Background(), "run-1", t.TempDir(), profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	msb := sandbox.(*msbSandbox)
	msb.msbBin = "msb"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := msb.binary(); err != nil {
		t.Fatal(err)
	}
	if msb.guestSuperviseSupported(ctx, "msb") {
		t.Fatal("a cancelled probe must not report support")
	}
	msb.mu.Lock()
	cached := msb.superviseKnown
	msb.mu.Unlock()
	if cached {
		t.Fatal("a cancelled probe must not be cached as a verdict")
	}
	if !msb.guestSuperviseSupported(context.Background(), "msb") {
		t.Fatal("a successful re-probe must report support")
	}
	msb.mu.Lock()
	cached = msb.superviseKnown && msb.superviseGuest
	msb.mu.Unlock()
	if !cached {
		t.Fatal("a successful probe must be cached")
	}
}

// R7-C-1: the guest secret file must survive until the command's launcher
// runs. A regression that removed the guest copy right after `msb copy` made
// the launcher fail closed (exit 97) before the real command started. This
// fake msb actually performs the copy into a simulated tmpfs, executes the
// guest `rm -f` and runs the launcher script, so the failure mode the
// reviewer reproduced is covered end to end.
func TestMSBSecretsReachCommandBeforeGuestCleanup(t *testing.T) {
	bin := t.TempDir()
	guestFS := filepath.Join(t.TempDir(), "tmpfs")
	if err := os.MkdirAll(guestFS, 0o700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(bin, "msb")
	scriptBody := `#!/usr/bin/env bash
set -u
case "$1" in
  copy)
    src="$2"; dst="$3"; dst="${dst#*:}"; dst="$FAKE_TMPFS$dst"
    mkdir -p "$(dirname "$dst")"; cp "$src" "$dst"; exit 0 ;;
  exec)
    while [ $# -gt 0 ]; do case "$1" in -w|-e) shift 2 ;; --) shift; break ;; *) shift ;; esac; done
    if [ "$1" = "rm" ] && [ "$2" = "-f" ]; then
      p="$3"; rm -f "$FAKE_TMPFS$p"; exit 0
    fi
    newscript="${3//\/run\/loopforge-secrets/$FAKE_TMPFS\/run\/loopforge-secrets}"
    guest="${5//\/run\/loopforge-secrets/$FAKE_TMPFS\/run\/loopforge-secrets}"
    shift 5
    exec /bin/sh -c "$newscript" msb-secret-launch "$guest" "$@"
    ;;
esac
exit 0
`
	if err := os.WriteFile(script, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_TMPFS", guestFS)
	msbBinary = syncOnceValuePath(script)
	t.Cleanup(func() { msbBinary = syncOnceValuePath("msb") })
	usePassingReadinessLoop(t)

	ws := t.TempDir()
	profile, dockerfile := testMSBProfile()
	sbIface, err := createMicrosandbox(context.Background(), "repro-secret", ws, profile, SandboxRequirements{}, dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	sb := sbIface.(*msbSandbox)
	sb.started = true

	command := CommandSpec{Argv: []string{"sh", "-c", `printf '%s' "$ANTHROPIC_API_KEY" > "` + ws + `/secret_out"`}}
	command.projectCredentialEnv = map[string]string{"ANTHROPIC_API_KEY": "super-secret-value"}
	if _, execErr := sb.Exec(context.Background(), command, nil); execErr != nil {
		t.Fatalf("the secret command must run: %v", execErr)
	}
	data, err := os.ReadFile(filepath.Join(ws, "secret_out"))
	if err != nil || string(data) != "super-secret-value" {
		t.Fatalf("the command must see the secret value, got %q err=%v", string(data), err)
	}
	// After the exec the deferred cleanup removed the guest copy.
	entries, _ := filepath.Glob(filepath.Join(guestFS, msbSecretsMount, "secrets-*.env"))
	if len(entries) != 0 {
		t.Fatalf("the deferred cleanup must remove the guest secret copy, left %v", entries)
	}
}
