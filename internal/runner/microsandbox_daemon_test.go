package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/msbprobe"
)

func newMicrosandboxTestDaemon(t *testing.T, serverURL string, hbInterval time.Duration) *Daemon {
	t.Helper()
	d, err := New(Config{
		ServerURL: serverURL, BootstrapToken: "boot-secret", Name: "msb-test",
		StatePath: filepath.Join(t.TempDir(), "state.json"), DefaultWorkspaceRoot: t.TempDir(),
		HeartbeatInterval: hbInterval, LongPollTimeout: time.Second, DisableAutoUpdate: true, MaxConcurrency: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDaemonMicrosandboxRegisterHeartbeatAndTokenChange(t *testing.T) {
	var mu sync.Mutex
	probeToken := "token-T1"
	registerBody := map[string]any{}
	var hbBodies []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/runners/register":
			_ = json.NewDecoder(r.Body).Decode(&registerBody)
			mu.Lock()
			tok := probeToken
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"runnerId": "r-msb-1", "sessionToken": "sess-1", "expiresAt": time.Now().Add(time.Hour).UTC(),
				"heartbeatInterval": 30, "leaseTTL": 120,
				"microsandboxProbe": domain.RunnerMicrosandboxProbeConfig{
					IntervalSeconds: 60, TimeoutSeconds: 30, MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7", ProbeToken: tok,
				},
			})
		case "/runners/heartbeat":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			hbBodies = append(hbBodies, body)
			tok := probeToken
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"expiresAt": time.Now().Add(time.Hour).UTC(),
				"microsandboxProbe": domain.RunnerMicrosandboxProbeConfig{
					IntervalSeconds: 60, TimeoutSeconds: 30, MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7", ProbeToken: tok,
				},
			})
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer srv.Close()

	d := newMicrosandboxTestDaemon(t, srv.URL, 30*time.Millisecond)
	probedAt := time.Date(2026, 12, 29, 8, 30, 0, 0, time.UTC)
	d.msbSched.SetProbeFunc(func(ctx context.Context, cfg msbprobe.Config) domain.RunnerMicrosandboxReport {
		return domain.RunnerMicrosandboxReport{
			ProbeToken: cfg.ProbeToken, InstanceID: cfg.InstanceID, ProbedAt: probedAt, OS: "linux", Arch: "amd64",
			RunnerVersion: "0.14.0", MsbVersion: "0.8.7", Ready: true,
			Checks: domain.MicrosandboxChecks{
				KVM: domain.MicrosandboxCheck{Status: "pass", Code: "ok"}, Runtime: domain.MicrosandboxCheck{Status: "pass", Code: "ok"},
				DockerBuild: domain.MicrosandboxCheck{Status: "pass", Code: "ok"}, RunnerVersion: domain.MicrosandboxCheck{Status: "pass", Code: "ok"},
			}, ReasonCode: "ok",
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.msbSched.Run(ctx)

	if err := d.registerLocked(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if registerBody["instanceId"] == nil || registerBody["instanceId"] == "" {
		t.Fatalf("register request missing instanceId: %+v", registerBody)
	}
	deadline := time.Now().Add(2 * time.Second)
	for d.microsandboxHeartbeatReport() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if d.microsandboxHeartbeatReport() == nil {
		t.Fatal("expected token-matching probe cache after registration")
	}
	d.heartbeat(ctx)
	mu.Lock()
	gotHB := hbBodies[len(hbBodies)-1]
	mu.Unlock()
	msbObj, ok := gotHB["microsandbox"].(map[string]any)
	if !ok {
		t.Fatalf("heartbeat missing microsandbox: %+v", gotHB)
	}
	if gotHB["instanceId"] != d.instanceID || msbObj["probedAt"] != probedAt.Format(time.RFC3339Nano) {
		t.Fatalf("heartbeat did not preserve instanceId/probedAt: %+v", msbObj)
	}
	// Token rotation on heartbeat response invalidates the old cached report for upload and triggers fresh probe.
	mu.Lock()
	probeToken = "token-T2"
	mu.Unlock()
	d.heartbeat(ctx)
	if rep := d.microsandboxHeartbeatReport(); rep != nil && rep.ProbeToken != "token-T2" {
		t.Fatalf("old token report still selected after token change: %+v", rep)
	}
}

func TestDaemonSlowProbeDoesNotBlockHeartbeatLoop(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runners/heartbeat" {
			count.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"expiresAt": time.Now().Add(time.Hour).UTC(),
				"microsandboxProbe": domain.RunnerMicrosandboxProbeConfig{
					IntervalSeconds: 60, TimeoutSeconds: 30, MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7", ProbeToken: "tok-slow",
				},
			})
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	d := newMicrosandboxTestDaemon(t, srv.URL, 25*time.Millisecond)
	block := make(chan struct{})
	defer close(block)
	d.msbSched.SetProbeFunc(func(context.Context, msbprobe.Config) domain.RunnerMicrosandboxReport {
		<-block
		return domain.RunnerMicrosandboxReport{ProbedAt: time.Now().UTC()}
	})
	tok := "tok-slow"
	d.probeToken.Store(&tok)
	d.msbCfgMu.Lock()
	d.msbCfg.ProbeToken = tok
	d.msbCfgMu.Unlock()
	d.msbSched.UpdateConfig(msbprobe.Config{Interval: time.Hour, Timeout: time.Second, ProbeToken: "tok-slow"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.msbSched.Run(ctx)
	hbDone := d.startHeartbeats(ctx)
	time.Sleep(220 * time.Millisecond)
	cancel()
	<-hbDone
	// Probe is still blocked (channel closed via defer at test end), yet >5 heartbeats must have completed.
	if got := count.Load(); got < 4 {
		t.Fatalf("slow probe blocked heartbeat loop: only %d heartbeats", got)
	}
}
