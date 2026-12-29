package msbprobe

import (
	"agentflow/internal/domain"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDockerEdgeBranches(t *testing.T) {
	cases := []struct {
		name string
		fn   func(*Config)
		code string
		stat string
	}{
		{"docker cli missing", func(c *Config) {
			c.LookPathFunc = func(name string) (string, error) {
				if name == "docker" {
					return "", errors.New("no docker")
				}
				return "/fake/" + name, nil
			}
		}, "docker_cli_missing", "fail"},
		{"explicit context inspect failure", func(c *Config) {
			c.EnvLookup = func(k string) string {
				if k == "DOCKER_CONTEXT" {
					return "remote-ctx"
				}
				return ""
			}
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 0 && spec.Args[0] == "context" {
					return CommandOutput{ExitCode: 1, Stderr: "context not found"}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_daemon_stopped", "fail"},
		{"explicit context inspect timeout", func(c *Config) {
			c.Timeout = 200 * time.Millisecond
			c.EnvLookup = func(k string) string {
				if k == "DOCKER_CONTEXT" {
					return "slow-ctx"
				}
				return ""
			}
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 0 && spec.Args[0] == "context" {
					<-ctx.Done()
					return CommandOutput{ExitCode: -1, Err: ctx.Err()}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_probe_timeout", "unknown"},
		{"empty server version", func(c *Config) {
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 0 && spec.Args[0] == "info" {
					return CommandOutput{ExitCode: 0, Stdout: "\n"}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_daemon_stopped", "fail"},
		{"info timeout", func(c *Config) {
			c.Timeout = 200 * time.Millisecond
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 0 && spec.Args[0] == "info" {
					<-ctx.Done()
					return CommandOutput{ExitCode: -1, Err: ctx.Err()}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_probe_timeout", "unknown"},
		{"buildx plugin missing", func(c *Config) {
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) == 2 && spec.Args[0] == "buildx" && spec.Args[1] == "version" {
					return CommandOutput{ExitCode: 1, Stderr: "unknown command buildx"}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_build_unavailable", "fail"},
		{"check build timeout", func(c *Config) {
			c.Timeout = 300 * time.Millisecond
			c.CommandRunner = func(ctx context.Context, spec CommandSpec) CommandOutput {
				if spec.Name == "docker" && len(spec.Args) > 1 && spec.Args[0] == "buildx" && spec.Args[1] == "build" {
					<-ctx.Done()
					return CommandOutput{ExitCode: -1, Err: ctx.Err()}
				}
				return healthyFake("0.8.7")(ctx, spec)
			}
		}, "docker_check_timeout", "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseProbeConfig(healthyFake("0.8.7"))
			tc.fn(&cfg)
			rep := Probe(context.Background(), cfg)
			if rep.Ready || rep.Checks.DockerBuild.Code != tc.code || rep.Checks.DockerBuild.Status != tc.stat {
				t.Fatalf("got ready=%v docker=%+v want %s/%s", rep.Ready, rep.Checks.DockerBuild, tc.code, tc.stat)
			}
		})
	}
}

func TestDefaultCommandRunnerRealExec(t *testing.T) {
	out := defaultCommandRunner(context.Background(), CommandSpec{Name: "/bin/sh", Args: []string{"-c", "printf hello; printf err >&2; exit 3"}})
	// Note: defaultCommandRunner itself never invokes shell; here test supplies explicit binary + argv for unit coverage.
	if out.ExitCode != 3 || out.Stdout != "hello" || !strings.Contains(out.Stderr, "err") {
		t.Fatalf("defaultCommandRunner result = %+v", out)
	}
	notFound := defaultCommandRunner(context.Background(), CommandSpec{Name: "definitely-missing-binary-xyz-123"})
	if notFound.ExitCode == 0 {
		t.Fatalf("missing binary should return non-zero exit code: %+v", notFound)
	}
}

func TestSchedulerTriggerAndSetProbeFunc(t *testing.T) {
	s := NewScheduler(Config{Interval: 200 * time.Millisecond, Timeout: time.Second, ProbeToken: "pt"})
	if s.Latest() != nil {
		t.Fatal("initial Latest should be nil")
	}
	var calls atomic.Int32
	s.SetProbeFunc(func(ctx context.Context, cfg Config) domain.RunnerMicrosandboxReport {
		calls.Add(1)
		return domain.RunnerMicrosandboxReport{ProbedAt: time.Now().UTC()}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	// Wait for initial run to complete.
	deadline := time.Now().Add(time.Second)
	for s.Latest() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	before := calls.Load()
	s.Trigger()
	s.Trigger()
	s.Trigger() // coalesced into capacity-1 channel
	deadline = time.Now().Add(time.Second)
	for calls.Load() <= before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(40 * time.Millisecond)
	if delta := calls.Load() - before; delta < 1 || delta > 2 {
		t.Fatalf("coalesced Trigger delta = %d", delta)
	}
}
