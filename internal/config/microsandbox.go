package config

import (
	"log"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultMicrosandboxMinRunnerVersion = "0.14.0"
	DefaultMicrosandboxMinMsbVersion    = "0.8.7"

	defaultMicrosandboxInterval = 60 * time.Second
	defaultMicrosandboxTimeout  = 30 * time.Second
)

var microsandboxVersionRE = regexp.MustCompile(`^v?\d+(\.\d+){1,3}$`)

// MicrosandboxConfig is the validated process-wide readiness probe setting
// shared by httpapi (serving it to Runners) and engine (probing platform nodes).
type MicrosandboxConfig struct {
	Interval         time.Duration
	Timeout          time.Duration
	MinRunnerVersion string
	MinMsbVersion    string
}

// LoadMicrosandboxConfig reads AGENTFLOW_MICROSANDBOX_* environment variables.
// Out-of-range durations fall back (or clamp timeout to interval) with a warning;
// invalid or empty version thresholds fall back to verified domain defaults.
func LoadMicrosandboxConfig() MicrosandboxConfig {
	cfg := MicrosandboxConfig{
		Interval:         defaultMicrosandboxInterval,
		Timeout:          defaultMicrosandboxTimeout,
		MinRunnerVersion: DefaultMicrosandboxMinRunnerVersion,
		MinMsbVersion:    DefaultMicrosandboxMinMsbVersion,
	}
	if raw := strings.TrimSpace(os.Getenv("AGENTFLOW_MICROSANDBOX_PROBE_INTERVAL")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 15*time.Second || d > 600*time.Second {
			log.Printf("warning: invalid AGENTFLOW_MICROSANDBOX_PROBE_INTERVAL %q; using 60s", raw)
		} else {
			cfg.Interval = d
		}
	}
	if raw := strings.TrimSpace(os.Getenv("AGENTFLOW_MICROSANDBOX_PROBE_TIMEOUT")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 5*time.Second || d > 120*time.Second {
			log.Printf("warning: invalid AGENTFLOW_MICROSANDBOX_PROBE_TIMEOUT %q; using 30s", raw)
		} else {
			cfg.Timeout = d
		}
	}
	if cfg.Timeout > cfg.Interval {
		cfg.Timeout = cfg.Interval
	}
	if raw := strings.TrimSpace(os.Getenv("AGENTFLOW_MICROSANDBOX_MIN_RUNNER_VERSION")); raw != "" {
		if microsandboxVersionRE.MatchString(raw) {
			cfg.MinRunnerVersion = strings.TrimPrefix(raw, "v")
		} else {
			log.Printf("warning: invalid AGENTFLOW_MICROSANDBOX_MIN_RUNNER_VERSION %q; using %s", raw, cfg.MinRunnerVersion)
		}
	}
	if raw := strings.TrimSpace(os.Getenv("AGENTFLOW_MICROSANDBOX_MIN_MSB_VERSION")); raw != "" {
		if microsandboxVersionRE.MatchString(raw) {
			cfg.MinMsbVersion = strings.TrimPrefix(raw, "v")
		} else {
			log.Printf("warning: invalid AGENTFLOW_MICROSANDBOX_MIN_MSB_VERSION %q; using %s", raw, cfg.MinMsbVersion)
		}
	}
	return cfg
}
