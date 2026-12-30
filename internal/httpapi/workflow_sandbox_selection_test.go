package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"gorm.io/gorm"
)

type fr02Env struct {
	f      cvBHTTPFixture
	owner  domain.User // owner of project fr02-a
	other  domain.User // owner of project fr02-b
	w      domain.User // writable member of fr02-a
	viewer domain.User // viewer member of fr02-a
}

const fr02ProjectA = "fr02-a"
const fr02ProjectB = "fr02-b"

func newFR02Env(t *testing.T) fr02Env {
	t.Helper()
	t.Setenv("AGENTFLOW_AUTH_REQUIRED", "true")
	f := cvBNewHTTPFixture(t)
	env := fr02Env{f: f, owner: f.user}
	env.other = domain.User{ID: 9201, LoginName: "fr02-other", ChineseName: "乙项目负责人"}
	env.w = domain.User{ID: 9101, LoginName: "fr02-writer", ChineseName: "甲项目成员"}
	env.viewer = domain.User{ID: 9102, LoginName: "fr02-viewer", ChineseName: "甲项目只读"}
	for _, u := range []domain.User{env.other, env.w, env.viewer} {
		if err := f.s.PutUser(u); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.PutProject(domain.Project{
		ID: fr02ProjectA, Name: "Project A", OwnerID: env.owner.ID,
		Members: []domain.ProjectMember{{UserID: env.w.ID, Role: "member"}, {UserID: env.viewer.ID, Role: domain.ProjectRoleViewer}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.PutProject(domain.Project{ID: fr02ProjectB, Name: "Project B", OwnerID: env.other.ID}); err != nil {
		t.Fatal(err)
	}
	boxes := []domain.SandboxProfile{
		{ID: "msb-a1", Name: "甲微虚机一", ProjectID: fr02ProjectA, Driver: domain.SandboxDriverMicrosandbox, CPUMillicores: 500, MemoryMiB: 512, StorageMiB: 1024, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}},
		{ID: "msb-a2", Name: "甲微虚机二", ProjectID: fr02ProjectA, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}},
		{ID: "docker-a", Name: "甲 Docker", ProjectID: fr02ProjectA, Driver: domain.SandboxDriverDocker, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}},
		{ID: "native-a", Name: "甲轻量隔离", ProjectID: fr02ProjectA, Driver: domain.SandboxDriverNative},
		{ID: "docker-shared-b", Name: "乙共享 Docker", ProjectID: fr02ProjectB, Shared: true, Driver: domain.SandboxDriverDocker, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}},
		{ID: "msb-shared-b", Name: "乙共享微虚机", ProjectID: fr02ProjectB, Shared: true, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}},
		{ID: "msb-private-b", Name: "乙私有微虚机", ProjectID: fr02ProjectB, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}},
		{ID: "docker-private-b", Name: "乙私有容器", ProjectID: fr02ProjectB, Driver: domain.SandboxDriverDocker, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}},
		{ID: "priv-docker", Name: "特权容器", ProjectID: fr02ProjectA, Privileged: true, Driver: domain.SandboxDriverDocker, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}},
	}
	for _, b := range boxes {
		if err := f.s.PutSandbox(b); err != nil {
			t.Fatalf("seed sandbox %s: %v", b.ID, err)
		}
	}
	return env
}

