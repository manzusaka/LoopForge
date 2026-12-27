package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"agentflow/internal/domain"
)

// R6-M-5: readiness freshness is judged against the server clock, so the
// persisted CheckedAt must be the server receive time — a runner clock that
// drifts (slow or fast) must never make a fresh report look stale or a stale
// report look fresh.
func TestRunnerHeartbeatOverridesMicrosandboxCheckedAtWithServerTime(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	runnerID, session := registerLinuxMicrosandboxRunner(t, f.h)
	stale := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
	rec := requestWithHeaders(t, f.h, http.MethodPost, "/runners/heartbeat", map[string]any{
		"status":  "online",
		"version": domain.RunnerVersionMicrosandbox,
		"microsandboxReadiness": map[string]any{
			"startedAt":  stale,
			"checkedAt":  stale,
			"durationMs": 1500,
			"checks": []map[string]any{
				{"key": "os_arch", "status": "passed"},
				{"key": "runner_version", "status": "passed"},
				{"key": "kvm", "status": "passed"},
				{"key": "runtime", "status": "passed"},
				{"key": "docker", "status": "passed"},
			},
		},
	}, map[string]string{"Authorization": "Bearer " + session})
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat: %d %s", rec.Code, rec.Body)
	}
	stored, ok := f.s.Runner(runnerID)
	if !ok {
		t.Fatal("runner disappeared after heartbeat")
	}
	report := stored.MicrosandboxReadiness
	if report == nil {
		t.Fatal("readiness report was not persisted")
	}
	if age := time.Since(report.CheckedAt); age < -time.Minute || age > time.Minute {
		t.Fatalf("CheckedAt must be the server receive time, got age %v (%s)", age, report.CheckedAt)
	}
	if !stored.MicrosandboxAdmissionReady(time.Now().UTC()) {
		t.Fatal("a fresh passing report must admit work even when the runner clock was 2h slow")
	}
	// A runner clock running fast must not keep a stale report fresh forever.
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	rec = requestWithHeaders(t, f.h, http.MethodPost, "/runners/heartbeat", map[string]any{
		"status":  "online",
		"version": domain.RunnerVersionMicrosandbox,
		"microsandboxReadiness": map[string]any{
			"startedAt":  future,
			"checkedAt":  future,
			"durationMs": 1500,
			"checks": []map[string]any{
				{"key": "os_arch", "status": "passed"},
				{"key": "runner_version", "status": "passed"},
				{"key": "kvm", "status": "passed"},
				{"key": "runtime", "status": "passed"},
				{"key": "docker", "status": "passed"},
			},
		},
	}, map[string]string{"Authorization": "Bearer " + session})
	if rec.Code != http.StatusOK {
		t.Fatalf("second heartbeat: %d %s", rec.Code, rec.Body)
	}
	stored, _ = f.s.Runner(runnerID)
	if age := time.Until(stored.MicrosandboxReadiness.CheckedAt); age > time.Minute || age < -time.Minute {
		t.Fatalf("a fast runner clock must not push CheckedAt into the future: got %v ahead", age)
	}
}

// registerLinuxMicrosandboxRunner registers a Linux machine at the
// Microsandbox-ready runner version, so only CheckedAt freshness can gate
// admission in these tests.
func registerLinuxMicrosandboxRunner(t *testing.T, h http.Handler) (runnerID, session string) {
	t.Helper()
	t.Setenv("AGENTFLOW_RUNNER_BOOTSTRAP_TOKEN", "boot-secret")
	rec := requestWithHeaders(t, h, http.MethodPost, "/api/runners/register", map[string]any{
		"name": "msb-linux", "os": "linux", "arch": "amd64", "version": domain.RunnerVersionMicrosandbox,
	}, map[string]string{"X-Bootstrap-Token": "boot-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("register: %d %s", rec.Code, rec.Body)
	}
	var registered struct{ RunnerID, SessionToken string }
	if err := json.Unmarshal(rec.Body.Bytes(), &registered); err != nil || registered.RunnerID == "" {
		t.Fatalf("register payload: %v %s", err, rec.Body)
	}
	return registered.RunnerID, registered.SessionToken
}

// R6-M-7 backend part: marking a runner offline clears an in-flight checking
// flag so the card cannot show 检测中 for a machine that just went away.
func TestMarkRunnerOfflineClearsMicrosandboxChecking(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	runnerID, _ := registerTestRunner(t, f.h)
	if err := f.s.SaveMicrosandboxReadiness(runnerID, nil, true); err != nil {
		t.Fatal(err)
	}
	if stored, _ := f.s.Runner(runnerID); !stored.MicrosandboxChecking {
		t.Fatal("checking flag was not set")
	}
	if err := f.s.MarkRunnerOffline(runnerID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if stored, _ := f.s.Runner(runnerID); stored.MicrosandboxChecking {
		t.Fatal("an offline machine must not keep the checking flag")
	}
}
