package runtime

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentflow/internal/domain"
)

// Microsandbox (msb) driver: every sandbox is one micro-VM started through the
// local `msb` CLI. The runner machine owns the runtime; the platform only ever
// talks to instances it created (managed labels + dedicated instance names),
// so cleanup never touches foreign Microsandbox sandboxes.

const (
	msbSandboxPrefix     = "agentflow-msb-"
	msbManagedLabel      = "agentflow.managed=true"
	msbSandboxLabel      = "agentflow.sandbox="
	msbManagedLabelKey   = "agentflow.managed"
	msbSandboxLabelKey   = "agentflow.sandbox"
	msbSecretsMount      = "/run/loopforge-secrets"
	msbCreateTimeout     = 120 * time.Second
	msbImageLoadTimeout  = 10 * time.Minute
	msbImagePrefix       = "agentflow/"
	msbBinaryUnavailable = "未在本机找到 Microsandbox 运行时命令 msb；请安装 Microsandbox（msb）后重试"
)

// msbBinary resolves the runner machine's msb CLI once per process.
var msbBinary = sync.OnceValues(func() (string, error) { return exec.LookPath("msb") })

// resourceExhaustedPatterns are the high-confidence msb create failures that
// mean the host cannot start another VM right now. Unmatched failures stay
// ordinary errors so the node retry policy remains available to them.
// High-confidence phrases only: a bare "kvm" or "memory" would misclassify
// ordinary failures as terminal resource exhaustion and wrongly suppress node
// retries. Deliberately excluded: "/dev/kvm" permission or missing-device
// errors (configuration, fixable without host resources) and disk-full
// "no space left" (an ops problem, not a memory/KVM capacity ceiling).
var resourceExhaustedPatterns = []string{
	"cannot allocate", "out of memory", "enomem",
	"failed to reserve", "insufficient memory", "not enough memory",
	"kvm is not available", "out of kvm", "kvm slots",
}

// diskFullPatterns classify storage exhaustion separately: the host disk is
// full, which is a maintenance problem — the wording must not pretend memory
// ran out.
const diskFullPattern = "no space left"

// ErrSandboxResourcesExhausted reports a physical host resource shortage (free
// memory or KVM capacity) during the actual VM launch. Runners map it to
// sandbox_resources_exhausted: no node retry, no automatic machine switch.
type ErrSandboxResourcesExhausted struct {
	AvailableMiB int64
	RequestedMiB int64
	Detail       string
}

func (e ErrSandboxResourcesExhausted) Error() string {
	message := "执行机器物理资源不足，无法启动 Microsandbox 虚拟机"
	switch {
	case e.RequestedMiB > 0:
		message += fmt.Sprintf("（请求 %d MiB，宿主机可用 %d MiB）", e.RequestedMiB, e.AvailableMiB)
	case e.AvailableMiB > 0:
		// The profile left CPU/memory empty and uses the machine's default
		// size: the exact request is unknown, so report the headroom alone
		// instead of hiding it.
		message += fmt.Sprintf("（宿主机可用 %d MiB）", e.AvailableMiB)
	}
	if e.Detail != "" {
		message += "：" + e.Detail
	}
	return message
}

type msbSandbox struct {
	id, name, workspace string
	profile             domain.SandboxProfile
	requirements        SandboxRequirements
	dockerfile          domain.DockerfileDefinition
	imageCache          dockerImageCache
	limits              dockerSandboxLimits
	mu                  sync.Mutex
	started             bool
	// created records that this process ran `msb create` at least once, so
	// Close removes even a half-started instance whose flag never reached
	// started.
	created bool
	// superviseGuest caches whether the VM can run the python3 subreaper
	// supervisor used for OwnProcessGroup commands.
	superviseKnown bool
	superviseGuest bool
	builtImage     string
	ports          map[int]int
	// msbBin lets PATH-shim tests pin a fake msb binary.
	msbBin string
}

