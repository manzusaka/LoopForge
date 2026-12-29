package msbprobe

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agentflow/internal/domain"
)

type fakeCall struct {
	name string
	args []string
}

func baseProbeConfig(fake func(ctx context.Context, spec CommandSpec) CommandOutput) Config {
	return Config{
		Interval: 5 * time.Second, Timeout: 2 * time.Second,
		MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7",
		RunnerVersion: "0.14.0", OS: "linux", Arch: "amd64", ProbeToken: "tok", InstanceID: "inst",
		StatFunc:      func(string) (os.FileInfo, error) { return nil, nil },
		LookPathFunc:  func(name string) (string, error) { return "/fake/" + name, nil },
		EnvLookup:     func(string) string { return "" },
		CommandRunner: fake,
	}
}

func healthyFake(msbVersion string) func(context.Context, CommandSpec) CommandOutput {
	return func(ctx context.Context, spec CommandSpec) CommandOutput {
		switch spec.Name + " " + strings.Join(spec.Args, " ") {
		case "msb --version":
			return CommandOutput{Stdout: "msb " + msbVersion + "\n", ExitCode: 0}
		case "msb doctor":
			return CommandOutput{Stderr: realDoctor086, ExitCode: 0}
		case "docker context inspect --format {{.Endpoints.docker.Host}}":
			return CommandOutput{Stdout: "unix:///var/run/docker.sock\n", ExitCode: 0}
		case "docker info --format {{.ServerVersion}}|{{.OSType}}|{{.Driver}}":
			return CommandOutput{Stdout: "29.10.2|linux|overlayfs\n", ExitCode: 0}
		case "docker buildx version":
			return CommandOutput{Stdout: "github.com/docker/buildx v0.20.0\n", ExitCode: 0}
		case "docker buildx build --call=check --progress=plain -o type=oci,dest=/dev/null -":
			return CommandOutput{Stdout: "#3 exporting to oci image format\n#3 sending tarball done\nCheck complete\n", ExitCode: 0}
		}
		return CommandOutput{Stderr: "unexpected command", ExitCode: 2}
	}
}

func TestProbeHappyPathSingleDoctorAndSafeArgv(t *testing.T) {
	var mu sync.Mutex
	var calls []fakeCall
	base := healthyFake("0.8.7")
	cfg := baseProbeConfig(func(ctx context.Context, spec CommandSpec) CommandOutput {
		mu.Lock()
		calls = append(calls, fakeCall{name: spec.Name, args: append([]string(nil), spec.Args...)})
		mu.Unlock()
		return base(ctx, spec)
	})
	start := time.Now()
	done := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	cfg.NowFunc = func() time.Time { return done }
	rep := Probe(context.Background(), cfg)
	if !rep.Ready || rep.ProbedAt != done || rep.MsbVersion != "0.8.7" || rep.Arch != "amd64" {
		t.Fatalf("expected ready report: %+v", rep)
	}
	doctorCount := 0
	for _, c := range calls {
		joined := strings.Join(c.args, " ")
		if strings.Contains(joined, "--fix") || strings.Contains(joined, "--sandbox") || strings.Contains(joined, "--all") || strings.Contains(joined, "--format json") || c.name == "sudo" {
			t.Fatalf("forbidden probe arg: %+v", c)
		}
		if c.name == "msb" && len(c.args) == 1 && c.args[0] == "doctor" {
			doctorCount++
		}
		if c.name == "msb" && len(c.args) > 1 && c.args[1] == "run" {
			t.Fatalf("probe must never boot VM: %+v", c)
		}
	}
	if doctorCount != 1 {
		t.Fatalf("doctor count = %d, want 1 (elapsed %v)", doctorCount, time.Since(start))
	}
	if rep.Checks.RunnerVersion.Status != "pass" {
		t.Fatalf("runner version check should pass: %+v", rep.Checks)
	}
}

