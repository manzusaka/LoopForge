package repo

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"agentflow/internal/domain"
)

func msbPassReport(token, inst string, probedAt time.Time, ready bool) *domain.RunnerMicrosandboxReport {
	chk := domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckPass, Code: "ok"}
	checks := domain.MicrosandboxChecks{KVM: chk, Runtime: chk, DockerBuild: chk, RunnerVersion: chk}
	if !ready {
		chk = domain.MicrosandboxCheck{Status: domain.MicrosandboxCheckFail, Code: "msb_missing", Reason: "缺少 msb"}
		checks.Runtime = chk
	}
	return &domain.RunnerMicrosandboxReport{
		ProbeToken: token, InstanceID: inst, ProbedAt: probedAt, OS: "linux", Arch: "amd64",
		RunnerVersion: "0.14.0", MsbVersion: "0.8.7", Ready: ready, Checks: checks, ReasonCode: "ok",
	}
}

func TestRunnerMicrosandboxPersistenceAndTokenRotation(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	r := domain.Runner{ID: "r-msb", Name: "box", OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline,
		OwnerUserID: 1, MaxConcurrency: 1, LastSeenAt: &now}
	if err := s.RegisterRunner(r, false); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Runner(r.ID)
	token := got.MicrosandboxProbeToken
	if token == "" {
		t.Fatal("register must issue non-empty probe token")
	}

	tok2, err := s.RunnerHeartbeat(r.ID, domain.RunnerHeartbeat{InstanceID: "inst-1", Microsandbox: msbPassReport(token, "inst-1", now, true), Version: "0.14.0"}, now.Add(time.Minute), now.Add(time.Hour))
	if err != nil || tok2 != token {
		t.Fatalf("first heartbeat failed: %q %v", tok2, err)
	}
	// Three repeated cached reports must keep probedAt unchanged.
	for i := 0; i < 3; i++ {
		tok, err := s.RunnerHeartbeat(r.ID, domain.RunnerHeartbeat{InstanceID: "inst-1", Microsandbox: msbPassReport(token, "inst-1", now, true)}, now.Add(2*time.Minute).Add(time.Duration(i)*time.Second), now.Add(time.Hour))
		if err != nil || tok != token {
			t.Fatalf("repeat heartbeat failed: %v", err)
		}
	}
	got, _ = s.Runner(r.ID)
	if got.MicrosandboxReport == nil || !got.MicrosandboxReport.ProbedAt.Equal(now) || got.MicrosandboxProbeToken != token {
		t.Fatalf("cached report probedAt changed: %+v", got.MicrosandboxReport)
	}

	// Older probedAt and wrong token are rejected without failing heartbeat.
	older := now.Add(-time.Minute)
	if _, err := s.RunnerHeartbeat(r.ID, domain.RunnerHeartbeat{InstanceID: "inst-1", Microsandbox: msbPassReport(token, "inst-1", older, false)}, now.Add(3*time.Second), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunnerHeartbeat(r.ID, domain.RunnerHeartbeat{InstanceID: "inst-1", Microsandbox: msbPassReport("wrong-token", "inst-1", now.Add(time.Hour), false)}, now.Add(4*time.Second), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Runner(r.ID)
	if !got.MicrosandboxReport.ProbedAt.Equal(now) || !got.MicrosandboxReport.Ready {
		t.Fatalf("stale/wrong token report overwrote valid report: %+v", got.MicrosandboxReport)
	}

	// PutRunner maintenance write must preserve report and token.
	if err := s.PutRunner(got); err != nil {
		t.Fatal(err)
	}
	afterPut, _ := s.Runner(r.ID)
	if afterPut.MicrosandboxReport == nil || afterPut.MicrosandboxProbeToken != token {
		t.Fatalf("PutRunner clobbered report: %+v", afterPut)
	}

	// New instanceId (restart over existing session) invalidates old success immediately and keeps history time.
	newInstAt := now.Add(10 * time.Minute)
	newTok, err := s.RunnerHeartbeat(r.ID, domain.RunnerHeartbeat{InstanceID: "inst-2"}, newInstAt, now.Add(2*time.Hour))
	if err != nil || newTok == "" || newTok == token {
		t.Fatalf("instance change must rotate token: %q %v", newTok, err)
	}
	afterRestart, _ := s.Runner(r.ID)
	if afterRestart.MicrosandboxReport == nil || !afterRestart.MicrosandboxReport.ProbedAt.Equal(now) {
		t.Fatalf("historical probedAt should be retained: %+v", afterRestart.MicrosandboxReport)
	}
	// A stale-token pass sent after rotation must not become ready; old report also has old token so token mismatch.
	// Next heartbeat with new token must NOT rotate again (no token ping-pong).
	stayTok, err := s.RunnerHeartbeat(r.ID, domain.RunnerHeartbeat{InstanceID: "inst-2", Microsandbox: msbPassReport("old-wrong", "inst-2", now.Add(11*time.Minute), true)}, newInstAt.Add(time.Second), now.Add(2*time.Hour))
	if err != nil || stayTok != newTok {
		t.Fatalf("token rotated repeatedly for same instance: %q vs %q", stayTok, newTok)
	}
	acceptedTok, err := s.RunnerHeartbeat(r.ID, domain.RunnerHeartbeat{InstanceID: "inst-2", Microsandbox: msbPassReport(newTok, "inst-2", now.Add(12*time.Minute), true)}, newInstAt.Add(2*time.Second), now.Add(2*time.Hour))
	if err != nil || acceptedTok != newTok {
		t.Fatalf("new token report rejected: %v", err)
	}
	accepted, _ := s.Runner(r.ID)
	if accepted.MicrosandboxReport == nil || !accepted.MicrosandboxReport.Ready || accepted.MicrosandboxReport.ProbeToken != newTok || !accepted.MicrosandboxReport.ProbedAt.Equal(now.Add(12*time.Minute)) {
		t.Fatalf("new instance report not persisted: %+v", accepted.MicrosandboxReport)
	}

	// Offline then online heartbeat (without register) rotates token and requires fresh probe.
	if err := s.MarkRunnerOffline(r.ID, newInstAt.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	recTok, err := s.RunnerHeartbeat(r.ID, domain.RunnerHeartbeat{InstanceID: "inst-2", Microsandbox: msbPassReport(newTok, "inst-2", now.Add(12*time.Minute), true)}, newInstAt.Add(4*time.Minute), now.Add(3*time.Hour))
	if err != nil || recTok == newTok {
		t.Fatalf("offline recovery must rotate token: %v", err)
	}
	recRow, _ := s.Runner(r.ID)
	st := domain.EvaluateRunnerMicrosandbox(recRow, domain.MicrosandboxThresholds{MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7"})
	if st.Ready || !st.AwaitingReprobe {
		t.Fatalf("old success must not be ready after offline recovery: %+v", st)
	}

	// Re-register clears report and rotates token.
	if err := s.RegisterRunner(domain.Runner{ID: r.ID, Name: r.Name, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline, OwnerUserID: 1, MaxConcurrency: 1, MicrosandboxProbeToken: "reg-token"}, true); err != nil {
		t.Fatal(err)
	}
	regRow, _ := s.Runner(r.ID)
	if regRow.MicrosandboxReport != nil || regRow.MicrosandboxProbeToken != "reg-token" {
		t.Fatalf("register must reset report and set token: %+v %s", regRow.MicrosandboxReport, regRow.MicrosandboxProbeToken)
	}
	if _, err := s.RunnerHeartbeat("does-not-exist", domain.RunnerHeartbeat{}, now, now.Add(time.Hour)); !errors.Is(err, ErrRunnerNotFound) {
		t.Fatalf("missing heartbeat err = %v", err)
	}
}

func TestRunnerMicrosandboxConcurrentOldTokenDoesNotOverwrite(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC()
	if err := s.RegisterRunner(domain.Runner{ID: "r-conc", Name: "c", OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline, MaxConcurrency: 1, LastSeenAt: &now, MicrosandboxProbeToken: "tokA"}, false); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, _ = s.RunnerHeartbeat("r-conc", domain.RunnerHeartbeat{InstanceID: "inst", Microsandbox: msbPassReport("tokA", "inst", now.Add(time.Duration(i)*time.Second), true)}, now.Add(time.Duration(i)*time.Second), now.Add(time.Hour))
		}(i)
		go func() {
			defer wg.Done()
			// Heartbeats from the same instance with token tokA remain valid; external row token overwrite via wrong token rejected.
			_, _ = s.RunnerHeartbeat("r-conc", domain.RunnerHeartbeat{InstanceID: "inst", Microsandbox: msbPassReport("tokB", "inst", now.Add(time.Hour), false)}, now.Add(2*time.Second), now.Add(time.Hour))
		}()
	}
	wg.Wait()
	got, _ := s.Runner("r-conc")
	if got.MicrosandboxReport == nil || got.MicrosandboxReport.ProbeToken != "tokA" {
		t.Fatalf("wrong token overwrote report: %+v", got.MicrosandboxReport)
	}
}

func TestEngineInstanceMicrosandboxHeartbeat(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rep := msbPassReport("boot-1", "boot-1", time.Now().UTC(), true)
	if err := s.HeartbeatEngineInstance(EngineInstance{InstanceID: "w1", Role: "worker", ControlURL: "http://127.0.0.1:1", MicrosandboxReport: rep}, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	live, err := s.LiveEngineInstancesWithMicrosandbox(time.Now().UTC())
	if err != nil || len(live) != 1 || live[0].MicrosandboxReport == nil || !live[0].MicrosandboxReport.Ready {
		t.Fatalf("live worker report missing: %+v %v", live, err)
	}
	// Restart first beat with nil report clears previous success in the same row.
	if err := s.HeartbeatEngineInstance(EngineInstance{InstanceID: "w1", Role: "worker", ControlURL: "http://127.0.0.1:1", MicrosandboxReport: nil}, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	live, _ = s.LiveEngineInstancesWithMicrosandbox(time.Now().UTC())
	if len(live) != 1 || live[0].MicrosandboxReport != nil {
		t.Fatalf("nil restart report did not clear old success: %+v", live)
	}
}

func TestMySQLRunnerMicrosandboxJSONAndLocking(t *testing.T) {
	dsn := os.Getenv("AGENTFLOW_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("AGENTFLOW_TEST_MYSQL_DSN is not set")
	}
	s, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id := "msb-mysql-" + fmt.Sprintf("%d", time.Now().UnixNano())
	defer s.DB.Where("id = ?", id).Delete(&runnerRow{})
	if err := s.RegisterRunner(domain.Runner{ID: id, Name: "mysql-msb", OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline, MaxConcurrency: 1, LastSeenAt: func() *time.Time { t := time.Now().UTC(); return &t }(), MicrosandboxProbeToken: "tok-init"}, false); err != nil {
		t.Fatal(err)
	}
	tok, _ := s.RunnerHeartbeat(id, domain.RunnerHeartbeat{InstanceID: "inst-a", Microsandbox: msbPassReport("tok-init", "inst-a", time.Now().UTC(), true)}, time.Now().UTC().Add(time.Second), time.Now().UTC().Add(time.Hour))
	if tok != "tok-init" {
		t.Fatalf("token = %s", tok)
	}
	// Concurrent heartbeats mixing current token and stale token must preserve the current-token report.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, err := s.RunnerHeartbeat(id, domain.RunnerHeartbeat{InstanceID: "inst-a", Microsandbox: msbPassReport("tok-init", "inst-a", time.Now().UTC().Add(time.Duration(2+i)*time.Second), true)}, time.Now().UTC().Add(time.Duration(10+i)*time.Second), time.Now().UTC().Add(time.Hour))
			if err != nil {
				t.Errorf("heartbeat current token failed: %v", err)
			}
		}(i)
		go func() {
			defer wg.Done()
			_, _ = s.RunnerHeartbeat(id, domain.RunnerHeartbeat{InstanceID: "inst-a", Microsandbox: msbPassReport("tok-stale", "inst-a", time.Now().UTC().Add(time.Hour), false)}, time.Now().UTC().Add(20*time.Second), time.Now().UTC().Add(time.Hour))
		}()
	}
	wg.Wait()
	got, ok := s.Runner(id)
	if !ok || got.MicrosandboxReport == nil || got.MicrosandboxReport.ProbeToken != "tok-init" {
		t.Fatalf("MySQL JSON report corrupted: %+v", got)
	}
	// Rotate via new instance ID and persist a new-token report under FOR UPDATE row lock.
	newTok, err := s.RunnerHeartbeat(id, domain.RunnerHeartbeat{InstanceID: "inst-b"}, time.Now().UTC().Add(40*time.Second), time.Now().UTC().Add(time.Hour))
	if err != nil || newTok == "tok-init" {
		t.Fatalf("expected token rotation, got %q err=%v", newTok, err)
	}
	finalProbedAt := time.Now().UTC().Add(45 * time.Second)
	finalTok, err := s.RunnerHeartbeat(id, domain.RunnerHeartbeat{InstanceID: "inst-b", Microsandbox: msbPassReport(newTok, "inst-b", finalProbedAt, true)}, time.Now().UTC().Add(50*time.Second), time.Now().UTC().Add(time.Hour))
	if err != nil || finalTok != newTok {
		t.Fatalf("final heartbeat err=%v tok=%s", err, finalTok)
	}
	finalRow, _ := s.Runner(id)
	if finalRow.MicrosandboxReport == nil || !finalRow.MicrosandboxReport.Ready || finalRow.MicrosandboxReport.InstanceID != "inst-b" || !finalRow.MicrosandboxReport.ProbedAt.Equal(finalProbedAt) {
		t.Fatalf("final report mismatch: %+v", finalRow.MicrosandboxReport)
	}
}

func TestRunnerHeartbeatCodebuddyDefaultsToPersonalWithoutStoredAuthMode(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC()
	if err := s.PutRunner(domain.Runner{ID: "r-cb-default", OwnerUserID: 1, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline, MaxConcurrency: 1,
		Runtimes: []domain.RunnerRuntime{{Provider: "codebuddy", Status: domain.RuntimeStatusOnline, AuthMode: ""}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunnerHeartbeat("r-cb-default", domain.RunnerHeartbeat{Runtimes: []domain.RunnerRuntime{{Provider: "codebuddy", Status: domain.RuntimeStatusOnline, AuthMode: ""}}}, now.Add(time.Second), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Runner("r-cb-default")
	if len(got.Runtimes) != 1 || got.Runtimes[0].AuthMode != domain.RuntimeAuthPersonal {
		t.Fatalf("codebuddy default AuthMode = %+v, want personal", got.Runtimes)
	}
}