func createMicrosandbox(ctx context.Context, id, workspace string, p domain.SandboxProfile, requirements SandboxRequirements, dockerfile domain.DockerfileDefinition) (Sandbox, error) {
	// Authoritative pre-launch recheck on the runner itself. The VM is not
	// created when any readiness check fails, so a queued run promoted to a
	// machine whose dependencies just broke fails here, before any work.
	if err := RequireMicrosandboxReady(ctx); err != nil {
		return nil, err
	}
	limits, err := readDockerSandboxLimits(p)
	if err != nil {
		return nil, err
	}
	if p.Privileged {
		return nil, fmt.Errorf("Microsandbox 沙箱不支持特权模式")
	}
	return &msbSandbox{
		id: id, name: msbSandboxName(id), workspace: workspace, profile: p,
		requirements: requirements, dockerfile: dockerfile, limits: limits,
	}, nil
}

func msbSandboxName(id string) string { return msbSandboxPrefix + safeID(id) }

func (s *msbSandbox) ID() string        { return s.id }
func (s *msbSandbox) Workspace() string { return s.workspace }
func (s *msbSandbox) Driver() string    { return domain.SandboxDriverMicrosandbox }

func (s *msbSandbox) IsolationEnv() map[string]string { return s.profile.Environment }

func (s *msbSandbox) binary() (string, error) {
	if s.msbBin != "" {
		return s.msbBin, nil
	}
	binary, err := msbBinary()
	if err != nil {
		return "", fmt.Errorf(msbBinaryUnavailable)
	}
	return binary, nil
}

// Ports returns the published guest -> host loopback port mapping of the
// running instance. Only isolation verification consumes it today.
func (s *msbSandbox) Ports() map[int]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int]int, len(s.ports))
	for guest, host := range s.ports {
		out[guest] = host
	}
	return out
}

// PublishPorts reserves loopback host ports for the given guest ports. It must
// be called before the first Exec. Concurrent instances with the same guest
// port always receive different host ports.
func (s *msbSandbox) PublishPorts(guestPorts []int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return fmt.Errorf("ports can only be published before the Microsandbox VM starts")
	}
	guests := append([]int(nil), guestPorts...)
	sort.Ints(guests)
	if s.ports == nil {
		s.ports = map[int]int{}
	}
	for _, guest := range guests {
		if _, exists := s.ports[guest]; exists {
			continue
		}
		host, err := reserveLoopbackPort()
		if err != nil {
			return err
		}
		s.ports[guest] = host
	}
	return nil
}

func reserveLoopbackPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("reserve loopback port: %w", err)
	}
	host := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		return 0, err
	}
	return host, nil
}

func (s *msbSandbox) Close(ctx context.Context) error {
	s.mu.Lock()
	wasStarted, wasCreated := s.started, s.created
	s.started, s.created = false, false
	s.mu.Unlock()
	if !wasStarted && !wasCreated {
		return nil
	}
	binary, err := s.binary()
	if err != nil {
		return err
	}
	// Only ever touch this instance by name: never `msb list` + batch remove,
	// so sandboxes not created by the platform are never cleaned up. stop and
	// rm run independently — a failed stop must not skip the removal of a
	// possibly half-stopped instance.
	stopCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var errs []error
	if output, err := exec.CommandContext(stopCtx, binary, "stop", s.name).CombinedOutput(); err != nil && !msbObjectGone(output) {
		errs = append(errs, fmt.Errorf("msb stop %s: %w: %s", s.name, err, strings.TrimSpace(string(output))))
	}
	rmCtx, cancelRm := context.WithTimeout(ctx, 30*time.Second)
	defer cancelRm()
	if output, err := exec.CommandContext(rmCtx, binary, "rm", s.name).CombinedOutput(); err != nil && !msbObjectGone(output) {
		errs = append(errs, fmt.Errorf("msb rm %s: %w: %s", s.name, err, strings.TrimSpace(string(output))))
	}
	return errors.Join(errs...)
}

func msbObjectGone(output []byte) bool {
	message := strings.ToLower(string(output))
	return strings.Contains(message, "not found") || strings.Contains(message, "no such")
}