func TestProbeAC03AndAC04Classifications(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(*Config)
		wantCode string
		wantStat string
	}{
		{"kvm missing", func(c *Config) {
			c.StatFunc = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
		}, "kvm_missing", "fail"},
		{"kvm permission despite device", func(c *Config) {
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "msb" && len(spec.Args) == 1 && spec.Args[0] == "doctor" {
					return CommandOutput{Stderr: strings.Replace(realDoctor086, "✓ KVM access          read/write", "✗ KVM access          permission denied", 1), ExitCode: 1}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "kvm_permission", "fail"},
		{"msb missing", func(c *Config) {
			c.LookPathFunc = func(name string) (string, error) {
				if name == "msb" {
					return "", errors.New("not found")
				}
				return "/fake/docker", nil
			}
		}, "msb_missing", "fail"},
		{"msb low version", func(c *Config) {
			c.CommandRunner = healthyFake("0.8.6")
		}, "msb_version_low", "fail"},
		{"msb libkrunfw unhealthy", func(c *Config) {
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "msb" && len(spec.Args) == 1 && spec.Args[0] == "doctor" {
					out := strings.Replace(realDoctor086, "✓ libkrunfw           /home/alice/.microsandbox/lib/libkrunfw.so.5.6.1", "✗ libkrunfw           broken /opt/secret/lib.so", 1)
					return CommandOutput{Stderr: out, ExitCode: 1}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "msb_runtime_unhealthy", "fail"},
		{"docker daemon stopped", func(c *Config) {
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 0 && spec.Args[0] == "info" {
					return CommandOutput{Stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock", ExitCode: 1}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_daemon_stopped", "fail"},
		{"docker permission denied", func(c *Config) {
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 0 && spec.Args[0] == "info" {
					return CommandOutput{Stderr: "permission denied while trying to connect to /run/user/1000/docker.sock", ExitCode: 1}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_permission_denied", "fail"},
		{"docker remote only", func(c *Config) {
			c.EnvLookup = func(k string) string {
				if k == "DOCKER_HOST" {
					return "tcp://secret-host.internal:2376"
				}
				return ""
			}
		}, "docker_remote_only", "fail"},
		{"docker remote context ssh", func(c *Config) {
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 0 && spec.Args[0] == "context" {
					return CommandOutput{Stdout: "ssh://user@remotehost\n", ExitCode: 0}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_remote_only", "fail"},
		{"docker build unavailable", func(c *Config) {
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 1 && spec.Args[1] == "build" {
					return CommandOutput{Stderr: "#1 ERROR: failed to load build definition", ExitCode: 1}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_build_unavailable", "fail"},
		{"docker export unavailable", func(c *Config) {
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 1 && spec.Args[1] == "build" {
					return CommandOutput{Stderr: "#3 exporting to oci image format\n#3 ERROR: exporting layers failed", ExitCode: 1}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_export_unavailable", "fail"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseProbeConfig(healthyFake("0.8.7"))
			tc.mutate(&cfg)
			rep := Probe(context.Background(), cfg)
			if rep.Ready {
				t.Fatal("expected not ready")
			}
			found := false
			for _, c := range []domain.MicrosandboxCheck{rep.Checks.KVM, rep.Checks.Runtime, rep.Checks.DockerBuild, rep.Checks.RunnerVersion} {
				if c.Code == tc.wantCode {
					found = true
					if c.Status != tc.wantStat {
						t.Fatalf("code %s status = %s want %s", tc.wantCode, c.Status, tc.wantStat)
					}
				}
			}
			if !found {
				t.Fatalf("code %s not found in %+v", tc.wantCode, rep.Checks)
			}
			for _, bad := range []string{"/home/alice", "/opt/secret", "secret-host", "docker.sock"} {
				if strings.Contains(rep.Reason, bad) {
					t.Fatalf("reason leaked %q: %s", bad, rep.Reason)
				}
			}
		})
	}
}

func TestProbeTimeoutCrashAndGarbageAreUnknown(t *testing.T) {
	cases := []struct {
		name string
		mode string
	}{
		{"doctor timeout", "timeout"},
		{"doctor garbage", "garbage"},
		{"doctor crash", "crash"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseProbeConfig(func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "msb" && len(spec.Args) == 1 && spec.Args[0] == "doctor" {
					switch tc.mode {
					case "timeout":
						<-ctx.Done()
						return CommandOutput{Stderr: "partial", Err: ctx.Err(), ExitCode: -1}
					case "garbage":
						return CommandOutput{Stderr: "\x1b[31m??? gibberish 123\nusage: foo", ExitCode: 2}
					default:
						return CommandOutput{Stderr: "fatal signal", ExitCode: 2}
					}
				}
				return healthyFake("0.8.7")(ctx, spec)
			})
			if tc.mode == "timeout" {
				cfg.Timeout = 150 * time.Millisecond
			}
			rep := Probe(context.Background(), cfg)
			if rep.Ready {
				t.Fatal("must not be ready")
			}
			// KVM has an unconfirmed permission check on timeout/garbage; runtime must also be unknown (not fail/missing).
			if rep.Checks.Runtime.Status != domain.MicrosandboxCheckUnknown || rep.Checks.KVM.Status != domain.MicrosandboxCheckUnknown {
				t.Fatalf("unconfirmed checks must be unknown: %+v", rep.Checks)
			}
			if strings.Contains(rep.Reason, "未安装") || strings.Contains(rep.Reason, "缺 msb") {
				t.Fatalf("unknown must not claim missing: %s", rep.Reason)
			}
		})
	}
}

func TestProbeUnsupportedHostNeverStartsSubprocess(t *testing.T) {
	for _, pair := range [][2]string{{"darwin", "arm64"}, {"windows", "amd64"}, {"linux", "riscv64"}} {
		cfg := baseProbeConfig(func(context.Context, CommandSpec) CommandOutput {
			t.Fatal("subprocess must not run on unsupported host")
			return CommandOutput{}
		})
		cfg.OS, cfg.Arch = pair[0], pair[1]
		rep := Probe(context.Background(), cfg)
		if rep.Ready || rep.ReasonCode != "unsupported_os" && rep.ReasonCode != "unsupported_arch" {
			t.Fatalf("unsupported report = %+v", rep)
		}
	}
	if runtime.GOOS != "linux" {
		_ = runtime.GOOS
	}
}
