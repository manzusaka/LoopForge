package httpapi

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
)

// AC-13 / AC-23: server-side admission re-judges at start time and cannot be
// bypassed by skipping preflight or calling /api/runs or dispatch directly.
func TestHTTPMicrosandboxAdmissionBypassesPreflight(t *testing.T) {
	fx := newSelFixture(t)
	fx.f.e.ConfigureExecution("msb-bypass", "host", time.Minute, false)
	runner := domain.Runner{
		ID: "msb-bypass-runner-a", Name: "Bypass A", OwnerUserID: fx.owner.ID,
		OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0", Status: domain.RunnerStatusOnline,
		Runtimes: []domain.RunnerRuntime{
			{Provider: "terminal", Status: domain.RuntimeStatusOnline},
			{Provider: "codex", Status: domain.RuntimeStatusOnline, AuthMode: domain.RuntimeAuthLocal},
		},
	}
	if err := fx.f.s.RegisterRunner(runner, false); err != nil {
		t.Fatal(err)
	}
	if err := fx.f.s.SetRunnerSharedProjects(runner.ID, fx.owner.ID, []string{selProj1}); err != nil {
		t.Fatal(err)
	}
	// Ready runner B also present: fixed runner A must never switch to B.
	runnerB := domain.Runner{ID: "msb-bypass-runner-b", Name: "Bypass B", OwnerUserID: fx.owner.ID, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0", Status: domain.RunnerStatusOnline}
	if err := fx.f.s.RegisterRunner(runnerB, false); err != nil {
		t.Fatal(err)
	}
	setConversationRunnerMSBState(t, fx.f.s, runnerB.ID, "ready")
	setConversationRunnerMSBState(t, fx.f.s, runner.ID, "ready")

	repoDef := domain.Repository{ID: "msb-bypass-repo", ProjectID: selProj1, Name: "bypass-repo", Provider: domain.RepositoryProviderHTTPS, CloneURL: "https://git.example.test/bypass.git", DefaultBranch: "main"}
	if err := fx.f.s.PutRepository(repoDef); err != nil {
		t.Fatal(err)
	}
	msb := fx.msbA
	wf := domain.WorkflowDefinition{
		ID: "msb-bypass-wf", Name: "MSB Bypass WF", ProjectID: selProj1, Version: 1, Status: "published",
		AutoSelectSandbox: false, SandboxProfileID: msb.ID,
		Nodes: []domain.WorkflowNode{{ID: "n1", Name: "Build", Type: "script", ScriptLanguage: "shell", Script: "true", ExecutionRunnerID: runner.ID}},
	}
	if err := fx.f.s.PutWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	issue := domain.Issue{ID: "msb-bypass-issue", ProjectID: selProj1, Title: "bypass", Status: "todo", WorkflowID: wf.ID, RepositoryID: repoDef.ID, ExecutionRunnerID: runner.ID}
	if err := fx.f.s.PutIssue(issue); err != nil {
		t.Fatal(err)
	}

	// 1. Preflight passes while A ready.
	preOK := requestJSONAuthed[engine.SOPRunPreflight](t, fx.f.h, fx.owner, http.MethodPost, "/api/runs/preflight",
		map[string]any{"workflowId": wf.ID, "projectId": selProj1, "repositoryId": repoDef.ID}, http.StatusOK)
	if preOK.Blocker != "" {
		t.Fatalf("expected ready preflight ok, got blocker=%q", preOK.Blocker)
	}

	// 2. A loses readiness after preflight -> /api/runs must reject with non-201 and no new run.
	setConversationRunnerMSBState(t, fx.f.s, runner.ID, "unready")
	runsBefore := len(fx.f.s.Runs())
	rec := selReq(t, fx.f, fx.owner, http.MethodPost, "/api/runs", map[string]any{"workflowId": wf.ID, "projectId": selProj1, "repositoryId": repoDef.ID})
	if rec.Code == http.StatusCreated || rec.Code < 400 {
		t.Fatalf("AC-13 /api/runs must reject unready A after preflight: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Microsandbox") && !strings.Contains(rec.Body.String(), "未就绪") {
		t.Fatalf("expected MSB reason in error, got %s", rec.Body.String())
	}
	if len(fx.f.s.Runs()) != runsBefore {
		t.Fatal("AC-13 rejected /api/runs created run rows")
	}

	// 3. Direct dispatch bypassing preflight on unready A -> no run created.
	dispRec := selReq(t, fx.f, fx.owner, http.MethodPost, "/api/issues/"+issue.ID+"/dispatch", map[string]any{"rerun": true})
	if dispRec.Code == http.StatusCreated || dispRec.Code < 400 {
		t.Fatalf("AC-13 dispatch must reject unready A: status=%d body=%s", dispRec.Code, dispRec.Body.String())
	}
	if len(fx.f.s.Runs()) != runsBefore {
		t.Fatal("AC-13 rejected dispatch created run rows")
	}

	// 4. Docker sandbox remains untouched and explicit preferred not modified by rejection.
	asset, ok := fx.f.s.Sandbox(msb.ID)
	if !ok || asset.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatal("MSB asset changed after rejection")
	}
}

// AC-22: cancelling a queued Microsandbox run via /api/runs/:id/cancel keeps the
// record, releases no phantom slot and never starts it on later promotions.
func TestHTTPMicrosandboxQueuedCancelNeverPromotes(t *testing.T) {
	fx := newSelFixture(t)
	fx.f.e.ConfigureExecution("msb-cancel", "host", time.Minute, false)
	runner := domain.Runner{ID: "msb-cancel-runner", Name: "Cancel R", OwnerUserID: fx.owner.ID, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0", Status: domain.RunnerStatusOnline}
	if err := fx.f.s.RegisterRunner(runner, false); err != nil {
		t.Fatal(err)
	}
	if err := fx.f.s.SetRunnerRunLimit(runner.ID, 1); err != nil {
		t.Fatal(err)
	}
	setConversationRunnerMSBState(t, fx.f.s, runner.ID, "ready")
	msbSpec := &domain.RunnerSandboxSpec{Profile: fx.msbA}

	// Fixed bucket queued run.
	if err := fx.f.s.PutRun(domain.Run{ID: "msb-cancel-occ", Status: "running", CreatedAt: time.Now().UTC(),
		ExecutionContext: domain.TelemetryContext{ProjectID: selProj1, ResponsibleUserID: fx.owner.ID, ExecutionRunnerID: runner.ID}}); err != nil {
		t.Fatal(err)
	}
	fq := domain.Run{ID: "msb-fixed-queued", Status: "running", CreatedAt: time.Now().UTC(),
		ExecutionContext: domain.TelemetryContext{ProjectID: selProj1, ResponsibleUserID: fx.owner.ID, ExecutionRunnerID: runner.ID},
		WorkflowSnapshot: domain.WorkflowDefinition{SandboxSnapshot: msbSpec}}
	if err := fx.f.s.PutRun(fq); err != nil {
		t.Fatal(err)
	}
	// Elastic project-auto bucket queued run.
	eq := domain.Run{ID: "msb-elastic-queued", Status: "running", CreatedAt: time.Now().UTC(),
		ExecutionContext: domain.TelemetryContext{ProjectID: selProj1, ResponsibleUserID: fx.owner.ID, ExecutionPool: domain.ExecutionPoolProjectAuto},
		WorkflowSnapshot: domain.WorkflowDefinition{SandboxSnapshot: msbSpec}, Repositories: nil}
	if err := fx.f.s.EnqueueProjectAutoRun(eq); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"msb-fixed-queued", "msb-elastic-queued"} {
		got, _ := fx.f.s.RunState(id)
		if got.Status != "queued" {
			t.Fatalf("precondition %s queued, got %s", id, got.Status)
		}
		res := requestJSONAuthed[map[string]any](t, fx.f.h, fx.owner, http.MethodPost, "/api/runs/"+id+"/cancel", map[string]any{}, http.StatusOK)
		_ = res
		after, _ := fx.f.s.RunState(id)
		if after.Status != "cancelled" || after.AdmissionState != "unstarted" {
			t.Fatalf("AC-22 %s expected cancelled/unstarted, got %s/%s", id, after.Status, after.AdmissionState)
		}
	}

	// Release occupier and run repeated promotions.
	occ, _ := fx.f.s.RunState("msb-cancel-occ")
	occ.Status = "succeeded"
	if err := fx.f.s.PutRun(occ); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := fx.f.s.PromoteQueuedRuns(); err != nil {
			t.Fatal(err)
		}
	}
	loads, _ := fx.f.s.LoadSnapshots([]string{runner.ID})
	for _, id := range []string{"msb-fixed-queued", "msb-elastic-queued"} {
		after, _ := fx.f.s.RunState(id)
		if after.Status != "cancelled" || after.AdmissionState != "unstarted" {
			t.Fatalf("cancelled %s promoted later: %s/%s", id, after.Status, after.AdmissionState)
		}
		for _, ev := range after.Events {
			if ev.Type == "run.started" {
				t.Fatalf("cancelled run has run.started event: %+v", after.Events)
			}
		}
	}
	if loads["runner:"+runner.ID].OccupiedRuns != 0 {
		t.Fatalf("cancelled runs must not consume occupied slots: %+v", loads)
	}
}