// ensureStarted boots the micro-VM on first use, mirroring the Docker
// driver's lazy create so the mount source exists before the VM takes it.
func (s *msbSandbox) ensureStarted(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return nil
	}
	binary, err := s.binary()
	if err != nil {
		return err
	}
	image, err := s.ensureImage(ctx, binary)
	if err != nil {
		return err
	}
	// A previous worker on this machine may have left the instance behind.
	// Only instances carrying this platform's managed labels may be touched;
	// a same-name instance without them is foreign and the launch fails
	// instead of silently taking it over. Managed leftovers (including
	// stopped ones) are removed so the create below runs with fresh,
	// identical configuration.
	switch existing, err := s.msbExistingInstance(ctx, binary); {
	case err != nil:
		return err
	case existing:
		if err := s.removeManagedInstance(ctx, binary); err != nil {
			return err
		}
	}
	args := []string{"create", "-q", "--name", s.name, "--label", msbManagedLabel, "--label", msbSandboxLabel + safeID(s.id),
		"--security", "restricted", "--deployment-profile", "multi-tenant",
		"--mount-dir", s.workspace + ":/workspace", "-w", "/workspace",
		"--tmpfs", msbSecretsMount}
	if s.profile.NetworkDisabled {
		args = append(args, "--no-net")
	}
	if cpus := msbCPUs(s.limits.cpuMillicores, s.profile.CPUMillicores); cpus > 0 {
		args = append(args, "--cpus", strconv.FormatInt(cpus, 10))
	}
	if memory := msbMemoryMiB(s.limits.memoryBytes>>20, s.profile.MemoryMiB); memory > 0 {
		args = append(args, "--memory", strconv.FormatInt(memory, 10)+"M")
	}
	guestPorts := make([]int, 0, len(s.ports))
	for guest := range s.ports {
		guestPorts = append(guestPorts, guest)
	}
	sort.Ints(guestPorts)
	for _, guest := range guestPorts {
		args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:%d", s.ports[guest], guest))
	}
	for _, environment := range appendEnvironment(nil, s.profile.Environment) {
		args = append(args, "-e", environment)
	}
	args = append(args, image)
	// Mark the create attempt before it runs: a partially successful create
	// (error after the VM exists) must still be cleaned up by Close.
	s.created = true
	createCtx, cancel := context.WithTimeout(ctx, msbCreateTimeout)
	defer cancel()
	output, err := exec.CommandContext(createCtx, binary, args...).CombinedOutput()
	if err != nil {
		if exhausted := classifyMsbResourceExhaustion(output, msbMemoryMiB(s.limits.memoryBytes>>20, s.profile.MemoryMiB)); exhausted != nil {
			return exhausted
		}
		return fmt.Errorf("msb create %s: %w: %s", s.name, err, strings.TrimSpace(string(output)))
	}
	s.started = true
	s.builtImage = image
	return nil
}

// msbExistingInstance reports whether an instance with this sandbox's name
// already exists and whether the platform manages it. The inspect JSON is
// searched recursively for the managed and sandbox labels (schema-tolerant):
// an instance that does not carry both of this platform's labels is foreign
// and must never be taken over, stopped or removed.
func (s *msbSandbox) msbExistingInstance(ctx context.Context, binary string) (bool, error) {
	output, err := exec.CommandContext(ctx, binary, "inspect", s.name, "--format", "json").CombinedOutput()
	if err != nil || msbObjectGone(output) {
		return false, nil
	}
	var generic map[string]any
	if json.Unmarshal(output, &generic) != nil {
		// Unparseable output: the instance may be foreign, so never reuse it.
		return false, fmt.Errorf("msb inspect %s 返回了无法解析的结果，存在同名实例但不属于本平台；请人工核对后处理", s.name)
	}
	labels := msbInspectLabels(generic)
	managed := false
	switch value := labels[msbManagedLabelKey].(type) {
	case string:
		managed = value == "true" || value == "1"
	case bool:
		managed = value
	}
	if sandbox, ok := labels[msbSandboxLabelKey].(string); !managed || !ok || sandbox != safeID(s.id) {
		return false, fmt.Errorf("已存在同名实例 %s 但缺少平台受管标签，已拒绝接管；请人工核对后处理", s.name)
	}
	return true, nil
}

// msbInspectLabels walks inspect output and collects every agentflow.* label
// it finds, wherever the msb version puts them.
func msbInspectLabels(value any) map[string]any {
	labels := map[string]any{}
	var walk func(node any)
	walk = func(node any) {
		switch typed := node.(type) {
		case map[string]any:
			for key, item := range typed {
				if key == msbManagedLabelKey || key == msbSandboxLabelKey {
					labels[key] = item
					continue
				}
				walk(item)
			}
		case []any:
			for _, item := range typed {
				walk(item)
			}
		}
	}
	walk(value)
	return labels
}

