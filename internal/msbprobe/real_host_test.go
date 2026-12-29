package msbprobe

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
)

// TestRealHostProbeEvidence runs real msb/docker binaries on this Linux host.
// It is opt-in (MSBPROBE_REAL_CHECK=1) so ordinary CI machines without msb do
// not depend on local environment state.
func TestRealHostProbeEvidence(t *testing.T) {
	if os.Getenv("MSBPROBE_REAL_CHECK") != "1" {
		t.Skip("set MSBPROBE_REAL_CHECK=1 on a real Linux x86_64 host to run real probe evidence")
	}
	imagesBefore, _ := exec.Command("docker", "image", "ls", "-q").Output()

	runProbe := func(note string) domain.RunnerMicrosandboxReport {
		cfg := Config{
			Interval: 60 * time.Second, Timeout: 25 * time.Second,
			MinRunnerVersion: domain.RunnerVersionMicrosandbox, MinMsbVersion: domain.MicrosandboxMinMsbVersion,
			RunnerVersion: domain.RunnerVersionMicrosandbox, ProbeToken: "real-evidence-token", InstanceID: "real-host-instance",
		}
		start := time.Now()
		rep := Probe(context.Background(), cfg)
		st := domain.EvaluateNodeMicrosandbox(rep.OS, rep.Arch, rep.RunnerVersion, true, &rep, "real-evidence-token", domain.MicrosandboxThresholds{
			MinRunnerVersion: cfg.MinRunnerVersion, MinMsbVersion: cfg.MinMsbVersion,
		})
		b, _ := json.Marshal(map[string]any{
			"note": note, "elapsedMs": time.Since(start).Milliseconds(), "report": rep,
			"serverReady": st.Ready, "serverState": st.State, "serverReasonCode": st.ReasonCode,
		})
		t.Logf("REAL_PROBE %s", b)
		return rep
	}

	// 1. Default local PATH (msb 0.8.6) against verified minimum 0.8.7 -> runtime msb_version_low, KVM and Docker pass.
	r1 := runProbe("local PATH msb vs verified minMsbVersion 0.8.7")
	if r1.Ready || r1.Checks.Runtime.Code != domain.MicrosandboxCodeMSBVersionLow {
		t.Fatalf("expected local msb below 0.8.7 runtime low, got %+v", r1.Checks.Runtime)
	}

	// 2. Simulate msb upgrade by prepending isolated official v0.8.7 binary dir to PATH (no host binary replaced).
	v087Dir := os.Getenv("MSBPROBE_V087_DIR")
	if v087Dir == "" {
		v087Dir = "/tmp/msb-v0.8.7-verify/pkg"
	}
	if _, err := os.Stat(v087Dir + "/msb"); err != nil {
		t.Fatalf("verified v0.8.7 binary dir missing: %v", err)
	}
	t.Setenv("PATH", v087Dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r2 := runProbe("after PATH msb switch to official v0.8.7 (recovery)")
	if !r2.Ready || r2.MsbVersion != "0.8.7" {
		t.Fatalf("expected recovery with msb 0.8.7 on real host, got ready=%v msb=%s checks=%+v", r2.Ready, r2.MsbVersion, r2.Checks)
	}

	// 3. Remote-only DOCKER_HOST rejects local Docker build even though runtime passes.
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:2376")
	r3 := runProbe("DOCKER_HOST remote tcp endpoint")
	if r3.Ready || r3.Checks.DockerBuild.Code != domain.MicrosandboxCodeDockerRemoteOnly {
		t.Fatalf("expected docker_remote_only, got %+v", r3.Checks.DockerBuild)
	}

	imagesAfter, _ := exec.Command("docker", "image", "ls", "-q").Output()
	beforeSet := map[string]bool{}
	for _, id := range strings.Fields(string(imagesBefore)) {
		beforeSet[id] = true
	}
	for _, id := range strings.Fields(string(imagesAfter)) {
		if !beforeSet[id] {
			t.Fatalf("probe created a new docker image %s", id)
		}
	}
}
