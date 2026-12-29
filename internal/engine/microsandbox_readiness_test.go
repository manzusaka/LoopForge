package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/msbprobe"
	"agentflow/internal/repo"
)

func msbTestReport(token, inst string, msbVersion string, overrides domain.MicrosandboxChecks) *domain.RunnerMicrosandboxReport {
	base := domain.MicrosandboxChecks{
		KVM:           domain.MicrosandboxCheck{Status: "pass", Code: "ok"},
		Runtime:       domain.MicrosandboxCheck{Status: "pass", Code: "ok"},
		DockerBuild:   domain.MicrosandboxCheck{Status: "pass", Code: "ok"},
		RunnerVersion: domain.MicrosandboxCheck{Status: "pass", Code: "ok"},
	}
	return &domain.RunnerMicrosandboxReport{
		ProbeToken: token, InstanceID: inst, ProbedAt: time.Now().UTC(), OS: "linux", Arch: "amd64",
		RunnerVersion: "0.14.0", MsbVersion: msbVersion, Checks: base, ReasonCode: "ok",
	}
}

func addPoolMicrosandboxRunner(t *testing.T, s *repo.Store, id string, labels []string, status string, repFn func(token string) *domain.RunnerMicrosandboxReport) domain.Runner {
	t.Helper()
	now := time.Now().UTC()
	r := domain.Runner{
		ID: id, Name: "pool-node-" + id, OwnerUserID: 0, Labels: labels, OS: "linux", Arch: "amd64",
		RunnerVersion: "0.14.0", Status: status, MaxConcurrency: 1, RunLimit: 10, LastSeenAt: &now,
	}
	if err := s.RegisterRunner(r, false); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Runner(id)
	tok := got.MicrosandboxProbeToken
	if repFn != nil {
		rep := repFn(tok)
		rep.ProbeToken = tok
		rep.InstanceID = id + "-inst"
		if _, err := s.RunnerHeartbeat(id, domain.RunnerHeartbeat{InstanceID: rep.InstanceID, Microsandbox: rep, Version: r.RunnerVersion}, time.Now().UTC(), time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = s.Runner(id)
	return got
}

func TestPlatformMicrosandboxScopeAndAggregation(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := New(s, nil)
	// Disable local execution so pool scope is isolated.
	e.ConfigureExecution("self-inst", "host", 30*time.Second, false)
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: "pool-a", Projects: []string{"proj-1"}})

	// Complementary nodes: A fails docker, B fails KVM; neither is ready. Out-of-scope label fully ready.
	mkRep := func(kvm, docker string) func(string) *domain.RunnerMicrosandboxReport {
		return func(tok string) *domain.RunnerMicrosandboxReport {
			r := msbTestReport(tok, "", "0.8.7", domain.MicrosandboxChecks{})
			r.Checks.KVM = domain.MicrosandboxCheck{Status: kvm, Code: "kvm_missing", Reason: "KVM"}
			if kvm == "pass" {
				r.Checks.KVM = domain.MicrosandboxCheck{Status: "pass", Code: "ok"}
			}
			r.Checks.DockerBuild = domain.MicrosandboxCheck{Status: docker, Code: "docker_build_unavailable", Reason: "Docker"}
			if docker == "pass" {
				r.Checks.DockerBuild = domain.MicrosandboxCheck{Status: "pass", Code: "ok"}
			}
			return r
		}
	}
	addPoolMicrosandboxRunner(t, s, "pa-1", []string{"pool-a"}, domain.RunnerStatusOnline, mkRep("pass", "fail"))
	addPoolMicrosandboxRunner(t, s, "pa-2", []string{"pool-a"}, domain.RunnerStatusOnline, mkRep("fail", "pass"))
	addPoolMicrosandboxRunner(t, s, "other-label", []string{"pool-b"}, domain.RunnerStatusOnline, mkRep("pass", "pass"))
	// Expired worker row must not contribute.
	if err := s.HeartbeatEngineInstance(repo.EngineInstance{InstanceID: "expired-w", Role: "worker", MicrosandboxReport: msbTestReport("b", "expired-w", "0.8.7", domain.MicrosandboxChecks{})}, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}

	time.Sleep(80 * time.Millisecond) // let the 50ms worker lease expire
	st := e.PlatformMicrosandboxNodes("proj-1")
	if st.Contribution != 0 || st.Ready || st.State != domain.MicrosandboxStateNotReady {
		t.Fatalf("complementary nodes must not splice: %+v", st)
	}
	// Selected representative checks must come from one single node: either KVM pass/dock fail (pa-1) OR kvm fail/dock pass (pa-2), never both pass.
	if st.Checks.KVM.Status == "pass" && st.Checks.DockerBuild.Status == "pass" {
		t.Fatalf("spliced all-pass from two nodes: %+v", st)
	}

	// Project outside pool.Projects sees zero scope pool runners -> platform offline (local disabled).
	stOtherProj := e.PlatformMicrosandboxNodes("proj-2")
	if stOtherProj.Contribution != 0 || stOtherProj.State != domain.MicrosandboxStateOffline {
		t.Fatalf("out-of-project pool must not contribute: %+v", stOtherProj)
	}

	// One ready online pool runner -> contribution 1; adding second -> still 1.
	now := time.Now().UTC()
	addPoolMicrosandboxRunner(t, s, "pa-good-1", []string{"pool-a"}, domain.RunnerStatusOnline, func(tok string) *domain.RunnerMicrosandboxReport {
		r := msbTestReport(tok, "pa-good-1", "0.8.7", domain.MicrosandboxChecks{})
		r.ProbedAt = now.Add(-time.Minute)
		return r
	})
	one := e.PlatformMicrosandboxNodes("proj-1")
	if one.Contribution != 1 || !one.Ready || one.State != domain.MicrosandboxStateReady {
		t.Fatalf("one good pool node should contribute 1: %+v", one)
	}
	addPoolMicrosandboxRunner(t, s, "pa-good-2", []string{"pool-a"}, domain.RunnerStatusOnline, func(tok string) *domain.RunnerMicrosandboxReport {
		r := msbTestReport(tok, "pa-good-2", "0.8.7", domain.MicrosandboxChecks{})
		r.ProbedAt = now
		r.MsbVersion = "0.8.7"
		return r
	})
	many := e.PlatformMicrosandboxNodes("proj-1")
	if many.Contribution != 1 || !many.Ready {
		t.Fatalf("multiple good pool nodes still contribute 1: %+v", many)
	}
}

