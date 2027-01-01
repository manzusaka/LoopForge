package engine

import (
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
)

func putAdmissionRunner(t *testing.T, s *repo.Store, id, osName, arch, version, status string, owner int64) domain.Runner {
	t.Helper()
	r := domain.Runner{
		ID: id, Name: id, OS: osName, Arch: arch, RunnerVersion: version,
		Status: status, OwnerUserID: owner, RunLimit: 2, NativeSandboxAvailable: false,
	}
	if err := s.RegisterRunner(r, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRunnerRunLimit(id, 2); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Runner(id)
	if !ok || got.OnlineSeq <= 0 {
		t.Fatalf("runner %s missing or online_seq not initialized: %+v", id, got)
	}
	return got
}

func reportAdmissionRunner(t *testing.T, s *repo.Store, runnerID string, doctorOK, dockerOK bool, checked bool) {
	t.Helper()
	r, ok := s.Runner(runnerID)
	if !ok {
		t.Fatalf("runner %s not found", runnerID)
	}
	now := time.Now().UTC()
	rep := domain.MicrosandboxReport{OnlineSeq: r.OnlineSeq}
	if checked {
		rep.DoctorReady, rep.DockerReady, rep.CheckedAt = &doctorOK, &dockerOK, &now
	} else {
		ver := "0.20.0"
		rep.MSBVersion = &ver
	}
	if err := s.ApplyRunnerMicrosandboxReport(runnerID, rep); err != nil {
		t.Fatal(err)
	}
}

func TestMicrosandboxDriverAdmission(t *testing.T) {
	admission := microsandboxDriverAdmission{}

	t.Run("supported platforms and version boundary pass", func(t *testing.T) {
		e, s := retryEngine(t)
		cases := []struct{ name, osName, arch, version string }{
			{"linux-amd64", "linux", "amd64", "0.14.0"},
			{"linux-x86_64", "linux", "x86_64", "0.14.0"},
			{"linux-arm64", "linux", "arm64", "0.15.0"},
			{"linux-aarch64", "linux", "aarch64", "1.0.0"},
			{"darwin-arm64-apple-silicon", "darwin", "arm64", "0.14.0"},
			{"darwin-aarch64", "darwin", "aarch64", "0.14.1"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := putAdmissionRunner(t, s, "r-"+tc.name, tc.osName, tc.arch, tc.version, domain.RunnerStatusOnline, 1)
				reportAdmissionRunner(t, s, r.ID, true, true, true)
				got, ok := s.Runner(r.ID)
				if !ok || !domain.MicrosandboxEffectiveReady(got, microsandboxStatusPtr(got)) {
					t.Fatalf("fixture expected effective ready for %+v", got)
				}
				v := admission.evaluate(sandboxAdmissionTarget{runner: got})
				if !v.allowed || v.reason != "" {
					t.Fatalf("expected allowed, got %+v", v)
				}
			})
		}
		_ = e
	})

	t.Run("unsupported arch, outdated or unknown version diagnostics", func(t *testing.T) {
		_, s := retryEngine(t)
		cases := []struct {
			name, osName, arch, version string
			wantSub                     string
			forbidSub                   []string
		}{
			{"darwin-amd64-intel", "darwin", "amd64", "0.20.0", "平台或架构不支持", nil},
			{"darwin-x86_64-rosetta", "darwin", "x86_64", "0.20.0", "平台或架构不支持", nil},
			{"windows-amd64", "windows", "amd64", "0.20.0", "平台或架构不支持", nil},
			{"linux-arm32", "linux", "armv7", "0.20.0", "平台或架构不支持", nil},
			{"runner-0.13.9", "linux", "amd64", "0.13.9", "低于 Microsandbox 最低版本 0.14.0", nil},
			{"version-empty", "linux", "amd64", "", "无法识别", []string{"msb doctor", "Docker 服务"}},
			{"version-garbage", "linux", "amd64", "not-a-version", "无法识别", []string{"msb doctor", "Docker 服务"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := putAdmissionRunner(t, s, "r-"+tc.name, tc.osName, tc.arch, tc.version, domain.RunnerStatusOnline, 1)
				reportAdmissionRunner(t, s, r.ID, false, false, true) // even failed probe must not mislabel version/unknown
				got, _ := s.Runner(r.ID)
				v := admission.evaluate(sandboxAdmissionTarget{runner: got})
				if v.allowed || !strings.Contains(v.reason, tc.wantSub) {
					t.Fatalf("verdict=%+v, want reason containing %q", v, tc.wantSub)
				}
				for _, bad := range tc.forbidSub {
					if strings.Contains(v.reason, bad) {
						t.Fatalf("reason %q must not contain %q", v.reason, bad)
					}
				}
			})
		}
	})

	t.Run("missing incomplete or stale epoch reports never borrow pool readiness", func(t *testing.T) {
		_, s := retryEngine(t)
		missing := putAdmissionRunner(t, s, "msb-epoch-missing", "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 1)
		reportAdmissionRunner(t, s, missing.ID, true, true, false) // version-only report, CheckedAt stays nil
		gotMissing, _ := s.Runner(missing.ID)
		if v := admission.evaluate(sandboxAdmissionTarget{runner: gotMissing}); v.allowed || !strings.Contains(v.reason, "尚无") || !strings.Contains(v.reason, "有效") {
			t.Fatalf("missing CheckedAt verdict: %+v", v)
		}

		stale := putAdmissionRunner(t, s, "msb-epoch-stale", "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 1)
		reportAdmissionRunner(t, s, stale.ID, true, true, true)
		if err := s.RegisterRunner(domain.Runner{ID: stale.ID, OwnerUserID: 1, OS: "linux", Arch: "amd64", RunnerVersion: "0.14.0", Status: domain.RunnerStatusOnline}, true); err != nil {
			t.Fatal(err)
		}
		gotStale, _ := s.Runner(stale.ID)
		// pool sibling is ready, so a pool-level ReadyCount would be >0
		sibling := putAdmissionRunner(t, s, "msb-epoch-sibling", "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 1)
		reportAdmissionRunner(t, s, sibling.ID, true, true, true)
		poolView := domain.BuildPlatformMicrosandboxView([]domain.Runner{gotStale, func() domain.Runner { x, _ := s.Runner(sibling.ID); return x }()})
		if poolView.ReadyCount != 1 {
			t.Fatalf("expected pool ReadyCount 1, got %d", poolView.ReadyCount)
		}
		if v := admission.evaluate(sandboxAdmissionTarget{runner: gotStale}); v.allowed || !strings.Contains(v.reason, "本次上线周期") {
			t.Fatalf("stale epoch verdict: %+v", v)
		}

		noReport := putAdmissionRunner(t, s, "msb-epoch-none", "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 1)
		gotNone, _ := s.Runner(noReport.ID)
		if v := admission.evaluate(sandboxAdmissionTarget{runner: gotNone}); v.allowed || !strings.Contains(v.reason, "检查结果") {
			t.Fatalf("no report verdict: %+v", v)
		}
	})

	t.Run("offline and local targets fail", func(t *testing.T) {
		_, s := retryEngine(t)
		r := putAdmissionRunner(t, s, "msb-offline", "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 1)
		reportAdmissionRunner(t, s, r.ID, true, true, true)
		if err := s.DB.Table("runners").Where("id = ?", r.ID).Update("status", domain.RunnerStatusOffline).Error; err != nil {
			t.Fatal(err)
		}
		got, _ := s.Runner(r.ID)
		if v := admission.evaluate(sandboxAdmissionTarget{runner: got}); v.allowed || !strings.Contains(v.reason, "不在线") {
			t.Fatalf("offline verdict: %+v", v)
		}
		if v := admission.evaluate(sandboxAdmissionTarget{local: true}); v.allowed || v.reason == "" {
			t.Fatalf("local verdict: %+v", v)
		}
	})

	t.Run("doctor docker single and double failure diagnostics", func(t *testing.T) {
		_, s := retryEngine(t)
		cases := []struct {
			name, state        string
			doctorOK, dockerOK bool
			want               []string
			forbid             []string
		}{
			{"doctor-fail", "unready-doctor", false, true, []string{"msb doctor"}, []string{"Docker 服务"}},
			{"docker-fail", "unready-docker", true, false, []string{"Docker 服务", "当前用户访问权限"}, []string{"msb doctor"}},
			{"both-fail", "unready-both", false, false, []string{"msb doctor", "Docker 服务", "当前用户访问权限"}, nil},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := putAdmissionRunner(t, s, "r-"+tc.name, "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 1)
				reportAdmissionRunner(t, s, r.ID, tc.doctorOK, tc.dockerOK, true)
				got, _ := s.Runner(r.ID)
				v := admission.evaluate(sandboxAdmissionTarget{runner: got})
				if v.allowed {
					t.Fatal("expected not allowed")
				}
				for _, w := range tc.want {
					if !strings.Contains(v.reason, w) {
						t.Fatalf("reason %q missing %q", v.reason, w)
					}
				}
				for _, f := range tc.forbid {
					if strings.Contains(v.reason, f) {
						t.Fatalf("reason %q must not contain %q", v.reason, f)
					}
				}
			})
		}
	})

	t.Run("CheckMicrosandboxRunnerStart honors detail permission", func(t *testing.T) {
		e, s := retryEngine(t)
		r := putAdmissionRunner(t, s, "msb-gated", "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 1)
		reportAdmissionRunner(t, s, r.ID, false, true, true)
		errDetail := e.CheckMicrosandboxRunnerStart("", 1, r.ID, true)
		errHidden := e.CheckMicrosandboxRunnerStart("", 2, r.ID, false)
		if errDetail == nil || !strings.Contains(errDetail.Error(), "msb doctor") {
			t.Fatalf("detailAllowed=true error: %v", errDetail)
		}
		if errHidden == nil || strings.Contains(errHidden.Error(), "msb doctor") {
			t.Fatalf("detailAllowed=false must not leak single-runner detail: %v", errHidden)
		}
		if e.canViewRunnerDiagnostics(r, "", 2, true) {
			t.Fatal("user 2 must not be allowed to view user 1 private runner diagnostics")
		}
		reportAdmissionRunner(t, s, r.ID, true, true, true)
		if err := e.CheckMicrosandboxRunnerStart("", 1, r.ID, true); err != nil {
			t.Fatalf("expected ready runner to pass CheckMicrosandboxRunnerStart: %v", err)
		}
	})
}

func TestDockerAndNativeDriverAdmission(t *testing.T) {
	_, s := retryEngine(t)
	remote := putAdmissionRunner(t, s, "docker-remote", "linux", "amd64", "0.14.0", domain.RunnerStatusOnline, 0)
	remote.NativeSandboxAvailable = false

	dockerOK := dockerDriverAdmission{localDockerOK: func() bool { return true }}
	dockerNo := dockerDriverAdmission{localDockerOK: func() bool { return false }}
	if v := dockerOK.evaluate(sandboxAdmissionTarget{runner: remote}); !v.allowed {
		t.Fatalf("remote docker must be allowed by default: %+v", v)
	}
	if v := dockerNo.evaluate(sandboxAdmissionTarget{local: true}); v.allowed {
		t.Fatal("local docker must follow localDockerOK")
	}
	if v := dockerOK.evaluate(sandboxAdmissionTarget{local: true}); !v.allowed {
		t.Fatal("local docker expected ok")
	}

	native := nativeDriverAdmission{driver: domain.SandboxDriverBwrap, localNativeOK: func(string) bool { return true }}
	if v := native.evaluate(sandboxAdmissionTarget{runner: remote}); v.allowed {
		t.Fatal("native remote without NativeSandboxAvailable must be false")
	}
	if v := native.evaluate(sandboxAdmissionTarget{local: true}); !v.allowed {
		t.Fatal("native local should follow localNativeOK")
	}

	// Microsandbox probe failure does not affect docker/native predicates.
	reportAdmissionRunner(t, s, remote.ID, false, false, true)
	got, _ := s.Runner(remote.ID)
	if v := dockerOK.evaluate(sandboxAdmissionTarget{runner: got}); !v.allowed {
		t.Fatal("MSB failure must not affect docker remote default support")
	}
}
