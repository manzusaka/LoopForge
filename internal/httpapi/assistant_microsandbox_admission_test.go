package httpapi

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
)

func putConversationAdmissionMSB(t *testing.T, s *repo.Store, id, projectID string) domain.SandboxProfile {
	t.Helper()
	return msbAutoPutAsset(t, s, domain.SandboxProfile{
		ID: id, Name: id, ProjectID: projectID, Driver: domain.SandboxDriverMicrosandbox,
		Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"},
	})
}

func putConversationAdmissionRunner(t *testing.T, s *repo.Store, id string, owner int64, projectID string, runLimit int) domain.Runner {
	t.Helper()
	r := domain.Runner{ID: id, Name: id, OwnerUserID: owner, OS: "linux", Arch: "amd64", RunnerVersion: "99.0.0", Status: domain.RunnerStatusOnline}
	if err := s.RegisterRunner(r, false); err != nil {
		t.Fatal(err)
	}
	if owner > 0 && projectID != "" {
		if err := s.SetRunnerSharedProjects(id, owner, []string{projectID}); err != nil {
			t.Fatal(err)
		}
	}
	if runLimit > 0 {
		if err := s.SetRunnerRunLimit(id, runLimit); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func conversationSessionForRunner(t *testing.T, s *repo.Store, u domain.User, projectID, sessionID, runnerID string) *AgentToolSession {
	t.Helper()
	sess := msbAutoNewChat(t, s, u, projectID, sessionID)
	setChatExecutionRunner(t, s, u.ID, sessionID, runnerID)
	sess.ExpiresAt = time.Now().Add(5 * time.Minute)
	return sess
}

func callOpenTool(t *testing.T, gw agentToolGateway, sess *AgentToolSession, args map[string]any) map[string]any {
	t.Helper()
	rawArgs, _ := json.Marshal(args)
	rawParams, _ := json.Marshal(map[string]any{"name": "workbench_workspace_open", "arguments": json.RawMessage(rawArgs)})
	res, err := gw.callTool(context.Background(), sess, rawParams)
	if err != nil {
		t.Fatalf("callTool transport err: %v", err)
	}
	return res
}

func TestConversationMicrosandboxAdmissionOpenAndReuse(t *testing.T) {
	fx := newSelFixture(t)
	fx.f.e.ConfigureExecution("msb-conv-adm", "host", time.Minute, false)
	s := fx.f.s
	gw := agentToolGateway{deps: &deps{repo: s, engine: fx.f.e}}

	a := putConversationAdmissionRunner(t, s, "conv-adm-a", fx.owner.ID, selProj1, 5)
	b := putConversationAdmissionRunner(t, s, "conv-adm-b", fx.owner.ID, selProj1, 5)
	setConversationRunnerMSBState(t, s, a.ID, "ready")
	setConversationRunnerMSBState(t, s, b.ID, "ready")

	msb1 := putConversationAdmissionMSB(t, s, "conv-adm-msb-1", selProj1)
	msb2 := putConversationAdmissionMSB(t, s, "conv-adm-msb-2", selProj1)
	dockerBox := msbAutoPutAsset(t, s, domain.SandboxProfile{ID: "conv-adm-docker", Name: "conv docker", ProjectID: selProj1, Driver: domain.SandboxDriverDocker, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine\n"}})

	// Session bound to A with MSB preference.
	if _, err := s.PutAssistantPreferences(fx.owner.ID, domain.AssistantPreferences{WorkspaceDriver: domain.SandboxDriverMicrosandbox}); err != nil {
		t.Fatal(err)
	}
	sess := conversationSessionForRunner(t, s, fx.owner, selProj1, "conv-adm-chat", a.ID)
	first, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{SandboxID: msb1.ID})
	if err != nil {
		t.Fatalf("initial ready MSB workspace open failed: %v", err)
	}
	if first.Run.ExecutionContext.ExecutionRunnerID != a.ID || first.Run.Status != "waiting" {
		t.Fatalf("unexpected first workspace binding: %+v", first.Run)
	}
	frozenBefore := first.Run.WorkflowSnapshot.SandboxSnapshot

	// AC-06: A loses readiness (Doctor/Docker fail), B ready: opening a NEW MSB environment must fail via isError:true.
	setConversationRunnerMSBState(t, s, a.ID, "unready")
	runsBefore := len(s.Runs())
	res := callOpenTool(t, gw, sess, map[string]any{"sandboxProfileId": msb2.ID})
	if res["isError"] != true {
		t.Fatalf("AC-06 workbench_workspace_open expected isError:true, got %+v", res)
	}
	rawRes, _ := json.Marshal(res)
	if !strings.Contains(string(rawRes), "Microsandbox") {
		t.Fatalf("expected MSB reason in tool text, got %s", rawRes)
	}
	convAfter, _ := s.AssistantSession(fx.owner.ID, sess.ChatSessionID)
	if convAfter.WorkspaceRunID != first.Run.ID || sess.workspaceRunID != first.Run.ID {
		t.Fatalf("AC-06 failed open changed binding: conv=%q sess=%q want %q", convAfter.WorkspaceRunID, sess.workspaceRunID, first.Run.ID)
	}
	if len(s.Runs()) != runsBefore {
		t.Fatalf("AC-06 rejected new MSB open must not create any run rows: %d -> %d", runsBefore, len(s.Runs()))
	}
	wsStill, _ := s.RunState(first.Run.ID)
	if wsStill.Status != "waiting" || !wsStill.WorkspaceCleanedAt.IsZero() || wsStill.CancelRequested {
		t.Fatalf("old workspace mutated on rejected open: %+v", wsStill)
	}
	// Ordinary platform Q&A remains available: session not put into workspaceStartFailed fallback and runtime mode untouched.
	if s_sess := sess.workspaceStartFailed.Load(); s_sess || sess.RuntimeMode == domain.AssistantModeWorkspace {
		t.Fatalf("failed MSB open must not poison ordinary Q&A fallback state: startFailed=%v mode=%s", s_sess, sess.RuntimeMode)
	}
	// Docker open on A still works while MSB unready (AC-05 unaffected driver).
	dockerOpen, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{SandboxID: dockerBox.ID})
	if err != nil || dockerOpen.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverDocker {
		t.Fatalf("Docker workspace open must not be affected by MSB failure: err=%v", err)
	}
	// Restore A ready: open MSB2 works with original asset and driver (AC-24 conversation side).
	setConversationRunnerMSBState(t, s, a.ID, "ready")
	sess.RuntimeMode = domain.AssistantModePlatform // ensure mode not blocking open
	boundMSB2, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{SandboxID: msb2.ID})
	if err != nil || boundMSB2.Run.WorkflowSnapshot.SandboxProfileID != msb2.ID || boundMSB2.Run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatalf("recovery open of MSB2 failed: %+v err=%v", boundMSB2.Run, err)
	}

	// AC-08: reuse a running workspace (MSB1 back after MSB2) while A diagnosis worsens -> no recheck on direct reuse.
	_ = frozenBefore
	sessBack, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{SandboxID: msb2.ID})
	if err != nil || !sessBack.Reused {
		t.Fatalf("expected reuse current MSB2 workspace: %+v err=%v", sessBack, err)
	}
	snapBeforeLiveReuse := domain.CloneSandboxProfile(sessBack.Run.WorkflowSnapshot.SandboxSnapshot.Profile)
	setConversationRunnerMSBState(t, s, a.ID, "unready")
	liveReuse, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{})
	if err != nil || !liveReuse.Reused || liveReuse.Run.ID != boundMSB2.Run.ID {
		t.Fatalf("AC-08 live workspace reuse must succeed without MSB recheck: %+v err=%v", liveReuse, err)
	}
	gotFrozen := liveReuse.Run.WorkflowSnapshot.SandboxSnapshot
	if gotFrozen == nil || !reflect.DeepEqual(snapBeforeLiveReuse, gotFrozen.Profile) {
		t.Fatalf("AC-08 frozen snapshot changed during reuse: %+v", gotFrozen)
	}
	// Switching away then back via choice.SandboxID to MSB1 while MSB1 old workspace is still live/waiting -> also live reuse.
	// Switch to another workspace (back to msb1) then set doctor fail -> live reuse of MSB1 also skips check.
	// Make MSB1 uncleaned and live (it is still waiting): switching back to MSB1 is a live instance reuse.
	setConversationRunnerMSBState(t, s, a.ID, "ready")
	toMSB1, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{SandboxID: msb1.ID})
	if err != nil {
		t.Fatalf("switch back to live MSB1 failed: %v", err)
	}
	setConversationRunnerMSBState(t, s, a.ID, "unready")
	liveMSB1Again, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{})
	if err != nil || liveMSB1Again.Run.ID != toMSB1.Run.ID {
		t.Fatalf("reusing current live MSB1 must not recheck MSB readiness: %+v err=%v", liveMSB1Again, err)
	}
}