// removeManagedInstance best-effort stops and removes a leftover instance the
// platform created earlier under the same name.
func (s *msbSandbox) removeManagedInstance(ctx context.Context, binary string) error {
	var errs []error
	stopCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(stopCtx, binary, "stop", s.name).CombinedOutput(); err != nil && !msbObjectGone(output) {
		errs = append(errs, fmt.Errorf("msb stop %s: %w: %s", s.name, err, strings.TrimSpace(string(output))))
	}
	rmCtx, cancelRm := context.WithTimeout(ctx, 30*time.Second)
	defer cancelRm()
	if output, err := exec.CommandContext(rmCtx, binary, "rm", s.name).CombinedOutput(); err != nil && !msbObjectGone(output) {
		errs = append(errs, fmt.Errorf("msb rm %s: %w: %s", s.name, err, strings.TrimSpace(string(output))))
	}
	return errors.Join(errs...)
}

func msbCPUs(hostLimitMillicores, profileMillicores int64) int64 {
	requested := lowerDockerLimit(hostLimitMillicores, profileMillicores)
	if requested <= 0 {
		return 0
	}
	cpus := (requested + 999) / 1000
	if cpus < 1 {
		cpus = 1
	}
	return cpus
}

func msbMemoryMiB(hostLimitMiB, profileMiB int64) int64 {
	return lowerDockerLimit(hostLimitMiB, profileMiB)
}

// ensureMicrosandboxImage reuses a preloaded msb image tag when it exists
// (the accepted preset path) and otherwise builds the Docker recipe once and
// imports it into the msb image store.
func (s *msbSandbox) ensureImage(ctx context.Context, binary string) (string, error) {
	dockerfile := effectiveIsolatedDockerfile(s.dockerfile)
	tag := msbImagePrefix + dockerImageDigest(dockerfile)
	if output, err := exec.CommandContext(ctx, binary, "image", "inspect", tag).CombinedOutput(); err == nil && !msbObjectGone(output) {
		return tag, nil
	}
	if strings.TrimSpace(dockerfile.Content) == "" {
		return "", fmt.Errorf("microsandbox sandbox requires a dockerfile")
	}
	image, release, err := s.imageCache.acquire(ctx, s.workspace, dockerfile)
	if err != nil {
		return "", err
	}
	defer release()
	saveCtx, cancel := context.WithTimeout(ctx, msbImageLoadTimeout)
	defer cancel()
	// docker save <image> | msb image load -i - -t <tag>
	load := exec.CommandContext(saveCtx, binary, "image", "load", "-i", "-", "-t", tag)
	load.WaitDelay = 2 * time.Second
	save := exec.CommandContext(saveCtx, "docker", "save", image)
	save.WaitDelay = 2 * time.Second
	saveStdout, err := save.StdoutPipe()
	if err != nil {
		return "", err
	}
	var loadErrors strings.Builder
	load.Stdin = saveStdout
	load.Stderr = &loadErrors
	if err := save.Start(); err != nil {
		return "", fmt.Errorf("docker save %s: %w", image, err)
	}
	if err := load.Run(); err != nil {
		// The load failed: the save writer would block on the pipe forever.
		// Kill it and reap it so no docker save is left behind.
		_ = save.Process.Kill()
		_ = save.Wait()
		return "", fmt.Errorf("msb image load %s: %w: %s", tag, err, strings.TrimSpace(loadErrors.String()))
	}
	if err := save.Wait(); err != nil {
		return "", fmt.Errorf("docker save %s: %w", image, err)
	}
	return tag, nil
}

// classifyMsbResourceExhaustion maps confident msb create failure patterns to
// the typed resources-exhausted error. Disk-full failures are classified as
// their own maintenance error (ordinary error semantics, honest wording);
// everything unmatched returns nil so the node retry policy stays available.
func classifyMsbResourceExhaustion(output []byte, requestedMiB int64) error {
	message := strings.ToLower(string(output))
	if strings.Contains(message, diskFullPattern) {
		return fmt.Errorf("执行机器磁盘空间不足，无法启动 Microsandbox 虚拟机：%s", firstLine(string(output)))
	}
	for _, pattern := range resourceExhaustedPatterns {
		if strings.Contains(message, pattern) {
			available, requested := hostMemoryHeadroom(requestedMiB)
			return ErrSandboxResourcesExhausted{
				AvailableMiB: available,
				RequestedMiB: requested,
				Detail:       firstLine(string(output)),
			}
		}
	}
	return nil
}

