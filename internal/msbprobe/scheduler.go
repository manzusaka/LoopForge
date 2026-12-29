package msbprobe

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"agentflow/internal/domain"
)

// Scheduler runs Probe in one background loop with non-overlapping probes and
// an O(1) non-blocking Latest() snapshot for heartbeats.
type Scheduler struct {
	mu        sync.RWMutex
	cfg       Config
	probeFunc func(context.Context, Config) domain.RunnerMicrosandboxReport
	latest    atomic.Pointer[domain.RunnerMicrosandboxReport]
	triggerCh chan struct{}
	cfgCh     chan struct{}
}

func NewScheduler(cfg Config) *Scheduler {
	if cfg.Interval <= 0 {
		cfg.Interval = 60 * time.Second
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	return &Scheduler{
		cfg: cfg, probeFunc: Probe,
		triggerCh: make(chan struct{}, 1), cfgCh: make(chan struct{}, 1),
	}
}

// SetProbeFunc replaces the probe implementation (used for deterministic tests).
func (s *Scheduler) SetProbeFunc(fn func(context.Context, Config) domain.RunnerMicrosandboxReport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn != nil {
		s.probeFunc = fn
	}
}

// Trigger queues one immediate probe without blocking; multiple queued
// triggers coalesce into at most one pending run.
func (s *Scheduler) Trigger() {
	select {
	case s.triggerCh <- struct{}{}:
	default:
	}
}

// Latest returns an immutable copy of the latest completed report, or nil.
func (s *Scheduler) Latest() *domain.RunnerMicrosandboxReport {
	p := s.latest.Load()
	if p == nil {
		return nil
	}
	c := *p
	return &c
}

// UpdateConfig applies new interval/timeout/thresholds/token and requests an
// immediate refresh so new gates are reflected promptly.
func (s *Scheduler) UpdateConfig(cfg Config) {
	s.mu.Lock()
	if cfg.Interval <= 0 {
		cfg.Interval = s.cfg.Interval
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = s.cfg.Timeout
	}
	s.cfg = cfg
	s.mu.Unlock()
	select {
	case s.cfgCh <- struct{}{}:
	default:
	}
}

func (s *Scheduler) currentConfig() (Config, func(context.Context, Config) domain.RunnerMicrosandboxReport) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg, s.probeFunc
}

func (s *Scheduler) runOnce(ctx context.Context) {
	cfg, fn := s.currentConfig()
	var rep domain.RunnerMicrosandboxReport
	defer func() {
		if r := recover(); r != nil {
			now := time.Now().UTC()
			unk := domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckUnknown, Code: domain.MicrosandboxCodeProbeInternalError, Reason: "探测内部异常，结果未确认"}
			rep = domain.RunnerMicrosandboxReport{
				ProbeToken: cfg.ProbeToken, InstanceID: cfg.InstanceID, ProbedAt: now, OS: cfg.OS, Arch: cfg.Arch,
				RunnerVersion: cfg.RunnerVersion, Ready: false,
				Checks:     domain.MicrosandboxChecks{KVM: unk, Runtime: unk, DockerBuild: unk, RunnerVersion: unk},
				ReasonCode: domain.MicrosandboxCodeProbeInternalError, Reason: "探测内部异常，结果未确认",
			}
			s.latest.Store(&rep)
		}
	}()
	rep = fn(ctx, cfg)
	rep.ProbeToken = cfg.ProbeToken
	if rep.InstanceID == "" {
		rep.InstanceID = cfg.InstanceID
	}
	s.latest.Store(&rep)
}

// Run blocks until ctx is canceled. It probes immediately on start, on ticker
// ticks, and on Trigger, with zero overlapping probe executions.
func (s *Scheduler) Run(ctx context.Context) {
	cfg, _ := s.currentConfig()
	interval := cfg.Interval
	if interval <= 0 {
		interval = 60 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	s.runOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runOnce(ctx)
		case <-s.triggerCh:
			s.runOnce(ctx)
		case <-s.cfgCh:
			s.mu.RLock()
			next := s.cfg.Interval
			s.mu.RUnlock()
			if next > 0 {
				ticker.Reset(next)
			}
			s.runOnce(ctx)
		}
	}
}
