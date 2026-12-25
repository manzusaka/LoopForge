package repo

import (
	"testing"
	"time"

	"agentflow/internal/domain"
)

func TestRunnerMicrosandboxCapabilityPersistsAcrossRegistrationAndHeartbeat(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	runner := domain.Runner{ID: "micro-runner", Name: "KVM", OS: "linux", Status: domain.RunnerStatusOnline, MicrosandboxAvailable: true}
	if err := s.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Runner(runner.ID); !ok || !got.MicrosandboxAvailable {
		t.Fatalf("registration capability = %+v, ok=%v", got, ok)
	}
	now := time.Now().UTC()
	if err := s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{}, now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Runner(runner.ID); got.MicrosandboxAvailable {
		t.Fatal("an old heartbeat without the optional capability must read as false")
	}
	if err := s.RunnerHeartbeat(runner.ID, domain.RunnerHeartbeat{MicrosandboxAvailable: true}, now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Runner(runner.ID); !got.MicrosandboxAvailable {
		t.Fatal("heartbeat capability was not persisted")
	}
}