func fr02Req(t *testing.T, env fr02Env, user domain.User, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var raw []byte
	if body != nil {
		switch v := body.(type) {
		case []byte:
			raw = v
		default:
			raw, _ = json.Marshal(body)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req = authedRequest(t, req, user)
	rec := httptest.NewRecorder()
	env.f.h.ServeHTTP(rec, req)
	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec, parsed
}

func fr02SaveLoop(t *testing.T, env fr02Env, user domain.User, body map[string]any) (int, map[string]any, string) {
	t.Helper()
	rec, parsed := fr02Req(t, env, user, http.MethodPut, "/api/workflows", body)
	return rec.Code, parsed, rec.Body.String()
}

func fr02LoopBody(id, projectID, sandboxID string) map[string]any {
	return map[string]any{
		"id": id, "name": "Loop " + id, "projectId": projectID, "sandboxProfileId": sandboxID,
		"status": "draft", "version": 1, "revision": 0,
	}
}

func fr02RepoBody(id, projectID string) map[string]any {
	return map[string]any{
		"id": id, "name": "Repo " + id, "projectId": projectID,
		"repoUrl":       "git@github.com:fr02-org/" + id + ".git",
		"webUrl":        "https://github.com/fr02-org/" + id,
		"defaultBranch": "main",
	}
}

func fr02AuthedGet(t *testing.T, env fr02Env, user domain.User, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req = authedRequest(t, req, user)
	rec := httptest.NewRecorder()
	env.f.h.ServeHTTP(rec, req)
	return rec
}

// AC-01, AC-02, AC-04, AC-06, AC-16 (LOOP side): Microsandbox selection, echo and switching.
func TestFR002LoopMicrosandboxSelectionHTTP(t *testing.T) {
	env := newFR02Env(t)
	auto := fr02LoopBody("wf-auto", fr02ProjectA, "")
	auto["autoSelectSandbox"] = true
	code, body, raw := fr02SaveLoop(t, env, env.owner, auto)
	if code != http.StatusOK || body["autoSelectSandbox"] != true || body["sandboxProfileId"] != "" {
		t.Fatalf("auto loop save: %d %s", code, raw)
	}

	// Microsandbox with quotas that Docker-only ValidateResourceLimits would reject must still save.
	code, body, raw = fr02SaveLoop(t, env, env.owner, fr02LoopBody("wf-msb", fr02ProjectA, "msb-a1"))
	if code != http.StatusOK || body["sandboxProfileId"] != "msb-a1" {
		t.Fatalf("msb loop create: %d %s", code, raw)
	}
	if strings.Contains(raw, "confirmShareSandbox") {
		t.Fatalf("confirmShareSandbox leaked into response: %s", raw)
	}
	lrec := fr02AuthedGet(t, env, env.owner, "/api/workflows?projectId="+fr02ProjectA)
	var listed []map[string]any
	if err := json.Unmarshal(lrec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("list workflows: %v %s", err, lrec.Body.String())
	}
	found := false
	for _, item := range listed {
		if item["id"] == "wf-msb" {
			found = true
			if item["sandboxProfileId"] != "msb-a1" {
				t.Fatalf("readback sandbox = %v", item["sandboxProfileId"])
			}
		}
	}
	if !found {
		t.Fatal("wf-msb missing from GET /api/workflows")
	}

	stored, _ := env.f.s.Workflow("wf-msb")
	switchBody := map[string]any{
		"id": stored.ID, "name": stored.Name, "description": "keep description", "owner": "负责人甲",
		"tags": []string{"t1", "t2"}, "projectId": stored.ProjectID, "sandboxProfileId": "msb-shared-b",
		"revision": stored.Revision, "version": stored.Version, "status": stored.Status,
	}
	code, body, raw = fr02SaveLoop(t, env, env.owner, switchBody)
	if code != http.StatusOK || body["sandboxProfileId"] != "msb-shared-b" {
		t.Fatalf("switch to shared msb: %d %s", code, raw)
	}
	after, _ := env.f.s.Workflow("wf-msb")
	if after.SandboxProfileID != "msb-shared-b" || after.Description != "keep description" || after.Owner != "负责人甲" || !reflect.DeepEqual(after.Tags, []string{"t1", "t2"}) {
		t.Fatalf("unexpected stored workflow after switch: %+v", after)
	}
	code, _, raw = fr02SaveLoop(t, env, env.owner, map[string]any{
		"id": after.ID, "name": after.Name, "projectId": after.ProjectID, "sandboxProfileId": "docker-a",
		"revision": after.Revision, "version": after.Version, "status": after.Status,
	})
	if code != http.StatusOK {
		t.Fatalf("switch back to docker: %d %s", code, raw)
	}
	back, _ := env.f.s.Workflow("wf-msb")
	if back.SandboxProfileID != "docker-a" || back.AutoSelectSandbox {
		t.Fatalf("expected docker-a explicit binding: %+v", back)
	}
}

// AC-05: other project's private sandbox is invisible and direct submission is rejected unchanged.
func TestFR002PrivateCrossProjectSandboxRejectedHTTP(t *testing.T) {
	env := newFR02Env(t)
	rec := fr02AuthedGet(t, env, env.owner, "/api/sandboxes?projectId="+fr02ProjectA)
	if strings.Contains(rec.Body.String(), "msb-private-b") {
		t.Fatalf("other project private sandbox leaked into list: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "msb-shared-b") {
		t.Fatalf("other project shared sandbox missing from list: %s", rec.Body.String())
	}

	code, _, raw := fr02SaveLoop(t, env, env.owner, fr02LoopBody("wf-keep", fr02ProjectA, "docker-a"))
	if code != http.StatusOK {
		t.Fatalf("seed loop: %d %s", code, raw)
	}
	before, _ := env.f.s.Workflow("wf-keep")
	for _, confirm := range []bool{false, true} {
		body := fr02LoopBody("wf-keep", fr02ProjectA, "msb-private-b")
		body["name"] = "Hacked name"
		body["shared"] = true
		body["confirmShareSandbox"] = confirm
		code, parsed, raw := fr02SaveLoop(t, env, env.owner, body)
		if code != http.StatusBadRequest || parsed["code"] != "sandbox-reference-unavailable" {
			t.Fatalf("private cross-project rejected expected 400+code (confirm=%v), got %d %s", confirm, code, raw)
		}
	}
	after, _ := env.f.s.Workflow("wf-keep")
	if after.SandboxProfileID != before.SandboxProfileID || after.Shared != before.Shared || after.Name != before.Name || after.Revision != before.Revision {
		t.Fatalf("loop modified after rejected private sandbox submission: %+v", after)
	}

	rbody := fr02RepoBody("repo-priv", fr02ProjectA)
	rbody["preferredSandboxId"] = "msb-private-b"
	rrec, rerr := fr02Req(t, env, env.owner, http.MethodPost, "/api/repositories", rbody)
	if rrec.Code != http.StatusBadRequest || rerr["code"] != "sandbox-reference-unavailable" {
		t.Fatalf("repo private cross-project POST: %d %v", rrec.Code, rerr)
	}
	if _, exists := env.f.s.Repository("repo-priv"); exists {
		t.Fatal("rejected repository was stored")
	}
	// Private Docker sandbox owned by project B submitted to project A's repository must also fail visibility check.
	rbodyDocker := fr02RepoBody("repo-priv-d", fr02ProjectA)
	rbodyDocker["preferredSandboxId"] = "docker-private-b"
	rrec, rerr = fr02Req(t, env, env.owner, http.MethodPost, "/api/repositories", rbodyDocker)
	if rrec.Code != http.StatusBadRequest || rerr["code"] != "sandbox-reference-unavailable" {
		t.Fatalf("repo private cross-project docker POST: %d %v", rrec.Code, rerr)
	}
	// LOOP direct submission of other project's private Docker must fail with code and unchanged loop.
	pd := fr02LoopBody("wf-keep", fr02ProjectA, "docker-private-b")
	pc, pp, _ := fr02SaveLoop(t, env, env.owner, pd)
	if pc != http.StatusBadRequest || pp["code"] != "sandbox-reference-unavailable" || pp["error"] != "沙箱不属于当前项目且尚未共享" {
		t.Fatalf("private docker cross-project loop submit: %d %v", pc, pp)
	}
}

// AC-03, AC-04, AC-15, AC-16 (repo side) and M2.1.
func TestFR002RepositoryPreferredSandboxLifecycleHTTP(t *testing.T) {
	env := newFR02Env(t)
	rbody := fr02RepoBody("repo-1", fr02ProjectA)
	rec, body := fr02Req(t, env, env.owner, http.MethodPost, "/api/repositories", rbody)
	if rec.Code != http.StatusOK || (body["preferredSandboxId"] != nil && body["preferredSandboxId"] != "") {
		t.Fatalf("new repo default preferred: %d %v", rec.Code, body)
	}
	if got, _ := env.f.s.Repository("repo-1"); got.PreferredSandboxID != "" {
		t.Fatalf("stored new repo preferred = %q", got.PreferredSandboxID)
	}

	setPref := func(id string) int {
		b := fr02RepoBody("repo-1", fr02ProjectA)
		b["preferredSandboxId"] = id
		rec, body := fr02Req(t, env, env.owner, http.MethodPut, "/api/repositories", b)
		if rec.Code == http.StatusOK {
			if (id != "" && body["preferredSandboxId"] != id) || (id == "" && body["preferredSandboxId"] != nil && body["preferredSandboxId"] != "") {
				t.Fatalf("repo preferred echo mismatch for %q: %v", id, body)
			}
			if got, _ := env.f.s.Repository("repo-1"); got.PreferredSandboxID != id {
				t.Fatalf("stored repo preferred mismatch: got %q want %q", got.PreferredSandboxID, id)
			}
		}
		return rec.Code
	}
	if c := setPref("msb-a1"); c != http.StatusOK {
		t.Fatalf("set preferred microsandbox: %d", c)
	}
	if _, err := env.f.s.ConversationSandbox(fr02ProjectA, "msb-a1"); err == nil {
		t.Fatal("ConversationSandbox must still reject microsandbox (M2.1)")
	}
	if c := setPref("msb-shared-b"); c != http.StatusOK {
		t.Fatalf("set preferred shared microsandbox: %d", c)
	}
	code, _, raw := fr02SaveLoop(t, env, env.owner, fr02LoopBody("wf-ind", fr02ProjectA, "docker-a"))
	if code != http.StatusOK {
		t.Fatalf("loop save: %d %s", code, raw)
	}
	if got, _ := env.f.s.Repository("repo-1"); got.PreferredSandboxID != "msb-shared-b" {
		t.Fatalf("repo preferred overwritten by loop save: %q", got.PreferredSandboxID)
	}
	if c := setPref(""); c != http.StatusOK {
		t.Fatalf("clear preferred sandbox: %d", c)
	}
	if got, _ := env.f.s.Repository("repo-1"); got.PreferredSandboxID != "" {
		t.Fatalf("cleared preferred stored as %q", got.PreferredSandboxID)
	}
	rec, body = fr02Req(t, env, env.owner, http.MethodPut, "/api/repositories", map[string]any{
		"id": "repo-1", "name": "Repo repo-1", "projectId": fr02ProjectA,
		"repoUrl": "git@github.com:fr02-org/repo-1.git", "webUrl": "https://github.com/fr02-org/repo-1",
		"preferredSandboxId": "priv-docker",
	})
	if rec.Code != http.StatusBadRequest || body["code"] != "sandbox-reference-unavailable" {
		t.Fatalf("privileged repo preferred expected 400: %d %v", rec.Code, body)
	}
	b := fr02RepoBody("repo-member", fr02ProjectA)
	rec, _ = fr02Req(t, env, env.w, http.MethodPost, "/api/repositories", b)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-owner member repo POST expected 403, got %d", rec.Code)
	}
}

// AC-07, AC-10 (HTTP level), AC-11, AC-12, AC-17, R3.5, R3.6.
func TestFR002ShareLoopWithPrivateSandboxAtomicHTTP(t *testing.T) {
	env := newFR02Env(t)
	// Scenario 1: new shared LOOP selecting private sandbox.
	s1 := fr02LoopBody("wf-s1", fr02ProjectA, "msb-a1")
	s1["shared"] = true
	code, body, raw := fr02SaveLoop(t, env, env.owner, s1)
	if code != http.StatusBadRequest || body["code"] != "sandbox-share-confirmation-required" {
		t.Fatalf("unconfirmed new shared loop: %d %s", code, raw)
	}
	if box, _ := env.f.s.Sandbox("msb-a1"); box.Shared {
		t.Fatal("unconfirmed request shared sandbox")
	}
	if _, ok := env.f.s.Workflow("wf-s1"); ok {
		t.Fatal("unconfirmed request stored loop")
	}
	s1["confirmShareSandbox"] = true
	code, body, raw = fr02SaveLoop(t, env, env.owner, s1)
	if code != http.StatusOK || body["shared"] != true || body["sandboxProfileId"] != "msb-a1" {
		t.Fatalf("confirmed new shared loop: %d %s", code, raw)
	}
	if strings.Contains(raw, "confirmShareSandbox") {
		t.Fatalf("confirmShareSandbox leaked into persisted payload: %s", raw)
	}
	if box, _ := env.f.s.Sandbox("msb-a1"); !box.Shared {
		t.Fatal("sandbox not shared after confirmed atomic save")
	}

	// Scenario 2: private LOOP turning shared with Docker private sandbox (AC-17).
	code, _, raw = fr02SaveLoop(t, env, env.owner, fr02LoopBody("wf-s2", fr02ProjectA, "docker-a"))
	if code != http.StatusOK {
		t.Fatalf("seed s2: %d %s", code, raw)
	}
	s2 := fr02LoopBody("wf-s2", fr02ProjectA, "docker-a")
	storedS2, _ := env.f.s.Workflow("wf-s2")
	s2["revision"] = storedS2.Revision
	s2["shared"] = true
	code, body, _ = fr02SaveLoop(t, env, env.owner, s2)
	if code != http.StatusBadRequest || body["code"] != "sandbox-share-confirmation-required" {
		t.Fatalf("unconfirmed private->shared loop: %d %v", code, body)
	}
	s2["confirmShareSandbox"] = true
	code, _, raw = fr02SaveLoop(t, env, env.owner, s2)
	if code != http.StatusOK {
		t.Fatalf("confirmed private->shared docker: %d %s", code, raw)
	}
	if box, _ := env.f.s.Sandbox("docker-a"); !box.Shared {
		t.Fatal("docker sandbox not shared")
	}

	// Scenario 3: shared LOOP switching to another private sandbox; original shared sandbox stays shared.
	stored1, _ := env.f.s.Workflow("wf-s1")
	s3 := fr02LoopBody("wf-s1", fr02ProjectA, "msb-a2")
	s3["shared"] = true
	s3["revision"] = stored1.Revision
	code, body, _ = fr02SaveLoop(t, env, env.owner, s3)
	if code != http.StatusBadRequest || body["code"] != "sandbox-share-confirmation-required" {
		t.Fatalf("unconfirmed shared loop -> private sandbox: %d %v", code, body)
	}
	s3["confirmShareSandbox"] = true
	code, _, raw = fr02SaveLoop(t, env, env.owner, s3)
	if code != http.StatusOK {
		t.Fatalf("confirmed shared loop switch to private sandbox: %d %s", code, raw)
	}
	if box, _ := env.f.s.Sandbox("msb-a2"); !box.Shared {
		t.Fatal("msb-a2 should be shared")
	}
	if box, _ := env.f.s.Sandbox("msb-a1"); !box.Shared {
		t.Fatal("previous sandbox msb-a1 must keep its shared state")
	}

	// R3.6: shared sandbox and autoSelectSandbox save without confirmation.
	autoShared := fr02LoopBody("wf-auto-shared", fr02ProjectA, "")
	autoShared["shared"] = true
	autoShared["autoSelectSandbox"] = true
	if c, _, raw := fr02SaveLoop(t, env, env.owner, autoShared); c != http.StatusOK {
		t.Fatalf("shared autoSelect loop without confirm should succeed: %d %s", c, raw)
	}

	// AC-10a: sandbox upsert failure rolls back both.
	sa := fr02LoopBody("wf-atomic-sb", fr02ProjectA, "native-a")
	sa["shared"] = true
	sa["confirmShareSandbox"] = true
	if err := env.f.s.DB.Callback().Create().Before("gorm:create").Register("fr02_fail_sandboxes", func(tx *gorm.DB) {
		if tx.Statement.Table == "sandboxes" {
			tx.Error = gorm.ErrInvalidData
		}
	}); err != nil {
		t.Fatal(err)
	}
	code, _, _ = fr02SaveLoop(t, env, env.owner, sa)
	env.f.s.DB.Callback().Create().Remove("fr02_fail_sandboxes")
	if code == http.StatusOK {
		t.Fatal("expected save failure when sandbox write fails")
	}
	if box, _ := env.f.s.Sandbox("native-a"); box.Shared {
		t.Fatal("sandbox shared after rolled-back transaction")
	}
	if _, ok := env.f.s.Workflow("wf-atomic-sb"); ok {
		t.Fatal("workflow saved after sandbox write failure rollback")
	}

	// AC-10b: workflow write failure rolls back sandbox sharing.
	boxW := domain.SandboxProfile{ID: "msb-atomic-wf", Name: "原子回滚沙箱", ProjectID: fr02ProjectA, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}}
	if err := env.f.s.PutSandbox(boxW); err != nil {
		t.Fatal(err)
	}
	if c, _, raw := fr02SaveLoop(t, env, env.owner, fr02LoopBody("wf-atomic-wf", fr02ProjectA, boxW.ID)); c != http.StatusOK {
		t.Fatalf("seed atomic loop: %d %s", c, raw)
	}
	existing, _ := env.f.s.Workflow("wf-atomic-wf")
	sw := fr02LoopBody(existing.ID, fr02ProjectA, boxW.ID)
	sw["shared"] = true
	sw["confirmShareSandbox"] = true
	sw["revision"] = existing.Revision
	sw["description"] = "should roll back"
	_ = env.f.s.DB.Callback().Create().Before("gorm:create").Register("fr02_fail_workflows", func(tx *gorm.DB) {
		if tx.Statement.Table == "workflows" {
			tx.Error = gorm.ErrInvalidData
		}
	})
	code, _, _ = fr02SaveLoop(t, env, env.owner, sw)
	env.f.s.DB.Callback().Create().Remove("fr02_fail_workflows")
	if code == http.StatusOK {
		t.Fatal("expected save failure when workflow write fails")
	}
	if box, _ := env.f.s.Sandbox(boxW.ID); box.Shared {
		t.Fatal("sandbox shared after workflow write failure rollback")
	}
	unchanged, _ := env.f.s.Workflow(existing.ID)
	if unchanged.Shared || unchanged.Description == "should roll back" || unchanged.Revision != existing.Revision {
		t.Fatalf("workflow changed after rollback: %+v", unchanged)
	}

	// AC-11: LOOP unshare does not change sandbox shared flag.
	storedShared, _ := env.f.s.Workflow("wf-s1")
	unshareLoop := fr02LoopBody(storedShared.ID, fr02ProjectA, storedShared.SandboxProfileID)
	unshareLoop["shared"] = false
	unshareLoop["revision"] = storedShared.Revision
	if c, _, raw := fr02SaveLoop(t, env, env.owner, unshareLoop); c != http.StatusOK {
		t.Fatalf("unshare loop: %d %s", c, raw)
	}
	if box, _ := env.f.s.Sandbox("msb-a1"); !box.Shared {
		t.Fatal("unsharing LOOP changed sandbox shared state")
	}

	// AC-12 across drivers: shared LOOP referencing a shared sandbox blocks unshare with exact text.
	drivers := []struct{ id, driver string }{{"ac12-docker", domain.SandboxDriverDocker}, {"ac12-msb", domain.SandboxDriverMicrosandbox}, {"ac12-native", domain.SandboxDriverNative}, {"ac12-bwrap", domain.SandboxDriverBwrap}}
	wantMsg := "该沙箱正在被共享 LOOP 引用，请先解除引用或取消相关 LOOP 的共享。"
	for _, d := range drivers {
		box := domain.SandboxProfile{ID: d.id, Name: d.id, ProjectID: fr02ProjectA, Shared: true, Driver: d.driver}
		if d.driver != domain.SandboxDriverNative {
			box.Dockerfile = &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}
		}
		if err := env.f.s.PutSandbox(box); err != nil {
			t.Fatalf("seed %s: %v", d.id, err)
		}
		// Store a shared LOOP row directly (seed) referencing the sandbox.
		if err := env.f.s.PutWorkflow(domain.WorkflowDefinition{ID: "wf-" + d.id, Name: "ref " + d.id, ProjectID: fr02ProjectA, Shared: true, SandboxProfileID: d.id}); err != nil {
			t.Fatalf("seed ref loop for %s: %v", d.id, err)
		}
		storedBox, _ := env.f.s.Sandbox(d.id)
		ub := map[string]any{"id": d.id, "name": d.id, "projectId": fr02ProjectA, "driver": storedBox.Driver, "shared": false, "acknowledgeReferences": true}
		if storedBox.Driver == domain.SandboxDriverDocker || storedBox.Driver == domain.SandboxDriverMicrosandbox {
			ub["dockerfile"] = map[string]any{"content": "FROM alpine:3.20\n"}
		}
		urec, ubody := fr02Req(t, env, env.owner, http.MethodPut, "/api/sandboxes", ub)
		if urec.Code != http.StatusConflict || ubody["error"] != wantMsg {
			t.Fatalf("driver %s unshare block: HTTP %d, body %v", d.driver, urec.Code, ubody)
		}
		wf, _ := env.f.s.Workflow("wf-" + d.id)
		if c, _, raw := fr02SaveLoop(t, env, env.owner, map[string]any{
			"id": wf.ID, "name": wf.Name, "projectId": wf.ProjectID, "sandboxProfileId": wf.SandboxProfileID,
			"shared": false, "revision": wf.Revision,
		}); c != http.StatusOK {
			t.Fatalf("unshare ref loop %s: %d %s", d.id, c, raw)
		}
		if box, _ := env.f.s.Sandbox(d.id); !box.Shared {
			t.Fatalf("sandbox %s became private after LOOP unshare", d.id)
		}
		urec, ubody = fr02Req(t, env, env.owner, http.MethodPut, "/api/sandboxes", ub)
		if urec.Code != http.StatusOK {
			t.Fatalf("driver %s unshare after releasing reference should succeed: %d %v", d.driver, urec.Code, ubody)
		}
	}
	// Legacy stored seatbelt / bwrap driver strings in payload also get the unified message.
	for _, legacyDriver := range []string{"bwrap", "seatbelt"} {
		id := "legacy-" + legacyDriver
		payload := `{"id":"` + id + `","name":"历史驱动沙箱","projectId":"fr02-a","shared":true,"driver":"` + legacyDriver + `"}`
		if err := env.f.s.DB.Table("sandboxes").Create(map[string]any{"id": id, "name": "历史驱动沙箱", "payload": payload}).Error; err != nil {
			t.Fatal(err)
		}
		if err := env.f.s.DB.Table("workflows").Create(map[string]any{
			"id": "wf-" + id, "name": "ref", "version": 1, "revision": 1, "status": "published",
			"payload": `{"id":"wf-` + id + `","name":"ref","projectId":"fr02-a","shared":true,"revision":1,"status":"published","sandboxProfileId":"` + id + `","nodes":[],"edges":[]}`,
		}).Error; err != nil {
			t.Fatal(err)
		}
		urec, ubody := fr02Req(t, env, env.owner, http.MethodPut, "/api/sandboxes", map[string]any{"id": id, "name": "历史驱动沙箱", "projectId": fr02ProjectA, "driver": legacyDriver, "shared": false})
		if urec.Code != http.StatusConflict || ubody["error"] != wantMsg {
			t.Fatalf("legacy %s unshare block: %d %v", legacyDriver, urec.Code, ubody)
		}
	}
}

