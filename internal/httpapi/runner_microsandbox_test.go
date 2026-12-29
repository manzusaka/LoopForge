package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"
)

type fr4MSBFixture struct {
	t    *testing.T
	s    *repo.Store
	h    http.Handler
	e    *engine.Engine
	sess map[string]string
}

func newFr4MSBFixture(t *testing.T) *fr4MSBFixture {
	t.Helper()
	t.Setenv("AGENTFLOW_AUTH_REQUIRED", "true")
	t.Setenv("AGENTFLOW_RUNNER_BOOTSTRAP_TOKEN", "boot-secret")
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for id, name := range map[int64]string{1: "owner1", 2: "member2", 3: "viewer3", 9: "outsider9"} {
		if err := s.PutUser(domain.User{ID: id, LoginName: name}); err != nil {
			t.Fatal(err)
		}
	}
	for label := range map[string]bool{"u1": true, "u2": true, "u3": true, "u9": true} {
		id := map[string]int64{"u1": 1, "u2": 2, "u3": 3, "u9": 9}[label]
		raw := "af_test_msb_" + label
		sum := sha256.Sum256([]byte(raw))
		if err := s.PutAPIToken(domain.APIToken{ID: "tok-" + label, UserID: id, Name: "t", Prefix: "af_test", TokenHash: hex.EncodeToString(sum[:])}); err != nil {
			t.Fatal(err)
		}
	}
	e := engine.New(s, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces")))
	e.ConfigureExecution("local-http-self", "host", 30*time.Second, false)
	e.ConfigureCloudRunnerPool(engine.CloudRunnerPool{Label: "plat-msb", Projects: []string{"platform"}})
	f := &fr4MSBFixture{t: t, s: s, e: e, sess: map[string]string{}}
	f.h = New(s, e, tracker.NewService(), "", "")

	proj := domain.Project{
		ID: "proj-msb", Key: "MSB", Name: "Microsandbox Test", OwnerID: 1,
		Members: []domain.ProjectMember{{UserID: 1, Role: "maintainer"}, {UserID: 2, Role: "member"}, {UserID: 3, Role: "viewer"}},
	}
	if err := s.PutProject(proj); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fr4MSBFixture) userHdr(label string) map[string]string {
	return map[string]string{"Authorization": "Bearer af_test_msb_" + label}
}

func (f *fr4MSBFixture) createRunner(r domain.Runner) {
	f.t.Helper()
	now := time.Now().UTC()
	if r.LastSeenAt == nil && r.Status == domain.RunnerStatusOnline {
		r.LastSeenAt = &now
	}
	session := "afr_msb_session_" + r.ID
	sum := sha256.Sum256([]byte(session))
	exp := now.Add(time.Hour)
	r.SessionTokenHash = hex.EncodeToString(sum[:])
	r.SessionExpiresAt = &exp
	if err := f.s.RegisterRunner(r, false); err != nil {
		f.t.Fatal(err)
	}
	f.sess[r.ID] = session
}

func (f *fr4MSBFixture) runnerRow(id string) domain.Runner {
	f.t.Helper()
	r, ok := f.s.Runner(id)
	if !ok {
		f.t.Fatalf("runner %s not found", id)
	}
	return r
}

func fr4FullChecks() domain.MicrosandboxChecks {
	c := domain.MicrosandboxCheck{Status: "pass", Code: "ok"}
	return domain.MicrosandboxChecks{KVM: c, Runtime: c, DockerBuild: c, RunnerVersion: c}
}

func (f *fr4MSBFixture) heartbeatRaw(id string, body any) map[string]any {
	f.t.Helper()
	rec := requestWithHeaders(f.t, f.h, http.MethodPost, "/runners/heartbeat", body, map[string]string{"Authorization": "Bearer " + f.sess[id]})
	if rec.Code != http.StatusOK {
		f.t.Fatalf("heartbeat %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func (f *fr4MSBFixture) heartbeat(id, instanceID string, rep *domain.RunnerMicrosandboxReport) domain.RunnerMicrosandboxProbeConfig {
	f.t.Helper()
	body := map[string]any{"status": "idle", "version": "0.14.0", "instanceId": instanceID, "microsandbox": rep}
	out := f.heartbeatRaw(id, body)
	var cfg domain.RunnerMicrosandboxProbeConfig
	raw, _ := json.Marshal(out["microsandboxProbe"])
	_ = json.Unmarshal(raw, &cfg)
	return cfg
}

func (f *fr4MSBFixture) listRunner(label, projectID, runnerID string) (map[string]any, string) {
	f.t.Helper()
	path := "/api/runners"
	if projectID != "" {
		path += "?projectId=" + projectID
	} else {
		path += "?mine=1"
	}
	rec := requestWithHeaders(f.t, f.h, http.MethodGet, path, nil, f.userHdr(label))
	if rec.Code != http.StatusOK {
		f.t.Fatalf("list runners %d: %s", rec.Code, rec.Body.String())
	}
	var items []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &items)
	for _, item := range items {
		if item["id"] == runnerID {
			return item, rec.Body.String()
		}
	}
	f.t.Fatalf("runner %s not in response %s", runnerID, rec.Body.String())
	return nil, ""
}

func fr4MsbMap(item map[string]any) map[string]any {
	m, ok := item["msb"].(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return m
}

func (f *fr4MSBFixture) defaultSummary(label, projectID string) (map[string]any, string) {
	f.t.Helper()
	rec := requestWithHeaders(f.t, f.h, http.MethodGet, "/api/runners/default?projectId="+projectID, nil, f.userHdr(label))
	if rec.Code != http.StatusOK {
		f.t.Fatalf("default %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out, rec.Body.String()
}

func TestMicrosandboxHTTPReadyImmediateRevokeRecoverAndOffline(t *testing.T) {
	f := newFr4MSBFixture(t)
	const P = "proj-msb"
	f.createRunner(domain.Runner{ID: "msb-a", Name: "twin", OwnerUserID: 1, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0",
		Status: domain.RunnerStatusOnline, MaxConcurrency: 1, RunLimit: 1, SharedProjectIDs: []string{P}})
	if err := f.s.SetRunnerSharedProjects("msb-a", 1, []string{P}); err != nil {
		t.Fatal(err)
	}
	// Unshared owned personal machine ready must NOT count for project auto-assign.
	f.createRunner(domain.Runner{ID: "msb-unshared", Name: "twin", OwnerUserID: 1, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0",
		Status: domain.RunnerStatusOnline, MaxConcurrency: 1})

	tokA := f.runnerRow("msb-a").MicrosandboxProbeToken
	probedAt := time.Now().UTC().Add(-2 * time.Second).Truncate(time.Second)
	repA := &domain.RunnerMicrosandboxReport{
		ProbeToken: tokA, InstanceID: "inst-a", ProbedAt: probedAt, OS: "linux", Arch: "amd64",
		RunnerVersion: "0.14.0", MsbVersion: "0.8.7", Ready: false, Checks: fr4FullChecks(), Reason: "全部通过 /dev/kvm",
	}
	if err := f.s.SetProjectRunnerPreference(1, P, "", domain.RunnerSelectionModeAuto); err != nil {
		t.Fatal(err)
	}
	pcfg := f.heartbeat("msb-a", "inst-a", repA)
	if pcfg.ProbeToken != tokA || pcfg.MinRunnerVersion != "0.14.0" || pcfg.MinMsbVersion != "0.8.7" || pcfg.IntervalSeconds != 60 || pcfg.TimeoutSeconds != 30 {
		t.Fatalf("unexpected microsandboxProbe config: %+v", pcfg)
	}
	msbA := fr4MsbMap(f.listMust("u1", P, "msb-a"))
	if msbA["state"] != "ready" || msbA["ready"] != true || msbA["msbVersion"] != "0.8.7" {
		t.Fatalf("ready msb view wrong: %+v", msbA)
	}
	// ProbedAt must equal probe completion time, not server receipt time.
	if got := f.runnerRow("msb-a").MicrosandboxReport.ProbedAt; !got.Equal(probedAt) {
		t.Fatalf("probedAt changed: %v want %v", got, probedAt)
	}
	sum, rawDef := f.defaultSummary("u1", P)
	aa := sum["microsandboxAutoAssign"].(map[string]any)
	if aa["enabled"] != true || aa["personalSharedCount"] != float64(1) || aa["readyCount"] != float64(1) {
		t.Fatalf("auto assign count should be 1 (unshared excluded): %s", rawDef)
	}
	if strings.Contains(rawDef, "probeToken") || strings.Contains(rawDef, "tok-") {
		t.Fatalf("default response leaked probeToken: %s", rawDef)
	}

	// Auto assign off -> enabled=false, readyCount=0.
	if err := f.s.SetProjectRunnerPreference(1, P, "", ""); err != nil {
		t.Fatal(err)
	}
	sumOff, _ := f.defaultSummary("u1", P)
	aaOff := sumOff["microsandboxAutoAssign"].(map[string]any)
	if aaOff["enabled"] != false || aaOff["readyCount"] != float64(0) {
		t.Fatalf("auto off must not report readyCount: %+v", aaOff)
	}
	if err := f.s.SetProjectRunnerPreference(1, P, "", domain.RunnerSelectionModeAuto); err != nil {
		t.Fatal(err)
	}

	// AC-06: inject timeout, failed doctor and unparseable reports with client ready=true -> immediately not ready, no 300s grace.
	for i, bad := range []domain.MicrosandboxCheck{
		{Status: "unknown", Code: "msb_doctor_timeout", Reason: "自检超时"},
		{Status: "fail", Code: "msb_runtime_unhealthy", Reason: "运行时组件检查未通过：libkrunfw"},
		{Status: "unknown", Code: "msb_doctor_unparseable", Reason: "输出无法解析"},
	} {
		checks := fr4FullChecks()
		checks.Runtime = bad
		badRep := &domain.RunnerMicrosandboxReport{
			ProbeToken: tokA, InstanceID: "inst-a", ProbedAt: probedAt.Add(time.Duration(i+1) * time.Second), OS: "linux", Arch: "amd64",
			RunnerVersion: "0.14.0", MsbVersion: "0.8.7", Ready: true, Checks: checks, ReasonCode: bad.Code, Reason: bad.Reason,
		}
		f.heartbeat("msb-a", "inst-a", badRep)
		st := fr4MsbMap(f.listMust("u1", P, "msb-a"))
		if st["ready"] != false || st["state"] != "not_ready" {
			t.Fatalf("case %d must immediately revoke readiness: %+v", i, st)
		}
		sumBad, _ := f.defaultSummary("u1", P)
		if sumBad["microsandboxAutoAssign"].(map[string]any)["readyCount"] != float64(0) {
			t.Fatalf("readyCount must drop to 0 immediately: %+v", sumBad)
		}
	}

	// Next all-pass report immediately restores ready and count.
	probedAt = probedAt.Add(10 * time.Second)
	repA.ProbedAt = probedAt
	f.heartbeat("msb-a", "inst-a", repA)
	if fr4MsbMap(f.listMust("u1", P, "msb-a"))["ready"] != true {
		t.Fatal("all-pass must recover immediately")
	}

	// AC-07: offline keeps historical checks/probedAt and is excluded from count.
	if err := f.s.MarkRunnerOffline("msb-a", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	offMsb := fr4MsbMap(f.listMust("u1", P, "msb-a"))
	if offMsb["state"] != "offline" || offMsb["ready"] != false || offMsb["probedAt"] == nil {
		t.Fatalf("offline card must retain history and mark offline: %+v", offMsb)
	}
	sumOff2, _ := f.defaultSummary("u1", P)
	if sumOff2["microsandboxAutoAssign"].(map[string]any)["readyCount"] != float64(0) {
		t.Fatal("offline runner must not be counted")
	}

	// Offline recovery heartbeat with old token rotates token; old success not counted until new-token probe.
	recCfg := f.heartbeat("msb-a", "inst-a", repA)
	if recCfg.ProbeToken == "" || recCfg.ProbeToken == tokA {
		t.Fatalf("offline recovery must return new token: %+v", recCfg)
	}
	st := fr4MsbMap(f.listMust("u1", P, "msb-a"))
	if st["ready"] != false || st["awaitingReprobe"] != true {
		t.Fatalf("after offline recovery old report must await reprobe: %+v", st)
	}
	newRep := *repA
	newRep.ProbeToken = recCfg.ProbeToken
	newRep.ProbedAt = time.Now().UTC().Add(time.Second)
	f.heartbeat("msb-a", "inst-a", &newRep)
	if fr4MsbMap(f.listMust("u1", P, "msb-a"))["ready"] != true {
		t.Fatal("new-token pass must restore ready after recovery")
	}
}

func (f *fr4MSBFixture) listMust(label, projectID, runnerID string) map[string]any {
	m, _ := f.listRunner(label, projectID, runnerID)
	return m
}

func TestMicrosandboxHTTPAC01AC08PermissionsAndRedaction(t *testing.T) {
	f := newFr4MSBFixture(t)
	const P = "proj-msb"
	f.createRunner(domain.Runner{ID: "msb-old", Name: "legacy", OwnerUserID: 1, OS: "linux", Arch: "x86_64", RunnerVersion: "0.13.8", Status: domain.RunnerStatusOnline})
	f.createRunner(domain.Runner{ID: "msb-mac", Name: "mac", OwnerUserID: 1, OS: "darwin", Arch: "arm64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline})
	f.createRunner(domain.Runner{ID: "msb-win", Name: "win", OwnerUserID: 1, OS: "windows", Arch: "amd64", RunnerVersion: "0.13.0", Status: domain.RunnerStatusOnline})
	f.createRunner(domain.Runner{ID: "msb-risc", Name: "risc", OwnerUserID: 1, OS: "linux", Arch: "riscv64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline})
	f.createRunner(domain.Runner{ID: "msb-fresh", Name: "fresh", OwnerUserID: 1, OS: "linux", Arch: "aarch64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline})
	f.createRunner(domain.Runner{ID: "msb-evil", Name: "evil", OwnerUserID: 1, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline, SharedProjectIDs: []string{P}})
	if err := f.s.SetRunnerSharedProjects("msb-evil", 1, []string{P}); err != nil {
		t.Fatal(err)
	}

	if msb := fr4MsbMap(f.listMust("u1", "", "msb-old")); msb["legacy"] != true || msb["state"] != "not_ready" {
		t.Fatalf("legacy card wrong: %+v", msb)
	}
	if msb := fr4MsbMap(f.listMust("u1", "", "msb-fresh")); msb["legacy"] == true || msb["reasonCode"] != "no_valid_result" {
		t.Fatalf("qualified no-result card must differ from legacy: %+v", msb)
	}
	for _, id := range []string{"msb-mac", "msb-win", "msb-risc"} {
		msb := fr4MsbMap(f.listMust("u1", "", id))
		if msb["state"] != "unsupported" || msb["ready"] != false {
			t.Fatalf("%s must be unsupported: %+v", id, msb)
		}
	}
	// Non-owner viewer/project user sees shared legacy via project? Share msb-old to P and verify permission + maintenance 403.
	if err := f.s.SetRunnerSharedProjects("msb-old", 1, []string{P}); err != nil {
		t.Fatal(err)
	}
	// Shared non-owner view must still include msb status with no raw report/token.
	legacyShared, rawShared := f.listRunner("u2", P, "msb-old")
	_ = legacyShared
	if strings.Contains(rawShared, "probeToken") || strings.Contains(rawShared, "microsandbox_report") {
		t.Fatalf("non-owner runner response leaked internal fields: %s", rawShared)
	}
	recMaint := requestWithHeaders(f.t, f.h, http.MethodPost, "/api/runners/msb-old/maintenance", map[string]any{}, f.userHdr("u3"))
	if recMaint.Code != http.StatusForbidden {
		t.Fatalf("non-owner maintenance must remain 403, got %d", recMaint.Code)
	}

	// Public unauthenticated early branch (invoked directly, bypassing global auth middleware) must not expose msb.
	hh := &runnersHandlers{deps: &deps{repo: f.s, engine: f.e}}
	recPub := httptest.NewRecorder()
	cPub, _ := gin.CreateTestContext(recPub)
	cPub.Request = httptest.NewRequest(http.MethodGet, "/api/runners", nil)
	hh.runners(cPub)
	if recPub.Code != http.StatusOK {
		t.Fatalf("public early branch code = %d", recPub.Code)
	}
	var pub []map[string]any
	if err := json.Unmarshal(recPub.Body.Bytes(), &pub); err != nil {
		t.Fatal(err)
	}
	for _, item := range pub {
		if _, exists := item["msb"]; exists {
			t.Fatalf("public runner item leaked msb: %+v", item)
		}
	}

	// Dirty reason redaction on heartbeat and output; wrong-token and client ready=true cannot forge ready.
	rowEvil := f.runnerRow("msb-evil")
	dirtyRep := &domain.RunnerMicrosandboxReport{
		ProbeToken: rowEvil.MicrosandboxProbeToken, InstanceID: "inst-evil", ProbedAt: time.Now().UTC(),
		OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", MsbVersion: "0.8.7", Ready: true, Checks: fr4FullChecks(),
		ReasonCode: "msb_missing", Reason: "missing at /home/alice/.microsandbox/lib.so MSB_HOME=/root/.microsandbox token=afr_1234567890abcdef https://user:pass@example.com",
	}
	dirtyRep.Checks.Runtime = domain.MicrosandboxCheck{Status: "fail", Code: "msb_runtime_unhealthy", Reason: "bad lib at /opt/secret/libkrunfw.so sk-123456789012"}
	f.heartbeat("msb-evil", "inst-evil", dirtyRep)
	_, rawEvil := f.listRunner("u2", P, "msb-evil")
	for _, bad := range []string{"/home/alice", "/opt/secret", "MSB_HOME", "afr_1234", "sk-1234", "user:pass", "probeToken"} {
		if strings.Contains(rawEvil, bad) {
			t.Fatalf("API response leaked %q: %s", bad, rawEvil)
		}
	}

	// Legacy runner WITHOUT new fields still registers and heartbeats and receives non-empty probeToken.
	regRec := requestWithHeaders(f.t, f.h, http.MethodPost, "/runners/register", map[string]any{
		"name": "old-proto", "os": "linux", "arch": "amd64", "version": "0.13.8", "maxConcurrency": 1,
	}, map[string]string{"X-Bootstrap-Token": "boot-secret"})
	if regRec.Code != http.StatusOK {
		t.Fatalf("legacy register failed: %d %s", regRec.Code, regRec.Body.String())
	}
	var regOut map[string]any
	_ = json.Unmarshal(regRec.Body.Bytes(), &regOut)
	mp, ok := regOut["microsandboxProbe"].(map[string]any)
	if !ok || mp["probeToken"] == "" {
		t.Fatalf("legacy register missing probe config: %s", regRec.Body.String())
	}
	sess := regOut["sessionToken"].(string)
	hbRec := requestWithHeaders(f.t, f.h, http.MethodPost, "/runners/heartbeat", map[string]any{"status": "idle", "version": "0.13.8"}, map[string]string{"Authorization": "Bearer " + sess})
	if hbRec.Code != http.StatusOK || !strings.Contains(hbRec.Body.String(), "microsandboxProbe") {
		t.Fatalf("legacy heartbeat failed: %d %s", hbRec.Code, hbRec.Body.String())
	}
	// Public runner from legacy register has OwnerUserID 0 so not in user list unless pool label set.
	// Directly verify repository row Msb evaluation is legacy not_ready:
	id := regOut["runnerId"].(string)
	legacyRow := f.runnerRow(id)
	st := domain.EvaluateRunnerMicrosandbox(legacyRow, domain.MicrosandboxThresholds{MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7"})
	if !st.Legacy || st.Ready {
		t.Fatalf("legacy row evaluation wrong: %+v", st)
	}
}

func TestMicrosandboxHTTPPlatformCardContribution(t *testing.T) {
	f := newFr4MSBFixture(t)
	// Pool label "plat-msb" serves project "platform" only. Make one pool runner ready.
	poolR := domain.Runner{ID: "pool-msb-secret-id", Name: "pool-secret-node-name-xyz", OwnerUserID: 0, Labels: []string{"plat-msb"},
		OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline, MaxConcurrency: 1}
	f.createRunner(poolR)
	row := f.runnerRow(poolR.ID)
	rep := &domain.RunnerMicrosandboxReport{
		ProbeToken: row.MicrosandboxProbeToken, InstanceID: "pool-inst", ProbedAt: time.Now().UTC(),
		OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", MsbVersion: "0.8.7", Ready: true, Checks: fr4FullChecks(),
	}
	// Use heartbeat with pool session to persist report with current token.
	f.heartbeat(poolR.ID, "pool-inst", rep)

	def, raw := f.defaultSummary("u1", "platform")
	pr := def["platformRunner"].(map[string]any)
	msb := pr["msb"].(map[string]any)
	if msb["state"] != "ready" || msb["contribution"] != float64(1) {
		t.Fatalf("platform card should be ready contribution 1: %+v", msb)
	}
	if strings.Contains(raw, "pool-secret-node-name-xyz") || strings.Contains(raw, "pool-msb-secret-id") || strings.Contains(raw, "instanceId") {
		t.Fatalf("platform card leaked pool node identity: %s", raw)
	}

	// Out-of-scope project platform project ID where pool does not serve -> contribution 0.
	def2, _ := f.defaultSummary("u1", "proj-msb")
	pr2 := def2["platformRunner"].(map[string]any)
	if msb2 := pr2["msb"].(map[string]any); msb2["contribution"] != float64(0) {
		t.Fatalf("out-of-scope pool must contribute 0: %+v", msb2)
	}
}