func TestPlatformMicrosandboxWorkersAndLocalMemoryDedup(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := New(s, nil)
	e.ConfigureExecution("self-inst", "host", 30*time.Second, true)
	e.ConfigureCloudRunnerPool(CloudRunnerPool{})

	// Inject local scheduler with controllable report.
	sched := msbprobe.NewScheduler(msbprobe.Config{Interval: time.Hour, Timeout: time.Second, ProbeToken: "boot-self", InstanceID: "self-inst"})
	sched.SetProbeFunc(func(ctx context.Context, cfg msbprobe.Config) domain.RunnerMicrosandboxReport {
		return *msbTestReport("boot-self", "self-inst", "0.8.7", domain.MicrosandboxChecks{})
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.msbProbe = &microsandboxProbeState{sched: sched, bootID: "boot-self"}
	go sched.Run(ctx)
	deadline := time.Now().Add(time.Second)
	for e.currentMicrosandboxReport() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// Also write a DB row for the SAME instance ID with failing report -> must be ignored in favor of local memory.
	failRep := msbTestReport("boot-self", "self-inst", "0.8.7", domain.MicrosandboxChecks{})
	failRep.Ready = false
	failRep.Checks.Runtime = domain.MicrosandboxCheck{Status: "fail", Code: "msb_missing", Reason: "missing"}
	if err := s.HeartbeatEngineInstance(repo.EngineInstance{InstanceID: "self-inst", Role: "worker", MicrosandboxReport: failRep}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.HeartbeatEngineInstance(repo.EngineInstance{InstanceID: "worker-b", Role: "worker", MicrosandboxReport: failRep}, time.Minute); err != nil {
		t.Fatal(err)
	}

	st := e.PlatformMicrosandboxNodes("proj-any")
	if !st.Ready || st.Contribution != 1 {
		t.Fatalf("local ready memory should make platform ready without splicing worker-b: %+v", st)
	}
}

func TestMicrosandboxNodesForProjectPermissionsAndConsistency(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := New(s, nil)
	e.ConfigureExecution("self-inst", "host", 30*time.Second, false)
	e.ConfigureCloudRunnerPool(CloudRunnerPool{})

	now := time.Now().UTC()
	// Reuse default project platform (ID 1 owner user 1).
	projectID := "platform"
	if err := s.PutUser(domain.User{ID: 2, LoginName: "viewer2"}); err != nil {
		t.Fatal(err)
	}
	viewerProj := domain.Project{ID: "proj-view", Name: "viewer proj", OwnerID: 1, Members: []domain.ProjectMember{{UserID: 2, Role: "viewer"}}}
	if err := s.PutProject(viewerProj); err != nil {
		t.Fatal(err)
	}
	archived := domain.Project{ID: "proj-arch", Name: "arch", OwnerID: 1, Members: []domain.ProjectMember{{UserID: 1, Role: "maintainer"}}}
	archived.ArchivedAt = &now
	if err := s.PutProject(archived); err != nil {
		t.Fatal(err)
	}

	// Personal machine owned by user 1 shared to project platform, ready.
	r1 := domain.Runner{ID: "personal-ready", Name: "box", OwnerUserID: 1, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0",
		Status: domain.RunnerStatusOnline, MaxConcurrency: 1, SharedProjectIDs: []string{projectID}, RunLimit: 10, LastSeenAt: &now}
	if err := s.RegisterRunner(r1, false); err != nil {
		t.Fatal(err)
	}
	r1row, _ := s.Runner("personal-ready")
	rep := msbTestReport(r1row.MicrosandboxProbeToken, "inst-1", "0.8.7", domain.MicrosandboxChecks{})
	rep.Ready = true
	if _, err := s.RunnerHeartbeat("personal-ready", domain.RunnerHeartbeat{InstanceID: "inst-1", Microsandbox: rep}, now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRunnerSharedProjects("personal-ready", 1, []string{projectID}); err != nil {
		t.Fatal(err)
	}
	// Owned personal machine NOT shared to project must not appear as candidate.
	r2 := domain.Runner{ID: "unshared-personal", Name: "box", OwnerUserID: 1, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline, MaxConcurrency: 1}
	if err := s.PutRunner(r2); err != nil {
		t.Fatal(err)
	}
	// Maxed-out load (running == runLimit) still Online && Ready.
	if err := s.PutRun(domain.Run{ID: "load-run-1", Status: "running", CreatedAt: now, ExecutionContext: domain.TelemetryContext{ExecutionRunnerID: "personal-ready"}}); err != nil {
		t.Fatal(err)
	}

	nodes, err := e.MicrosandboxNodesForProject(projectID, 1)
	if err != nil {
		t.Fatal(err)
	}
	foundReady := false
	for _, n := range nodes {
		if n.RunnerID == "personal-ready" {
			foundReady = n.Online && n.Msb.Ready && n.Kind == MicrosandboxNodeKindPersonal
			// Compare with page-level EvaluateRunnerMicrosandbox on latest row.
			dbRow, _ := s.Runner(n.RunnerID)
			want := domain.EvaluateRunnerMicrosandbox(dbRow, domain.MicrosandboxThresholds{MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7"})
			if n.Msb.State != want.State || n.Msb.Ready != want.Ready || n.Msb.Checks != want.Checks {
				t.Fatalf("page vs downstream mismatch: %+v vs %+v", n.Msb, want)
			}
		}
		if n.RunnerID == "unshared-personal" {
			t.Fatal("unshared personal machine must not be in project nodes")
		}
	}
	if !foundReady {
		t.Fatalf("personal-ready not found ready in %+v", nodes)
	}

	if _, err := e.MicrosandboxNodesForProject(projectID, 999); !errors.Is(err, repo.ErrRunnerProjectDenied) {
		t.Fatalf("nonmember error = %v", err)
	}
	if _, err := e.MicrosandboxNodesForProject("proj-view", 2); !errors.Is(err, repo.ErrRunnerProjectDenied) {
		t.Fatalf("viewer error = %v", err)
	}
	if _, err := e.MicrosandboxNodesForProject("proj-arch", 1); !errors.Is(err, repo.ErrRunnerProjectDenied) {
		t.Fatalf("archived project error = %v", err)
	}
}

func TestPlatformMicrosandboxPoolRequiredExcludesNonPoolWorkers(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := New(s, nil)
	e.ConfigureExecution("self-inst", "host", 30*time.Second, false)
	e.ConfigureCloudRunnerPool(CloudRunnerPool{Label: "req-pool", Projects: []string{"proj-1"}, Required: true})

	// A live non-pool worker is healthy for Microsandbox, but this project mandates cloud pool runners only.
	rep := msbTestReport("b", "other-worker-inst", "0.8.7", domain.MicrosandboxChecks{})
	if err := s.HeartbeatEngineInstance(repo.EngineInstance{InstanceID: "other-worker-inst", Role: "worker", MicrosandboxReport: rep}, time.Minute); err != nil {
		t.Fatal(err)
	}
	st := e.PlatformMicrosandboxNodes("proj-1")
	if st.Ready || st.Contribution != 0 {
		t.Fatalf("pool-required project must exclude non-pool local/worker nodes: %+v", st)
	}
	// Other project not requiring pool can use this worker.
	st2 := e.PlatformMicrosandboxNodes("proj-other")
	if !st2.Ready || st2.Contribution != 1 {
		t.Fatalf("non-pool-required project should include ready worker: %+v", st2)
	}
}
