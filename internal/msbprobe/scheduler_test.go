package msbprobe

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/domain"
)

func TestSchedulerImmediatePeriodicAndSingleFlight(t *testing.T) {
	s := NewScheduler(Config{Interval: 40 * time.Millisecond, Timeout: time.Second, ProbeToken: "tok"})
	var count atomic.Int32
	gate := make(chan struct{})
	s.probeFunc = func(ctx context.Context, cfg Config) domain.RunnerMicrosandboxReport {
		n := count.Add(1)
		if n == 1 {
			<-gate // first probe blocks longer than multiple intervals
		}
		rep := domain.RunnerMicrosandboxReport{ProbeToken: cfg.ProbeToken, ProbedAt: time.Now().UTC(), Ready: true}
		rep.Reason = time.Now().Format(time.RFC3339Nano)
		return rep
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	time.Sleep(130 * time.Millisecond)
	if got := count.Load(); got != 1 {
		t.Fatalf("blocking probe must not overlap; ran %d times", got)
	}
	if s.Latest() != nil {
		t.Fatal("cache should still be empty while first probe is blocked")
	}
	close(gate)
	deadline := time.Now().Add(time.Second)
	for count.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if count.Load() < 3 {
		t.Fatalf("periodic probes did not continue: %d", count.Load())
	}
	snap := s.Latest()
	if snap == nil || snap.ProbedAt.IsZero() {
		t.Fatal("expected non-nil immutable snapshot")
	}

	// UpdateConfig on threshold change triggers a fresh probe and resets interval.
	s.UpdateConfig(Config{Interval: 500 * time.Millisecond, Timeout: time.Second, ProbeToken: "tok2", MinRunnerVersion: "0.14.0"})
	before := count.Load()
	deadline = time.Now().Add(time.Second)
	for count.Load() == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	deadline = time.Now().Add(time.Second)
	for (s.Latest() == nil || s.Latest().ProbeToken != "tok2") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if s.Latest() == nil || s.Latest().ProbeToken != "tok2" {
		t.Fatalf("expected token from updated config, got %+v", s.Latest())
	}
}

func TestSchedulerRecoversPanic(t *testing.T) {
	s := NewScheduler(Config{Interval: time.Hour, Timeout: time.Second})
	s.probeFunc = func(context.Context, Config) domain.RunnerMicrosandboxReport { panic("boom") }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	deadline := time.Now().Add(time.Second)
	for s.Latest() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	got := s.Latest()
	if got == nil || got.Ready || got.ReasonCode != domain.MicrosandboxCodeProbeInternalError {
		t.Fatalf("panic recovery report = %+v", got)
	}
}