// hostMemoryHeadroom reads /proc/meminfo for the error message; failures keep
// the numbers at zero instead of inventing values.
func hostMemoryHeadroom(requestedMiB int64) (available, requested int64) {
	requested = requestedMiB
	data, err := os.ReadFile("/proc/meminfo")
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if value, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
				fields := strings.Fields(value)
				if len(fields) > 0 {
					if kb, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
						available = kb / 1024
					}
				}
				break
			}
		}
	}
	return available, requested
}

func (s *msbSandbox) Exec(ctx context.Context, command CommandSpec, sink EventSink) (string, error) {
	if err := s.ensureStarted(ctx); err != nil {
		return "", fmt.Errorf("%w: %w", ErrProcessNotStarted, err)
	}
	return s.execOnce(ctx, command, sink)
}

func (s *msbSandbox) execOnce(ctx context.Context, command CommandSpec, sink EventSink) (out string, err error) {
	command, err = sandboxCommandEnvironment(ctx, command, s.profile.Environment)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrProcessNotStarted, err)
	}
	binary, err := s.binary()
	if err != nil {
		return "", err
	}
	args := []string{"exec", s.name, "--no-tty"}
	if workdir := s.guestWorkdir(command.WorkingDir); workdir != "" {
		args = append(args, "-w", workdir)
	} else {
		args = append(args, "-w", "/workspace")
	}
	secretEnv := mergeEnvironmentMaps(command.projectCredentialEnv)
	for _, name := range command.credentialEnvKeys {
		if value, ok := command.environment[name]; ok {
			secretEnv[name] = value
		}
	}
	for _, environment := range appendEnvironment(nil, command.environment) {
		name, _, _ := strings.Cut(environment, "=")
		if _, secret := secretEnv[name]; secret {
			continue
		}
		args = append(args, "-e", environment)
	}
	argv := dockerWorkspaceExecArgv(command.Argv)
	if command.OwnProcessGroup && s.guestSuperviseSupported(ctx, binary) {
		// The task cancel/timeout kills the host `msb exec` client; the
		// subreaper supervisor inside the VM owns the CLI and its spawned
		// shells, so the stop below reaps anything still running.
		processFile := "/tmp/agentflow-process-" + cryptorand.Text() + ".pid"
		argv = dockerConversationProcessArgv(processFile, argv)
		defer func() {
			stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			stopArgs := append([]string{"exec", s.name, "--no-tty", "--"}, dockerConversationStopArgv(processFile)...)
			if stopErr := exec.CommandContext(stopCtx, binary, stopArgs...).Run(); stopErr != nil {
				err = errors.Join(err, fmt.Errorf("停止 Microsandbox CLI 子进程失败: %w", stopErr))
			}
		}()
	}
	// Secret values never appear in argv: they reach the VM through a 0600
	// file copied into the instance's private tmpfs and are sourced, then
	// removed, before the real command runs (host `ps` cannot read them).
	if len(secretEnv) > 0 {
		guestFile, cleanup, err := s.stageSecrets(ctx, binary, secretEnv)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrProcessNotStarted, err)
		}
		defer cleanup()
		argv = msbSecretsArgv(guestFile, argv)
	}
	args = append(append(args, "--"), argv...)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin = command.Stdin
	return runCommand(cmd, sink, command)
}

// guestSuperviseSupported reports once per instance whether the VM can run
// the python3 subreaper supervisor (same requirement as the Docker driver).
func (s *msbSandbox) guestSuperviseSupported(ctx context.Context, binary string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.superviseKnown {
		return s.superviseGuest
	}
	s.superviseKnown = true
	probe := exec.CommandContext(ctx, binary, "exec", s.name, "--no-tty", "--", "python3", "-c", "import ctypes")
	s.superviseGuest = probe.Run() == nil
	return s.superviseGuest
}

