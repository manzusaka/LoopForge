package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSupportedMicrosandboxHost(t *testing.T) {
	cases := []struct {
		os, arch, wantArch, wantCode string
		ok                           bool
	}{
		{"linux", "amd64", "x86_64", "", true},
		{"Linux", "x86_64", "x86_64", "", true},
		{"linux", "arm64", "arm64", "", true},
		{"linux", "aarch64", "arm64", "", true},
		{"linux", "AMD64", "x86_64", "", true},
		{"darwin", "arm64", "arm64", "unsupported_os", false},
		{"windows", "amd64", "x86_64", "unsupported_os", false},
		{"linux", "riscv64", "riscv64", "unsupported_arch", false},
		{"linux", "i386", "i386", "unsupported_arch", false},
		{"windows", "riscv64", "riscv64", "unsupported_os", false},
	}
	for _, tc := range cases {
		arch, ok, code := SupportedMicrosandboxHost(tc.os, tc.arch)
		if arch != tc.wantArch || ok != tc.ok || code != tc.wantCode {
			t.Errorf("SupportedMicrosandboxHost(%q,%q) = %q,%v,%q want %q,%v,%q", tc.os, tc.arch, arch, ok, code, tc.wantArch, tc.ok, tc.wantCode)
		}
	}
}

func TestEvaluateMicrosandboxRules(t *testing.T) {
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	th := MicrosandboxThresholds{MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7"}
	passChecks := MicrosandboxChecks{
		KVM:           MicrosandboxCheck{Status: "pass", Code: "ok"},
		Runtime:       MicrosandboxCheck{Status: "pass", Code: "ok"},
		DockerBuild:   MicrosandboxCheck{Status: "pass", Code: "ok"},
		RunnerVersion: MicrosandboxCheck{Status: "pass", Code: "ok"},
	}
	goodReport := func() *RunnerMicrosandboxReport {
		return &RunnerMicrosandboxReport{
			ProbeToken: "tok1", InstanceID: "inst-1", ProbedAt: now, OS: "linux", Arch: "amd64",
			RunnerVersion: "0.14.0", MsbVersion: "0.8.7", Ready: false, Checks: passChecks,
		}
	}

	t.Run("ready independent of client ready and load", func(t *testing.T) {
		r := Runner{OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: RunnerStatusOnline, MaxConcurrency: 1,
			MicrosandboxReport: goodReport(), MicrosandboxProbeToken: "tok1"}
		st := EvaluateRunnerMicrosandbox(r, th)
		if st.State != MicrosandboxStateReady || !st.Ready || st.ProbedAt != now {
			t.Fatalf("unexpected ready status: %+v", st)
		}
		rep := goodReport()
		rep.Ready = false
		r.MicrosandboxReport = rep
		if !EvaluateRunnerMicrosandbox(r, th).Ready {
			t.Fatal("server must recompute ready without trusting client false")
		}
		rep.Ready = true
		rep.Checks.DockerBuild = MicrosandboxCheck{Status: "fail", Code: "docker_daemon_stopped", Reason: "Docker 未启动"}
		if EvaluateRunnerMicrosandbox(r, th).Ready {
			t.Fatal("client ready=true with failed check must not be ready")
		}
	})

	t.Run("token mismatch awaits reprobe", func(t *testing.T) {
		r := Runner{OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: RunnerStatusOnline,
			MicrosandboxReport: goodReport(), MicrosandboxProbeToken: "tok2"}
		st := EvaluateRunnerMicrosandbox(r, th)
		if st.Ready || !st.AwaitingReprobe || st.State != MicrosandboxStateNotReady {
			t.Fatalf("expected awaiting reprobe: %+v", st)
		}
	})

	t.Run("offline keeps historical diagnosis but not ready", func(t *testing.T) {
		r := Runner{OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: RunnerStatusOffline,
			MicrosandboxReport: goodReport(), MicrosandboxProbeToken: "tok1"}
		st := EvaluateRunnerMicrosandbox(r, th)
		if st.State != MicrosandboxStateOffline || st.Ready || st.Online || st.ProbedAt != now || st.Checks.KVM.Status != "pass" {
			t.Fatalf("offline status wrong: %+v", st)
		}
	})

	t.Run("unsupported wins over offline and missing dependencies", func(t *testing.T) {
		for _, tc := range []struct{ os, arch, code string }{
			{"darwin", "arm64", "unsupported_os"}, {"windows", "amd64", "unsupported_os"}, {"linux", "riscv64", "unsupported_arch"},
		} {
			r := Runner{OS: tc.os, Arch: tc.arch, RunnerVersion: "0.1.0", Status: RunnerStatusOffline}
			st := EvaluateRunnerMicrosandbox(r, th)
			if st.State != MicrosandboxStateUnsupported || st.Supported || st.Ready || st.ReasonCode != tc.code {
				t.Fatalf("unsupported status wrong: %+v", st)
			}
			if st.Checks.KVM.Code != "not_applicable" || st.Checks.Runtime.Code != "not_applicable" || st.Checks.DockerBuild.Code != "not_applicable" {
				t.Fatalf("unsupported checks must be not_applicable: %+v", st.Checks)
			}
			b, _ := json.Marshal(st)
			if strings.Contains(string(b), "缺") || strings.Contains(string(b), "需 Runner") {
				t.Fatalf("unsupported must not claim missing or upgrade: %s", b)
			}
		}
	})

	t.Run("legacy low version no report vs qualified no result", func(t *testing.T) {
		legacy := EvaluateRunnerMicrosandbox(Runner{OS: "linux", Arch: "amd64", RunnerVersion: "0.13.8", Status: RunnerStatusOnline}, th)
		if !legacy.Legacy || legacy.ReasonCode != LegacyRunnerNoReportReason || legacy.State != MicrosandboxStateNotReady {
			t.Fatalf("legacy wrong: %+v", legacy)
		}
		if legacy.Checks.KVM.Status != "unknown" || legacy.Checks.RunnerVersion.Status != "fail" || legacy.Checks.RunnerVersion.Code != "runner_version_low" {
			t.Fatalf("legacy checks wrong: %+v", legacy.Checks)
		}
		fresh := EvaluateRunnerMicrosandbox(Runner{OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: RunnerStatusOnline}, th)
		if fresh.Legacy || fresh.ReasonCode != "no_valid_result" || fresh.Checks.RunnerVersion.Status != "pass" || fresh.Checks.KVM.Status != "unknown" {
			t.Fatalf("qualified no result wrong: %+v", fresh)
		}
	})

	t.Run("server rechecks msb and runner thresholds", func(t *testing.T) {
		rep := goodReport()
		rep.MsbVersion = "0.8.6"
		rep.Checks.Runtime = MicrosandboxCheck{Status: "pass", Code: "ok"}
		st := EvaluateNodeMicrosandbox("linux", "amd64", "0.13.8", true, rep, "tok1", th)
		if st.Ready || st.Checks.Runtime.Code != "msb_version_low" || st.Checks.RunnerVersion.Code != "runner_version_low" {
			t.Fatalf("threshold recheck failed: %+v", st)
		}
	})

	t.Run("sanitizer strips paths secrets and tokens but keeps dev kvm", func(t *testing.T) {
		dirty := "KVM /dev/kvm ok; MSB_HOME=/root/.microsandbox path=/home/alice/lib/libkrunfw.so token=afr_abcdefghijkl ghp_1234567890 abc sk-1234567890123 https://user:pass@example.com/x evil=/dev/kvm/../../etc/passwd ../../var/shadow /etc/hosts file:///root/.ssh/id_rsa"
		rep := goodReport()
		rep.Reason = dirty
		rep.Checks.KVM.Reason = dirty
		clean := SanitizeMicrosandboxReport(*rep)
		for _, bad := range []string{"/home/alice", "MSB_HOME", "afr_", "ghp_", "sk-123", "user:pass", "/root/", "/etc", "/passwd", "shadow", ".ssh", ".."} {
			if strings.Contains(clean.Reason, bad) || strings.Contains(clean.Checks.KVM.Reason, bad) {
				t.Fatalf("sanitizer leaked %q: %s", bad, clean.Reason)
			}
		}
		if !strings.Contains(clean.Reason, "/dev/kvm") {
			t.Fatalf("expected /dev/kvm preserved: %s", clean.Reason)
		}
		long := strings.Repeat("长", 400)
		if got := []rune(SanitizeReasonText(long)); len(got) > 240 {
			t.Fatalf("reason length = %d > 240", len(got))
		}
	})
}

func TestAggregatePlatformMicrosandbox(t *testing.T) {
	base := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	th := MicrosandboxThresholds{MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7"}
	node := func(key string, online, ready bool, t time.Time, kvm, docker string) MicrosandboxNodeObservation {
		checks := MicrosandboxChecks{
			KVM:           MicrosandboxCheck{Status: kvm, Code: "ok"},
			Runtime:       MicrosandboxCheck{Status: "pass", Code: "ok"},
			DockerBuild:   MicrosandboxCheck{Status: docker, Code: "ok"},
			RunnerVersion: MicrosandboxCheck{Status: "pass", Code: "ok"},
		}
		return MicrosandboxNodeObservation{Key: key, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Online: online, Report: &RunnerMicrosandboxReport{
			ProbedAt: t, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", MsbVersion: "0.8.7", Ready: ready, Checks: checks,
		}}
	}
	t.Run("zero one many ready contribution 0 1 1", func(t *testing.T) {
		if got := AggregatePlatformMicrosandbox(nil, th); got.State != MicrosandboxStateOffline || got.Contribution != 0 {
			t.Fatalf("empty = %+v", got)
		}
		one := AggregatePlatformMicrosandbox([]MicrosandboxNodeObservation{node("a", true, true, base, "pass", "pass")}, th)
		many := AggregatePlatformMicrosandbox([]MicrosandboxNodeObservation{node("b", true, true, base.Add(time.Minute), "pass", "pass"), node("a", true, true, base, "pass", "pass")}, th)
		if one.Contribution != 1 || !one.Ready || many.Contribution != 1 || !many.Ready {
			t.Fatalf("one=%+v many=%+v", one, many)
		}
		if many.ProbedAt != base.Add(time.Minute) {
			t.Fatalf("expected latest ready representative, got %+v", many)
		}
	})
	t.Run("never splice different nodes", func(t *testing.T) {
		a := node("a", true, false, base, "pass", "fail")
		b := node("b", true, false, base.Add(time.Minute), "fail", "pass")
		got := AggregatePlatformMicrosandbox([]MicrosandboxNodeObservation{a, b}, th)
		if got.Ready || got.Contribution != 0 || got.State != MicrosandboxStateNotReady {
			t.Fatalf("spliced ready: %+v", got)
		}
		// Newest is b: kvm fail, docker pass. All four fields must come from b.
		if got.Checks.KVM.Status != "fail" || got.Checks.DockerBuild.Status != "pass" {
			t.Fatalf("checks not from single representative b: %+v", got.Checks)
		}
	})
	t.Run("all offline shows offline", func(t *testing.T) {
		got := AggregatePlatformMicrosandbox([]MicrosandboxNodeObservation{node("a", false, true, base, "pass", "pass")}, th)
		if got.State != MicrosandboxStateOffline || got.Online || got.Contribution != 0 {
			t.Fatalf("offline aggregate = %+v", got)
		}
	})
}

func TestRunnerVersionConstantsUnchanged(t *testing.T) {
	if RunnerVersionDefaultSelection != "0.8.0" || RunnerVersionDockerExit != "0.13.8" || RunnerVersionPrivilegedSandbox != "0.13.2" || RunnerVersionDockerSandboxLimits != "0.12.6" {
		t.Fatal("existing runner version constants changed")
	}
	if RunnerVersionMicrosandbox != "0.14.0" || MicrosandboxMinMsbVersion != "0.8.7" {
		t.Fatalf("unexpected microsandbox thresholds: %s / %s", RunnerVersionMicrosandbox, MicrosandboxMinMsbVersion)
	}
}

func TestEvaluateUnknownRuntimeWithEmptyMsbVersionStaysUnknown(t *testing.T) {
	now := time.Now().UTC()
	rep := &RunnerMicrosandboxReport{
		ProbeToken: "t1", ProbedAt: now, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", MsbVersion: "",
		Checks: MicrosandboxChecks{
			KVM:           MicrosandboxCheck{Status: "pass", Code: "ok"},
			Runtime:       MicrosandboxCheck{Status: "unknown", Code: "msb_doctor_timeout", Reason: "msb doctor 自检超时"},
			DockerBuild:   MicrosandboxCheck{Status: "pass", Code: "ok"},
			RunnerVersion: MicrosandboxCheck{Status: "pass", Code: "ok"},
		},
	}
	st := EvaluateNodeMicrosandbox("linux", "amd64", "0.14.0", true, rep, "t1", MicrosandboxThresholds{MinRunnerVersion: "0.14.0", MinMsbVersion: "0.8.7"})
	if st.Ready || st.Checks.Runtime.Status != MicrosandboxCheckUnknown || st.Checks.Runtime.Code == MicrosandboxCodeMSBVersionLow {
		t.Fatalf("unconfirmed doctor timeout with empty msbVersion must stay unknown: %+v", st.Checks.Runtime)
	}
}

func TestNewMicrosandboxTokenUniqueAndWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 16; i++ {
		tok := NewMicrosandboxToken()
		if len(tok) != 64 || seen[tok] {
			t.Fatalf("bad or duplicate token %q", tok)
		}
		seen[tok] = true
	}
}