func TestConversationMicrosandboxLoopCapacityDoesNotLimitConversation(t *testing.T) {
	fx := newSelFixture(t)
	s := fx.f.s
	fx.f.e.ConfigureExecution("msb-conv-cap", "host", time.Minute, false)
	a := putConversationAdmissionRunner(t, s, "conv-cap-a", fx.owner.ID, selProj1, 1) // RunLimit=1
	setConversationRunnerMSBState(t, s, a.ID, "ready")
	msb := msbAutoPutAsset(t, s, domain.SandboxProfile{ID: "conv-cap-msb", Name: "conv-cap-msb", ProjectID: selProj1, Shared: true, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine\n"}})

	// Occupy the single LOOP slot on A with a LOOP run.
	occ := domain.Run{ID: "conv-cap-loop-occ", Status: "running", CreatedAt: time.Now().UTC(),
		ExecutionContext: domain.TelemetryContext{ProjectID: selProj1, ResponsibleUserID: fx.owner.ID, ExecutionRunnerID: a.ID}}
	if err := s.PutRun(occ); err != nil {
		t.Fatal(err)
	}
	occGot, _ := s.RunState(occ.ID)
	if occGot.Status != "running" {
		t.Fatalf("expected occupier running, got %s", occGot.Status)
	}
	loadsBefore, _ := s.LoadSnapshots([]string{a.ID})
	if loadsBefore["runner:"+a.ID].OccupiedRuns != 1 {
		t.Fatalf("expected occupied=1, got %+v", loadsBefore)
	}

	gw := agentToolGateway{deps: &deps{repo: s, engine: fx.f.e}}
	// 1. Project conversation.
	projSess := conversationSessionForRunner(t, s, fx.owner, selProj1, "cap-proj-chat", a.ID)
	// 2. Personal conversation (bound to same runner A).
	persSess := conversationSessionForRunner(t, s, fx.owner, "", "cap-pers-chat", a.ID)
	// 3. Task-style ordinary session (ProjectID set, RunID empty like executeAssistantTask).
	taskSess := conversationSessionForRunner(t, s, fx.owner, selProj1, "cap-task-chat", a.ID)

	for i, sess := range []*AgentToolSession{projSess, persSess, taskSess} {
		bound, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{SandboxID: msb.ID})
		if err != nil {
			t.Fatalf("case %d conversation workspace blocked by LOOP capacity: %v", i, err)
		}
		if bound.Run.Status != "waiting" || !bound.Run.IsWorkspace() {
			t.Fatalf("case %d expected waiting workspace, got status=%s kind=%s", i, bound.Run.Status, bound.Run.Kind)
		}
	}
	loadsAfter, _ := s.LoadSnapshots([]string{a.ID})
	if loadsAfter["runner:"+a.ID].OccupiedRuns != 1 || loadsAfter["runner:"+a.ID].QueuedRuns != 0 {
		t.Fatalf("AC-07 conversation workspaces must not consume or queue LOOP slots: before=%+v after=%+v", loadsBefore, loadsAfter)
	}
}

func TestConversationMicrosandboxStoppedAndBorrowedWorkspaceRecheck(t *testing.T) {
	fx := newSelFixture(t)
	s := fx.f.s
	fx.f.e.ConfigureExecution("msb-conv-rec", "host", time.Minute, false)
	a := putConversationAdmissionRunner(t, s, "conv-rec-a", fx.owner.ID, selProj1, 5)
	setConversationRunnerMSBState(t, s, a.ID, "ready")
	msb := putConversationAdmissionMSB(t, s, "conv-rec-msb", selProj1)

	// Stopped LOOP run on A with MSB snapshot.
	loopRun := domain.Run{ID: "conv-rec-stopped-loop", WorkflowID: "wf-x", Status: "succeeded",
		ExecutionContext: domain.TelemetryContext{ProjectID: selProj1, ResponsibleUserID: fx.owner.ID, ExecutionMode: domain.ExecutionModeRunner, ExecutionRunnerID: a.ID},
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf-x", ProjectID: selProj1, SandboxProfileID: msb.ID, SandboxSnapshot: &domain.RunnerSandboxSpec{Profile: msb}},
		Nodes:            map[string]*domain.NodeRun{}}
	if err := s.PutRun(loopRun); err != nil {
		t.Fatal(err)
	}

	gw := agentToolGateway{deps: &deps{repo: s, engine: fx.f.e}}
	// Fresh conversation on A with existing initial MSB workspace (ws0).
	sess := conversationSessionForRunner(t, s, fx.owner, selProj1, "conv-rec-chat", a.ID)
	ws0, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{SandboxID: msb.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Unbind current so choice.WorkspaceRunID branch also tested independently? Keep ws0 bound and attach stopped LOOP.
	setConversationRunnerMSBState(t, s, a.ID, "unready")
	_, openErr := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{WorkspaceRunID: loopRun.ID})
	if openErr == nil || !strings.Contains(openErr.Error(), "Microsandbox") {
		t.Fatalf("AC-09 attaching stopped LOOP workspace on unready A must fail: %v", openErr)
	}
	convAfter, _ := s.AssistantSession(fx.owner.ID, sess.ChatSessionID)
	if convAfter.WorkspaceRunID != ws0.Run.ID || sess.workspaceRunID != ws0.Run.ID {
		t.Fatalf("AC-09 failed attach mutated binding: %q", convAfter.WorkspaceRunID)
	}
	loopAfter, _ := s.RunState(loopRun.ID)
	if loopAfter.WorkflowSnapshot.SandboxProfileID != msb.ID || loopAfter.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != domain.SandboxDriverMicrosandbox {
		t.Fatal("failed attach modified frozen sandbox of target LOOP run")
	}
	// Recovery on original A allows borrow without changing MSB asset.
	setConversationRunnerMSBState(t, s, a.ID, "ready")
	borrowed, err := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{WorkspaceRunID: loopRun.ID})
	if err != nil || borrowed.Run.ID != loopRun.ID || borrowed.Run.WorkflowSnapshot.SandboxProfileID != msb.ID {
		t.Fatalf("AC-09 retry after A ready must bind borrowed LOOP workspace with frozen MSB: %+v err=%v", borrowed, err)
	}

	// Reclaimed own workspace (WorkspaceCleanedAt non-zero) is also rechecked on open.
	cleanedAt := time.Now().UTC()
	if err := s.DB.Table("runs").Where("id = ?", ws0.Run.ID).Update("workspace_cleaned_at", cleanedAt).Error; err != nil {
		t.Fatal(err)
	}
	// Also clear session WorkspaceRunID to a different one? Rebinding same cleaned ws0 via WorkspaceRunID requires it in ownWorkspaceRunIDs.
	convNow, _ := s.AssistantSession(fx.owner.ID, sess.ChatSessionID)
	convNow.OwnWorkspaceRunIDs = append(convNow.OwnWorkspaceRunIDs, ws0.Run.ID)
	s.PutAssistantSession(fx.owner.ID, convNow)
	setConversationRunnerMSBState(t, s, a.ID, "unready")
	_, reErr := gw.bindConversationWorkspace(context.Background(), sess, workspaceOpenChoice{WorkspaceRunID: ws0.Run.ID})
	if reErr == nil {
		t.Fatal("AC-09 reclaimed own workspace open must recheck unready A and fail")
	}
}
