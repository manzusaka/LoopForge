package config

import (
	"testing"
	"time"
)

func TestLoadMicrosandboxConfig(t *testing.T) {
	t.Setenv("AGENTFLOW_MICROSANDBOX_MIN_RUNNER_VERSION", "")
	t.Setenv("AGENTFLOW_MICROSANDBOX_MIN_MSB_VERSION", "")
	t.Setenv("AGENTFLOW_MICROSANDBOX_PROBE_INTERVAL", "")
	t.Setenv("AGENTFLOW_MICROSANDBOX_PROBE_TIMEOUT", "")
	cfg := LoadMicrosandboxConfig()
	if cfg.Interval != 60*time.Second || cfg.Timeout != 30*time.Second || cfg.MinRunnerVersion != "0.14.0" || cfg.MinMsbVersion != "0.8.7" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	t.Setenv("AGENTFLOW_MICROSANDBOX_PROBE_INTERVAL", "5s")
	t.Setenv("AGENTFLOW_MICROSANDBOX_PROBE_TIMEOUT", "999s")
	cfg = LoadMicrosandboxConfig()
	if cfg.Interval != 60*time.Second || cfg.Timeout != 30*time.Second {
		t.Fatalf("out of range interval should fallback: %+v", cfg)
	}
	t.Setenv("AGENTFLOW_MICROSANDBOX_PROBE_INTERVAL", "20s")
	t.Setenv("AGENTFLOW_MICROSANDBOX_PROBE_TIMEOUT", "45s")
	cfg = LoadMicrosandboxConfig()
	if cfg.Interval != 20*time.Second || cfg.Timeout != 20*time.Second {
		t.Fatalf("timeout must clamp to interval: %+v", cfg)
	}
	t.Setenv("AGENTFLOW_MICROSANDBOX_MIN_RUNNER_VERSION", "not-a-version")
	t.Setenv("AGENTFLOW_MICROSANDBOX_MIN_MSB_VERSION", "0.15.0-rc.1")
	cfg = LoadMicrosandboxConfig()
	if cfg.MinRunnerVersion != "0.14.0" || cfg.MinMsbVersion != "0.8.7" {
		t.Fatalf("invalid versions should fallback to defaults: %+v", cfg)
	}
}
