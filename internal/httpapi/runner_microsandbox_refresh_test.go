package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"

	"github.com/gorilla/websocket"
)

func loginAliceCookie(t *testing.T, h http.Handler) string {
	t.Helper()
	t.Setenv("AGENTFLOW_LOCAL_LOGIN_USER", "demo-owner")
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/local", strings.NewReader("{}"))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "http://example.com")
	loginReq.RemoteAddr = "127.0.0.1:60000"
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("local login: %d %s", loginRec.Code, loginRec.Body.String())
	}
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == authCookieName {
			return c.Value
		}
	}
	t.Fatal("login returned no session cookie")
	return ""
}

func registerOwnedMicrosandboxRunner(t *testing.T, h http.Handler, userAuth map[string]string) (runnerID, session string) {
	return registerOwnedMicrosandboxRunnerWithReadiness(t, h, userAuth, nil)
}

func registerOwnedMicrosandboxRunnerWithReadiness(t *testing.T, h http.Handler, userAuth map[string]string, readiness map[string]any) (runnerID, session string) {
	t.Helper()
	rec := requestWithHeaders(t, h, http.MethodPost, "/api/runners/bind-codes", map[string]any{}, userAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("bind codes: %d %s", rec.Code, rec.Body.String())
	}
	var issued struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil || issued.Code == "" {
		t.Fatalf("bind code response: %s", rec.Body.String())
	}
	body := map[string]any{
		"name": "msb-refresh-mac", "os": "linux", "arch": "amd64", "version": domain.RunnerVersionMicrosandbox, "maxConcurrency": 1,
	}
	for key, value := range readiness {
		body[key] = value
	}
	rec = requestWithHeaders(t, h, http.MethodPost, "/api/runners/register", body, map[string]string{"X-Bootstrap-Token": issued.Code})
	if rec.Code != http.StatusOK {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		RunnerID     string `json:"runnerId"`
		SessionToken string `json:"sessionToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.RunnerID == "" || out.SessionToken == "" {
		t.Fatalf("register response missing fields: %s", rec.Body.String())
	}
	return out.RunnerID, out.SessionToken
}

// L-2 regression: a fresh daemon may register with its latest readiness
// report; the card reads a real state immediately instead of waiting one
// heartbeat cycle. The report travels in the register request itself — no
// heartbeat is sent — so the runnerRegister persistence branch is what this
// test actually exercises.
func TestRunnerRegisterPersistsMicrosandboxReadinessReport(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	userAuth := map[string]string{"Cookie": authCookieName + "=" + loginAliceCookie(t, f.h)}
	runnerID, _ := registerOwnedMicrosandboxRunnerWithReadiness(t, f.h, userAuth, map[string]any{
		"microsandboxReadiness": map[string]any{
			"startedAt": time.Now().UTC().Add(-2 * time.Minute), "checkedAt": time.Now().UTC().Add(-time.Minute),
			"checks": []map[string]any{
				{"key": domain.MicrosandboxCheckOSArch, "status": domain.MicrosandboxCheckPassed},
				{"key": domain.MicrosandboxCheckRunnerVersion, "status": domain.MicrosandboxCheckPassed},
				{"key": domain.MicrosandboxCheckKVM, "status": domain.MicrosandboxCheckPassed},
				{"key": domain.MicrosandboxCheckRuntime, "status": domain.MicrosandboxCheckPassed},
				{"key": domain.MicrosandboxCheckDocker, "status": domain.MicrosandboxCheckPassed},
			},
		},
	})
	if runnerID == "" {
		t.Fatal("register returned no runner id")
	}
	listRec := requestWithHeaders(t, f.h, http.MethodGet, "/api/runners", nil, userAuth)
	var cards []runnerCardView
	if err := json.Unmarshal(listRec.Body.Bytes(), &cards); err != nil {
		t.Fatalf("runner list: %v: %s", err, listRec.Body.String())
	}
	if len(cards) != 1 || cards[0].MicrosandboxState != string(domain.MicrosandboxStateReady) || cards[0].MicrosandboxProblems != 0 {
		t.Fatalf("registered readiness report did not persist: %+v", cards)
	}
}

// M-5 regression: when the refresh RPC times out, the checking marker stays
// set in the database — the HTTP 202, the persisted state and the card poll
// must agree until the next heartbeat reports a finished round.
func TestRunnerMicrosandboxRefreshTimeoutKeepsChecking(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	userAuth := map[string]string{"Cookie": authCookieName + "=" + loginAliceCookie(t, f.h)}
	runnerID, session := registerOwnedMicrosandboxRunner(t, f.h, userAuth)

	server := httptest.NewServer(f.h)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/runners/connect"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, map[string][]string{"Authorization": {"Bearer " + session}})
	if err != nil {
		t.Fatalf("runner ws dial: %v", err)
	}
	defer conn.Close()

	oldTimeout := runnerMicrosandboxRefreshRPCTimeout
	runnerMicrosandboxRefreshRPCTimeout = 150 * time.Millisecond
	t.Cleanup(func() { runnerMicrosandboxRefreshRPCTimeout = oldTimeout })

	type refreshResult struct {
		code int
		body string
	}
	results := make(chan refreshResult, 1)
	go func() {
		rec := requestWithHeaders(t, f.h, http.MethodPost,
			"/api/runners/"+runnerID+"/microsandbox/readiness/refresh", nil, userAuth)
		results <- refreshResult{code: rec.Code, body: rec.Body.String()}
	}()
	// The control channel receives the request but never answers it.
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatalf("read workspace request: %v", err)
	}
	select {
	case got := <-results:
		if got.code != http.StatusAccepted || !strings.Contains(got.body, `"checking":true`) {
			t.Fatalf("timed-out refresh = %d %s, want 202 with checking:true", got.code, got.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not time out")
	}
	listRec := requestWithHeaders(t, f.h, http.MethodGet, "/api/runners", nil, userAuth)
	var cards []runnerCardView
	if err := json.Unmarshal(listRec.Body.Bytes(), &cards); err != nil {
		t.Fatalf("runner list: %v: %s", err, listRec.Body.String())
	}
	if len(cards) != 1 || !cards[0].MicrosandboxChecking {
		t.Fatalf("timed-out refresh must keep the checking marker set: %+v", cards)
	}
}