// guestWorkdir translates a host workspace path into the in-VM mount. Paths
// outside the workspace keep the default /workspace.
func (s *msbSandbox) guestWorkdir(workingDir string) string {
	workingDir = strings.TrimSpace(workingDir)
	if workingDir == "" {
		return ""
	}
	workspaceAbs, err := filepath.Abs(s.workspace)
	if err != nil {
		return "/workspace"
	}
	dirAbs, err := filepath.Abs(workingDir)
	if err != nil {
		return "/workspace"
	}
	switch rel, err := filepath.Rel(workspaceAbs, dirAbs); {
	case err != nil, strings.HasPrefix(rel, ".."):
		return "/workspace"
	case rel == ".":
		return "/workspace"
	default:
		return "/workspace/" + filepath.ToSlash(rel)
	}
}

// msbSecretsLaunch sources the staged secret file ($1), removes it from the
// instance tmpfs, then execs the real command ($@ after shift). It runs via
// `sh -lc "$script" msb-secret-launch <guestFile> <argv...>`: POSIX assigns
// the first operand after -c to $0, so msb-secret-launch is the script name
// ($0) and $1 is the secret file. shift then leaves exactly the original
// command in $@.
// The launcher fails closed: stageSecrets copies the file successfully before
// the command runs, so a missing or unreadable file means the secret channel
// broke (overwritten by a racing exec, tmpfs dropped) — executing the command
// silently without its credentials would be worse than failing.
const msbSecretsLaunch = `set -a
if [ ! -r "$1" ]; then
  echo "microsandbox secret file is missing: $1" >&2
  exit 97
fi
. "$1"
rm -f "$1"
set +a
shift
exec "$@"
`

func msbSecretsArgv(guestFile string, argv []string) []string {
	out := []string{"sh", "-lc", msbSecretsLaunch, "msb-secret-launch", guestFile}
	return append(out, argv...)
}

// stageSecrets writes the task-scoped secret values to a host-side 0600 file
// outside the mounted workspace and copies it into the instance's private
// tmpfs, returning the guest path. The host copy lives in a private temp
// directory (not the workspace): the workspace is mounted into the VM, so a
// workspace copy would be readable from inside the guest. cleanup removes
// both copies even when the copy step never ran.
// Exec on a shared sandbox may run concurrently (parallel branches), so the
// guest file name carries a fresh random suffix per call: a fixed name would
// let two racing execs overwrite or delete each other's secret file inside
// the shared tmpfs — cross-leaking credentials or dropping them silently.
func (s *msbSandbox) stageSecrets(ctx context.Context, binary string, secretEnv map[string]string) (string, func(), error) {
	keys := make([]string, 0, len(secretEnv))
	for key := range secretEnv {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	for _, key := range keys {
		// The file is sourced by sh: the key must stay a bare identifier
		// (quoting it turns the line into a command, not an assignment) and
		// only the value may be quoted.
		if !msbSecretKeyValid(key) {
			continue
		}
		builder.WriteString(key + "=" + shellSingleQuote(secretEnv[key]) + "\n")
	}
	hostDir, err := os.MkdirTemp("", "agentflow-msb-secrets")
	if err != nil {
		return "", nil, err
	}
	hostFile := filepath.Join(hostDir, "secrets-"+cryptorand.Text()+".env")
	guestPath := msbSecretsMount + "/" + filepath.Base(hostFile)
	cleanup := func() {
		_ = os.Remove(hostFile)
		_ = os.Remove(hostDir)
	}
	if err := os.WriteFile(hostFile, []byte(builder.String()), 0o600); err != nil {
		cleanup()
		return "", nil, err
	}
	copyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(copyCtx, binary, "copy", hostFile, s.name+":"+guestPath).Run(); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("msb copy secrets: %w", err)
	}
	cleanup()
	return guestPath, cleanup, nil
}

func (s *msbSandbox) Recreate(ctx context.Context) error { return nil }

func (s *msbSandbox) BindWorkspace(ctx context.Context) error { return nil }

// msbSecretKeyValid accepts only identifiers a sourced sh file can export.
func msbSecretKeyValid(key string) bool {
	if key == "" {
		return false
	}
	for i, char := range key {
		switch {
		case char == '_' ||
			char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z':
		case i > 0 && char >= '0' && char <= '9':
		default:
			return false
		}
	}
	return true
}