// AC-09: users without sandbox share permission get rejected with no writes; global sandbox gives exact 403 text.
func TestFR002ShareForbiddenAndUnauthorizedHTTP(t *testing.T) {
	env := newFR02Env(t)
	wantMsg := "你没有该沙箱的共享权限，请联系沙箱维护者或选择其他已共享沙箱。"
	globalBox := domain.SandboxProfile{ID: "legacy-global-private", Name: "全局旧私有沙箱", ProjectID: "", Shared: false, Driver: domain.SandboxDriverDocker}
	if err := env.f.s.DB.Table("sandboxes").Create(map[string]any{
		"id": globalBox.ID, "name": globalBox.Name,
		"payload": []byte(`{"id":"legacy-global-private","name":"全局旧私有沙箱","driver":"docker","shared":false,"dockerfile":{"content":"FROM alpine:3.20\n"}}`),
	}).Error; err != nil {
		t.Fatal(err)
	}
	b := fr02LoopBody("wf-share-forbidden", fr02ProjectA, "legacy-global-private")
	b["shared"] = true
	b["confirmShareSandbox"] = true
	code, body, raw := fr02SaveLoop(t, env, env.w, b)
	if code != http.StatusForbidden || body["error"] != wantMsg || body["code"] != "sandbox-share-forbidden" {
		t.Fatalf("expected 403 exact share-forbidden text, got %d %s", code, raw)
	}
	if box, _ := env.f.s.Sandbox("legacy-global-private"); box.Shared {
		t.Fatal("global sandbox was shared by unauthorized user")
	}
	if _, ok := env.f.s.Workflow("wf-share-forbidden"); ok {
		t.Fatal("workflow was saved despite share-forbidden")
	}

	// Viewer of LOOP project cannot save shared LOOP into private sandbox at all.
	if err := env.f.s.PutSandbox(domain.SandboxProfile{ID: "msb-a-viewer-priv", Name: "私有微虚机", ProjectID: fr02ProjectA, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}}); err != nil {
		t.Fatal(err)
	}
	vc := fr02LoopBody("wf-viewer-loop", fr02ProjectA, "msb-a-viewer-priv")
	vc["shared"] = true
	vc["confirmShareSandbox"] = true
	vrec, _ := fr02Req(t, env, env.viewer, http.MethodPut, "/api/workflows", vc)
	if vrec.Code != http.StatusForbidden {
		t.Fatalf("viewer saving LOOP expected 403, got %d", vrec.Code)
	}
	if box, _ := env.f.s.Sandbox("msb-a-viewer-priv"); box.Shared {
		t.Fatal("viewer request shared sandbox")
	}

	// Another project's owner submits LOOP pointing at project A's private sandbox with confirmShareSandbox → rejected, sandbox never shared.
	otherB := fr02LoopBody("wf-by-b", fr02ProjectB, "msb-a2")
	otherB["shared"] = true
	otherB["confirmShareSandbox"] = true
	code, _, _ = fr02SaveLoop(t, env, env.other, otherB)
	if code != http.StatusBadRequest {
		t.Fatalf("expected rejection referencing another project's private sandbox, got %d", code)
	}
	if box, _ := env.f.s.Sandbox("msb-a2"); box.Shared {
		t.Fatal("another project's private sandbox got shared across projects")
	}
}

// AC-13, AC-14 (server side), R4.3, M2.2.
func TestFR002StaleReferenceRejectsAllSavesHTTP(t *testing.T) {
	env := newFR02Env(t)
	code, _, raw := fr02SaveLoop(t, env, env.owner, fr02LoopBody("wf-stale", fr02ProjectA, "msb-shared-b"))
	if code != http.StatusOK {
		t.Fatalf("seed loop: %d %s", code, raw)
	}
	// Revoke sharing during editing (simulates concurrent change after GET).
	box, _ := env.f.s.Sandbox("msb-shared-b")
	box.Shared = false
	if err := env.f.s.PutSandbox(box); err != nil {
		t.Fatal(err)
	}
	beforeLoop, _ := env.f.s.Workflow("wf-stale")

	draft := fr02LoopBody(beforeLoop.ID, fr02ProjectA, beforeLoop.SandboxProfileID)
	draft["name"] = "Changed while editing"
	draft["description"] = "unsaved description"
	draft["revision"] = beforeLoop.Revision
	c, p, _ := fr02SaveLoop(t, env, env.owner, draft)
	if c != http.StatusBadRequest || p["code"] != "sandbox-reference-unavailable" {
		t.Fatalf("stale loop save rejected: %d %v", c, p)
	}
	// Omit sandboxProfileId entirely with autoSelectSandbox omitted/false → must not fall back to default sandbox.
	c, p, _ = fr02SaveLoop(t, env, env.owner, map[string]any{
		"id": beforeLoop.ID, "name": "Omit sandbox field", "projectId": fr02ProjectA,
		"revision": beforeLoop.Revision,
	})
	if c != http.StatusBadRequest || p["code"] != "sandbox-reference-unavailable" || p["error"] != "workflow sandboxProfileId is required" {
		t.Fatalf("omitted sandboxProfileId must reject without default fallback: %d %v", c, p)
	}
	unchanged, _ := env.f.s.Workflow(beforeLoop.ID)
	if unchanged.Name != beforeLoop.Name || unchanged.Description != beforeLoop.Description || unchanged.SandboxProfileID != beforeLoop.SandboxProfileID || unchanged.Revision != beforeLoop.Revision {
		t.Fatalf("stale loop was modified by rejected saves: %+v", unchanged)
	}
	// Repair via valid sandbox and via autoSelectSandbox.
	fix := fr02LoopBody(beforeLoop.ID, fr02ProjectA, "docker-a")
	fix["revision"] = unchanged.Revision
	if c, _, raw := fr02SaveLoop(t, env, env.owner, fix); c != http.StatusOK {
		t.Fatalf("repair loop with docker sandbox: %d %s", c, raw)
	}
	fixed, _ := env.f.s.Workflow(beforeLoop.ID)
	autoFix := map[string]any{
		"id": fixed.ID, "name": fixed.Name, "projectId": fixed.ProjectID,
		"autoSelectSandbox": true, "revision": fixed.Revision,
	}
	if c, _, raw := fr02SaveLoop(t, env, env.owner, autoFix); c != http.StatusOK {
		t.Fatalf("repair loop with autoSelectSandbox: %d %s", c, raw)
	}

	// Repository stale reference (AC-13, M2.2, AC-14 server side).
	sharedRBox := domain.SandboxProfile{ID: "repo-shared-box", Name: "共享仓库沙箱", ProjectID: fr02ProjectB, Shared: true, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}}
	if err := env.f.s.PutSandbox(sharedRBox); err != nil {
		t.Fatal(err)
	}
	rb := fr02RepoBody("repo-stale", fr02ProjectA)
	rb["preferredSandboxId"] = sharedRBox.ID
	rec, _ := fr02Req(t, env, env.owner, http.MethodPost, "/api/repositories", rb)
	if rec.Code != http.StatusOK {
		t.Fatalf("seed repo: %d %s", rec.Code, rec.Body.String())
	}
	sharedRBox.Shared = false
	if err := env.f.s.PutSandbox(sharedRBox); err != nil {
		t.Fatal(err)
	}
	repoBefore, _ := env.f.s.Repository("repo-stale")
	omitBody := fr02RepoBody("repo-stale", fr02ProjectA)
	omitBody["name"] = "Renamed while stale"
	rec, p = fr02Req(t, env, env.owner, http.MethodPut, "/api/repositories", omitBody)
	if rec.Code != http.StatusBadRequest || p["code"] != "sandbox-reference-unavailable" {
		t.Fatalf("omitted preferredSandboxId on stale repo: %d %v", rec.Code, p)
	}
	exBody := fr02RepoBody("repo-stale", fr02ProjectA)
	exBody["preferredSandboxId"] = sharedRBox.ID
	rec, p = fr02Req(t, env, env.owner, http.MethodPut, "/api/repositories", exBody)
	if rec.Code != http.StatusBadRequest || p["code"] != "sandbox-reference-unavailable" {
		t.Fatalf("explicit stale preferredSandboxId: %d %v", rec.Code, p)
	}
	repoAfter, _ := env.f.s.Repository("repo-stale")
	if !reflect.DeepEqual(repoAfter, repoBefore) {
		t.Fatalf("stale repository changed after rejected saves:\nbefore %+v\nafter %+v", repoBefore, repoAfter)
	}
	if err := env.f.s.DeleteSandbox(sharedRBox.ID); err != nil {
		t.Fatal(err)
	}
	rec, p = fr02Req(t, env, env.owner, http.MethodPut, "/api/repositories", omitBody)
	if rec.Code != http.StatusBadRequest || p["code"] != "sandbox-reference-unavailable" {
		t.Fatalf("deleted preferredSandboxId omitted: %d %v", rec.Code, p)
	}
	clearBody := fr02RepoBody("repo-stale", fr02ProjectA)
	clearBody["preferredSandboxId"] = ""
	rec, _ = fr02Req(t, env, env.owner, http.MethodPut, "/api/repositories", clearBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("repair repo with follow LOOP: %d %s", rec.Code, rec.Body.String())
	}
	// Slim client omitting projectId on an existing LOOP must still match final stored ProjectID.
	slim := map[string]any{"id": beforeLoop.ID, "name": "Slim no projectId", "sandboxProfileId": "msb-a1", "revision": 3}
	// Use fresh private sandbox not unshared in this test:
	slimBox := domain.SandboxProfile{ID: "msb-slim-own", Name: "自有私有", ProjectID: fr02ProjectA, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}}
	if err := env.f.s.PutSandbox(slimBox); err != nil {
		t.Fatal(err)
	}
	if c, _, raw := fr02SaveLoop(t, env, env.owner, fr02LoopBody("wf-slim", fr02ProjectA, slimBox.ID)); c != http.StatusOK {
		t.Fatalf("seed slim loop: %d %s", c, raw)
	}
	seedSlim, _ := env.f.s.Workflow("wf-slim")
	slim = map[string]any{"id": "wf-slim", "name": "Slim no projectId", "sandboxProfileId": slimBox.ID, "revision": seedSlim.Revision}
	if c, _, raw := fr02SaveLoop(t, env, env.owner, slim); c != http.StatusOK {
		t.Fatalf("omitted projectId on own private sandbox must save: %d %s", c, raw)
	}
	if got, _ := env.f.s.Workflow("wf-slim"); got.ProjectID != fr02ProjectA || got.SandboxProfileID != slimBox.ID {
		t.Fatalf("slim save stored wrong loop: %+v", got)
	}
	// Concurrent deletion during LOOP edit.
	delBox := domain.SandboxProfile{ID: "msb-del-concurrent", Name: "即将删除", ProjectID: fr02ProjectA, Driver: domain.SandboxDriverMicrosandbox, Dockerfile: &domain.SandboxDockerfile{Content: "FROM alpine:3.20\n"}}
	if err := env.f.s.PutSandbox(delBox); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := fr02SaveLoop(t, env, env.owner, fr02LoopBody("wf-del-concurrent", fr02ProjectA, delBox.ID)); c != http.StatusOK {
		t.Fatal("seed concurrent delete loop failed")
	}
	if err := env.f.s.DeleteSandbox(delBox.ID); err != nil {
		t.Fatal(err)
	}
	c, p, _ = fr02SaveLoop(t, env, env.owner, fr02LoopBody("wf-del-concurrent", fr02ProjectA, delBox.ID))
	if c != http.StatusBadRequest || p["code"] != "sandbox-reference-unavailable" {
		t.Fatalf("deleted loop sandbox reference must 400: %d %s", c, p)
	}
}
