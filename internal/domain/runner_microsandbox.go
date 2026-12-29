package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"sync/atomic"

	"agentflow/internal/config"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// RunnerVersionMicrosandbox is the first formal Runner release that ships the
// Microsandbox host readiness probe. Existing sandbox gates are independent.
const RunnerVersionMicrosandbox = config.DefaultMicrosandboxMinRunnerVersion

// MicrosandboxMinMsbVersion is the minimum verified msb host runtime version
// (official 0.8.7 release; verified with its bundled libkrunfw on Linux x86_64).
// Neither the prototype 0.15.0 nor the local sample 0.8.6 is a contract value.
const MicrosandboxMinMsbVersion = config.DefaultMicrosandboxMinMsbVersion

const (
	MicrosandboxCheckPass    = "pass"
	MicrosandboxCheckFail    = "fail"
	MicrosandboxCheckUnknown = "unknown"
)

const (
	MicrosandboxStateReady       = "ready"
	MicrosandboxStateNotReady    = "not_ready"
	MicrosandboxStateUnsupported = "unsupported"
	MicrosandboxStateOffline     = "offline"
)

const (
	MicrosandboxCodeOK                   = "ok"
	MicrosandboxCodeNotApplicable        = "not_applicable"
	MicrosandboxCodeUnknown              = "unknown"
	MicrosandboxCodeProbeInternalError   = "probe_internal_error"
	MicrosandboxCodeNoValidResult        = "no_valid_result"
	MicrosandboxCodeLegacyNoReport       = "legacy_runner_no_report"
	MicrosandboxCodeKVMMissing           = "kvm_missing"
	MicrosandboxCodeKVMPermission        = "kvm_permission"
	MicrosandboxCodeKVMUnavailable       = "kvm_unavailable"
	MicrosandboxCodeKVMUnconfirmed       = "kvm_doctor_unconfirmed"
	MicrosandboxCodeMSBMissing           = "msb_missing"
	MicrosandboxCodeMSBVersionLow        = "msb_version_low"
	MicrosandboxCodeMSBRuntimeUnhealthy  = "msb_runtime_unhealthy"
	MicrosandboxCodeMSBVersionUnparsable = "msb_version_unparseable"
	MicrosandboxCodeMSBDoctorTimeout     = "msb_doctor_timeout"
	MicrosandboxCodeMSBDoctorUnparseable = "msb_doctor_unparseable"
	MicrosandboxCodeMSBDoctorFailed      = "msb_doctor_failed"
	MicrosandboxCodeDockerRemoteOnly     = "docker_remote_only"
	MicrosandboxCodeDockerDaemonStopped  = "docker_daemon_stopped"
	MicrosandboxCodeDockerPermission     = "docker_permission_denied"
	MicrosandboxCodeDockerCLIMissing     = "docker_cli_missing"
	MicrosandboxCodeDockerBuild          = "docker_build_unavailable"
	MicrosandboxCodeDockerExport         = "docker_export_unavailable"
	MicrosandboxCodeDockerCheckTimeout   = "docker_check_timeout"
	MicrosandboxCodeDockerProbeTimeout   = "docker_probe_timeout"
	MicrosandboxCodeRunnerVersionLow     = "runner_version_low"
	MicrosandboxCodeUnsupportedOS        = "unsupported_os"
	MicrosandboxCodeUnsupportedArch      = "unsupported_arch"
	MicrosandboxCodePlatformOffline      = "platform_offline"
)

// LegacyRunnerNoReportReason is the summary code for old Runners that never
// reported a Microsandbox probe and are below the minimum Runner version.
const LegacyRunnerNoReportReason = MicrosandboxCodeLegacyNoReport

// MicrosandboxCheck is one of the four tri-state readiness checks.
type MicrosandboxCheck struct {
	Status string `json:"status"`
	Code   string `json:"code"`
	Reason string `json:"reason,omitempty"`
}

// MicrosandboxChecks always carries exactly the four fixed check keys so that
// a platform aggregate can never merge fields from different nodes.
type MicrosandboxChecks struct {
	KVM           MicrosandboxCheck `json:"kvm"`
	Runtime       MicrosandboxCheck `json:"runtime"`
	DockerBuild   MicrosandboxCheck `json:"dockerBuild"`
	RunnerVersion MicrosandboxCheck `json:"runnerVersion"`
}

// RunnerMicrosandboxReport is the internal persisted/uploaded local probe
// result for one node at one completion time. It is never serialized directly
// on public Runner views.
type RunnerMicrosandboxReport struct {
	ProbeToken    string             `json:"probeToken,omitempty"`
	InstanceID    string             `json:"instanceId,omitempty"`
	ProbedAt      time.Time          `json:"probedAt"`
	OS            string             `json:"os"`
	Arch          string             `json:"arch"`
	RunnerVersion string             `json:"runnerVersion"`
	MsbVersion    string             `json:"msbVersion,omitempty"`
	Ready         bool               `json:"ready"`
	Checks        MicrosandboxChecks `json:"checks"`
	ReasonCode    string             `json:"reasonCode"`
	Reason        string             `json:"reason"`
}

// MicrosandboxStatus is the server-derived view returned in runner.msb and
// platformRunner.msb. It intentionally contains no tokens, instance IDs or
// host filesystem paths.
type MicrosandboxStatus struct {
	State           string             `json:"state"`
	Online          bool               `json:"online"`
	Ready           bool               `json:"ready"`
	Supported       bool               `json:"supported"`
	Legacy          bool               `json:"legacy,omitempty"`
	AwaitingReprobe bool               `json:"awaitingReprobe,omitempty"`
	OS              string             `json:"os"`
	Arch            string             `json:"arch"`
	RunnerVersion   string             `json:"runnerVersion"`
	MsbVersion      string             `json:"msbVersion,omitempty"`
	ProbedAt        time.Time          `json:"probedAt,omitempty"`
	Checks          MicrosandboxChecks `json:"checks"`
	ReasonCode      string             `json:"reasonCode"`
	Reason          string             `json:"reason"`
	Contribution    int                `json:"contribution"`
}

type MicrosandboxThresholds struct {
	MinRunnerVersion string `json:"minRunnerVersion"`
	MinMsbVersion    string `json:"minMsbVersion"`
}

type RunnerMicrosandboxProbeConfig struct {
	IntervalSeconds  int    `json:"intervalSeconds"`
	TimeoutSeconds   int    `json:"timeoutSeconds"`
	MinRunnerVersion string `json:"minRunnerVersion"`
	MinMsbVersion    string `json:"minMsbVersion"`
	ProbeToken       string `json:"probeToken"`
}

// MicrosandboxNodeResult is the server-verified per-node contract consumed by
// FR-005 auto selection and FR-006 scheduling admission.
type MicrosandboxNodeResult struct {
	RunnerID   string             `json:"-"`
	InstanceID string             `json:"-"`
	Kind       string             `json:"kind"`
	Online     bool               `json:"online"`
	Msb        MicrosandboxStatus `json:"msb"`
}

// MicrosandboxNodeObservation is one platform execution node's local inputs
// for AggregatePlatformMicrosandbox. Key is only used for deterministic
// tie-breaking and is never returned.
type MicrosandboxNodeObservation struct {
	Key           string
	OS            string
	Arch          string
	RunnerVersion string
	Online        bool
	ProbeToken    string
	Report        *RunnerMicrosandboxReport
}

// VersionAtLeast wraps the shared numeric dotted version comparator.
func VersionAtLeast(have, want string) bool {
	if strings.TrimSpace(want) == "" || !numericDottedVersion(want) || !numericDottedVersion(have) {
		return false
	}
	return versionAtLeast(have, want)
}

func numericDottedVersion(v string) bool {
	return numericVersionPattern.MatchString(strings.TrimSpace(v))
}

var (
	numericVersionPattern = regexp.MustCompile(`^v?\d+(\.\d+){1,3}$`)
	reasonVersionPattern  = regexp.MustCompile(`^v?\d+(\.\d+){1,3}([+-][0-9A-Za-z.-]+)?$`)
	ansiPattern           = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	urlUserinfoPattern    = regexp.MustCompile(`(https?|tcp|ssh)://[^\s/@]+@`)
	schemeURLPattern      = regexp.MustCompile(`(?:https?|tcp|ssh|unix)://[^\s，。；;]+`)
	msbHomeAssignPattern  = regexp.MustCompile(`MSB_HOME\s*=\s*[^\s，。；;]+`)
	msbHomePattern        = regexp.MustCompile(`\bMSB_HOME\b`)
	windowsPathPattern    = regexp.MustCompile(`(?:[A-Za-z]:\\|\\\\)[^\s，。；;]+`)
	multiUnixPathPattern  = regexp.MustCompile(`/(?:[^\s/，。；;：:、()"'\[\]]+/)+[^\s/，。；;：:、()"'\[\]]*`)
	unixPathPattern       = regexp.MustCompile(`(?:^|[\s(（=:：])/(?:[^\s/，。；;：:、()"'\[\]]+)`)
	relTraversePattern    = regexp.MustCompile(`(?:\.\./)+[^\s，。；;]+`)
	homeTildePattern      = regexp.MustCompile(`~/[^\s，。；;]+`)
	tokenPattern          = regexp.MustCompile(`(?:\b(?:afr|ghp|gho|ghs)_[A-Za-z0-9_-]{4,}|\bsk-[A-Za-z0-9_-]{6,}|\bsk_[A-Za-z0-9_-]{6,})`)
	secretKVPattern       = regexp.MustCompile(`(?i)(token|api[_-]?key|password|passwd|secret)\s*[:=]\s*[^\s，。；;]+`)
	spacesPattern         = regexp.MustCompile(`\s+`)
)

const kvmPlaceholder = "KVM_DEVICE_LITERAL_XYZ"

// SanitizeReasonText removes host paths (except the /dev/kvm literal), MSB_HOME,
// credentials, tokens and control characters, and bounds length to 240 runes.
func SanitizeReasonText(text string) string {
	s := ansiPattern.ReplaceAllString(text, "")
	s = strings.ReplaceAll(s, "/dev/kvm", kvmPlaceholder)
	s = urlUserinfoPattern.ReplaceAllString(s, "$1://")
	s = schemeURLPattern.ReplaceAllString(s, " ")
	s = msbHomeAssignPattern.ReplaceAllString(s, " ")
	s = msbHomePattern.ReplaceAllString(s, " ")
	s = windowsPathPattern.ReplaceAllString(s, " ")
	s = homeTildePattern.ReplaceAllString(s, " ")
	s = relTraversePattern.ReplaceAllString(s, " ")
	s = multiUnixPathPattern.ReplaceAllString(s, " ")
	s = unixPathPattern.ReplaceAllString(s, " ")
	s = tokenPattern.ReplaceAllString(s, "[已隐藏]")
	s = secretKVPattern.ReplaceAllString(s, "$1=[已隐藏]")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	s = strings.ReplaceAll(s, kvmPlaceholder, "/dev/kvm")
	runes := []rune(s)
	if len(runes) > 240 {
		s = string(runes[:239]) + "…"
	}
	return s
}

var allowedMicrosandboxCodes = map[string]bool{
	MicrosandboxCodeOK: true, MicrosandboxCodeNotApplicable: true, MicrosandboxCodeUnknown: true,
	MicrosandboxCodeProbeInternalError: true, MicrosandboxCodeNoValidResult: true, MicrosandboxCodeLegacyNoReport: true,
	MicrosandboxCodeKVMMissing: true, MicrosandboxCodeKVMPermission: true, MicrosandboxCodeKVMUnavailable: true, MicrosandboxCodeKVMUnconfirmed: true,
	MicrosandboxCodeMSBMissing: true, MicrosandboxCodeMSBVersionLow: true, MicrosandboxCodeMSBRuntimeUnhealthy: true,
	MicrosandboxCodeMSBVersionUnparsable: true, MicrosandboxCodeMSBDoctorTimeout: true, MicrosandboxCodeMSBDoctorUnparseable: true, MicrosandboxCodeMSBDoctorFailed: true,
	MicrosandboxCodeDockerRemoteOnly: true, MicrosandboxCodeDockerDaemonStopped: true, MicrosandboxCodeDockerPermission: true,
	MicrosandboxCodeDockerCLIMissing: true, MicrosandboxCodeDockerBuild: true, MicrosandboxCodeDockerExport: true,
	MicrosandboxCodeDockerCheckTimeout: true, MicrosandboxCodeDockerProbeTimeout: true,
	MicrosandboxCodeRunnerVersionLow: true, MicrosandboxCodeUnsupportedOS: true, MicrosandboxCodeUnsupportedArch: true,
	MicrosandboxCodePlatformOffline: true, "awaiting_reprobe": true, "offline": true, "docker_probe_failed": true,
}

func sanitizeCode(code, fallback string) string {
	if allowedMicrosandboxCodes[code] {
		return code
	}
	return fallback
}

func sanitizeTokenField(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) > max {
		s = s[:max]
	}
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return -1
	}, s)
}

func normalizeMicrosandboxCheck(c MicrosandboxCheck) MicrosandboxCheck {
	switch c.Status {
	case MicrosandboxCheckPass:
		c.Code = "ok"
		c.Reason = SanitizeReasonText(c.Reason)
		return c
	case MicrosandboxCheckFail:
		c.Code = sanitizeCode(c.Code, MicrosandboxCodeUnknown)
		if c.Code == "ok" {
			c.Code = MicrosandboxCodeUnknown
		}
	default:
		c.Status = MicrosandboxCheckUnknown
		c.Code = sanitizeCode(c.Code, MicrosandboxCodeUnknown)
		if c.Code == "ok" {
			c.Code = MicrosandboxCodeUnknown
		}
	}
	c.Reason = SanitizeReasonText(c.Reason)
	return c
}

func sanitizeChecks(c MicrosandboxChecks) MicrosandboxChecks {
	return MicrosandboxChecks{
		KVM:           normalizeMicrosandboxCheck(c.KVM),
		Runtime:       normalizeMicrosandboxCheck(c.Runtime),
		DockerBuild:   normalizeMicrosandboxCheck(c.DockerBuild),
		RunnerVersion: normalizeMicrosandboxCheck(c.RunnerVersion),
	}
}

func unknownChecks(code, reason string) MicrosandboxChecks {
	mk := func() MicrosandboxCheck {
		return MicrosandboxCheck{Status: MicrosandboxCheckUnknown, Code: code, Reason: reason}
	}
	return MicrosandboxChecks{KVM: mk(), Runtime: mk(), DockerBuild: mk(), RunnerVersion: mk()}
}

// SanitizeMicrosandboxReport copies a report and strips unsafe text before
// persistence or evaluation.
func SanitizeMicrosandboxReport(rep RunnerMicrosandboxReport) RunnerMicrosandboxReport {
	rep.ProbeToken = sanitizeTokenField(rep.ProbeToken, 64)
	rep.InstanceID = sanitizeTokenField(rep.InstanceID, 64)
	rep.OS = strings.ToLower(sanitizeTokenField(rep.OS, 32))
	rep.Arch = strings.ToLower(sanitizeTokenField(rep.Arch, 32))
	rep.RunnerVersion = sanitizeTokenField(rep.RunnerVersion, 64)
	rep.MsbVersion = strings.TrimSpace(rep.MsbVersion)
	if !reasonVersionPattern.MatchString(rep.MsbVersion) {
		rep.MsbVersion = ""
	}
	rep.Checks = sanitizeChecks(rep.Checks)
	rep.ReasonCode = sanitizeCode(rep.ReasonCode, MicrosandboxCodeUnknown)
	rep.Reason = SanitizeReasonText(rep.Reason)
	if rep.Reason == "" {
		rep.Reason = "Microsandbox 探测结果未确认"
	}
	return rep
}

// NormalizeMicrosandboxArch maps amd64/aarch64 aliases to canonical names.
func NormalizeMicrosandboxArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "amd64", "x86_64":
		return "x86_64"
	case "arm64", "aarch64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}

// SupportedMicrosandboxHost reports whether os/arch is Linux x86_64 or arm64.
func SupportedMicrosandboxHost(osName, arch string) (string, bool, string) {
	normArch := NormalizeMicrosandboxArch(arch)
	if strings.ToLower(strings.TrimSpace(osName)) != "linux" {
		return normArch, false, MicrosandboxCodeUnsupportedOS
	}
	if normArch != "x86_64" && normArch != "arm64" {
		return normArch, false, MicrosandboxCodeUnsupportedArch
	}
	return normArch, true, ""
}

func normalizedThresholds(t MicrosandboxThresholds) MicrosandboxThresholds {
	if strings.TrimSpace(t.MinRunnerVersion) == "" || !numericDottedVersion(t.MinRunnerVersion) {
		t.MinRunnerVersion = RunnerVersionMicrosandbox
	}
	if strings.TrimSpace(t.MinMsbVersion) == "" || !numericDottedVersion(t.MinMsbVersion) {
		t.MinMsbVersion = MicrosandboxMinMsbVersion
	}
	return t
}

func runnerVersionCheck(runnerVersion string, t MicrosandboxThresholds) MicrosandboxCheck {
	if VersionAtLeast(runnerVersion, t.MinRunnerVersion) {
		return MicrosandboxCheck{Status: MicrosandboxCheckPass, Code: "ok", Reason: "Runner 版本满足要求"}
	}
	return MicrosandboxCheck{
		Status: MicrosandboxCheckFail, Code: MicrosandboxCodeRunnerVersionLow,
		Reason: SanitizeReasonText("Runner 版本未达到 Microsandbox 最低要求（需 Runner ≥ " + t.MinRunnerVersion + "）"),
	}
}

// EvaluateRunnerMicrosandbox evaluates a self-hosted or pool Runner row.
func EvaluateRunnerMicrosandbox(r Runner, t MicrosandboxThresholds) MicrosandboxStatus {
	return EvaluateNodeMicrosandbox(r.OS, r.Arch, r.RunnerVersion, r.Status == RunnerStatusOnline, r.MicrosandboxReport, r.MicrosandboxProbeToken, t)
}

// EvaluateNodeMicrosandbox independently recomputes online, OS/arch, version
// thresholds, probe token freshness and tri-state results. Client Ready and any
// time-based grace period are deliberately ignored.
func EvaluateNodeMicrosandbox(osName, arch, runnerVersion string, online bool, report *RunnerMicrosandboxReport, expectedProbeToken string, t MicrosandboxThresholds) MicrosandboxStatus {
	t = normalizedThresholds(t)
	normArch, supported, sysCode := SupportedMicrosandboxHost(osName, arch)
	if strings.TrimSpace(runnerVersion) == "" && report != nil {
		runnerVersion = report.RunnerVersion
	}
	st := MicrosandboxStatus{
		State: MicrosandboxStateNotReady, Online: online, Supported: supported,
		OS: sanitizeTokenField(osName, 32), Arch: normArch,
		RunnerVersion: sanitizeTokenField(runnerVersion, 64),
	}
	if !supported {
		st.State = MicrosandboxStateUnsupported
		st.Ready = false
		st.ReasonCode = sysCode
		st.Checks = unknownChecks(MicrosandboxCodeNotApplicable, "当前系统或架构不支持 Microsandbox")
		// All four items stay non-applicable on unsupported hosts.
		st.Checks.RunnerVersion = MicrosandboxCheck{Status: MicrosandboxCheckUnknown, Code: MicrosandboxCodeNotApplicable, Reason: "当前系统或架构不支持 Microsandbox"}
		osLabel := strings.TrimSpace(osName)
		if osLabel == "" {
			osLabel = "unknown"
		}
		st.Reason = SanitizeReasonText("仅支持开启 KVM 的 Linux（x86_64 / arm64）执行机器，当前为 " + osLabel + "/" + normArch + "；不影响现有 Docker / 系统轻量隔离能力")
		return st
	}
	if !online {
		st.State = MicrosandboxStateOffline
		st.Online = false
		st.Ready = false
		st.ReasonCode = "offline"
		st.Checks = unknownChecks(MicrosandboxCodeUnknown, "离线前未收到 Microsandbox 探测结果")
		if report != nil {
			clean := SanitizeMicrosandboxReport(*report)
			st.Checks = clean.Checks
			st.MsbVersion = clean.MsbVersion
			st.ProbedAt = clean.ProbedAt
		}
		st.Reason = "机器离线，不计入 Microsandbox 在线就绪数量"
		return st
	}

	rvCheck := runnerVersionCheck(st.RunnerVersion, t)
	st.Checks.RunnerVersion = rvCheck
	if report == nil || report.ProbedAt.IsZero() {
		st.Checks.KVM = MicrosandboxCheck{Status: MicrosandboxCheckUnknown, Code: MicrosandboxCodeUnknown, Reason: "尚未确认 KVM 状态"}
		st.Checks.Runtime = MicrosandboxCheck{Status: MicrosandboxCheckUnknown, Code: MicrosandboxCodeUnknown, Reason: "尚未确认 msb 运行时状态"}
		st.Checks.DockerBuild = MicrosandboxCheck{Status: MicrosandboxCheckUnknown, Code: MicrosandboxCodeUnknown, Reason: "尚未确认 Docker 构建状态"}
		if !VersionAtLeast(st.RunnerVersion, t.MinRunnerVersion) {
			st.Legacy = true
			st.ReasonCode = MicrosandboxCodeLegacyNoReport
			st.Reason = SanitizeReasonText("当前 Runner 未上报 Microsandbox 探测，需升级至 " + t.MinRunnerVersion + " 及以上")
		} else {
			st.ReasonCode = MicrosandboxCodeNoValidResult
			st.Reason = "尚未收到有效 Microsandbox 探测结果"
		}
		return st
	}

	clean := SanitizeMicrosandboxReport(*report)
	st.MsbVersion = clean.MsbVersion
	st.ProbedAt = clean.ProbedAt
	st.Checks = clean.Checks
	st.Checks.RunnerVersion = rvCheck

	if expectedProbeToken != "" && clean.ProbeToken != expectedProbeToken {
		st.AwaitingReprobe = true
		st.State = MicrosandboxStateNotReady
		st.Ready = false
		st.ReasonCode = clean.ReasonCode
		if st.ReasonCode == "" || st.ReasonCode == MicrosandboxCodeOK {
			st.ReasonCode = MicrosandboxCodeNoValidResult
		}
		st.Reason = SanitizeReasonText("重启/恢复在线后需重新探测确认：" + clean.Reason)
		return st
	}

	// Server-side independent msb version gate.
	msbOK := clean.MsbVersion != "" && VersionAtLeast(clean.MsbVersion, t.MinMsbVersion)
	if !msbOK {
		if clean.MsbVersion == "" {
			// Preserve explicit known failures (msb_missing / unhealthy). Unconfirmed
			// checks (timeout, crash, unparseable) stay unknown and never claim missing.
			if st.Checks.Runtime.Status != MicrosandboxCheckFail {
				code := st.Checks.Runtime.Code
				if code == "" || code == MicrosandboxCodeOK {
					code = MicrosandboxCodeMSBVersionUnparsable
				}
				reason := st.Checks.Runtime.Reason
				if reason == "" || code == MicrosandboxCodeMSBVersionUnparsable {
					reason = "msb 版本为空或自检未完成，运行时未确认"
				}
				st.Checks.Runtime = MicrosandboxCheck{Status: MicrosandboxCheckUnknown, Code: code, Reason: SanitizeReasonText(reason)}
			}
		} else {
			st.Checks.Runtime = MicrosandboxCheck{
				Status: MicrosandboxCheckFail, Code: MicrosandboxCodeMSBVersionLow,
				Reason: SanitizeReasonText("msb 版本 " + clean.MsbVersion + " 低于最低兼容版本 " + t.MinMsbVersion),
			}
		}
	}

	items := []MicrosandboxCheck{st.Checks.KVM, st.Checks.Runtime, st.Checks.DockerBuild, st.Checks.RunnerVersion}
	ready := true
	var codes, reasons []string
	for _, item := range items {
		if item.Status != MicrosandboxCheckPass {
			ready = false
			codes = append(codes, item.Code)
			if item.Reason != "" {
				reasons = append(reasons, item.Reason)
			}
		}
	}
	if ready {
		st.State = MicrosandboxStateReady
		st.Ready = true
		st.ReasonCode = MicrosandboxCodeOK
		st.Reason = "四项检查全部通过"
		return st
	}
	st.State = MicrosandboxStateNotReady
	st.Ready = false
	st.ReasonCode = codes[0]
	if len(reasons) > 0 {
		st.Reason = SanitizeReasonText(strings.Join(reasons, "；"))
	} else {
		st.Reason = SanitizeReasonText(clean.Reason)
	}
	if st.Reason == "" {
		st.Reason = "Microsandbox 尚未就绪"
	}
	return st
}

// AggregatePlatformMicrosandbox picks one representative node without ever
// mixing check fields across nodes. Platform contributes at most 1.
func AggregatePlatformMicrosandbox(nodes []MicrosandboxNodeObservation, t MicrosandboxThresholds) MicrosandboxStatus {
	type candidate struct {
		key string
		st  MicrosandboxStatus
	}
	var onlineReady, onlineAll, offlineAll []candidate
	for _, n := range nodes {
		st := EvaluateNodeMicrosandbox(n.OS, n.Arch, n.RunnerVersion, n.Online, n.Report, n.ProbeToken, t)
		c := candidate{key: n.Key, st: st}
		if n.Online {
			onlineAll = append(onlineAll, c)
			if st.Ready {
				onlineReady = append(onlineReady, c)
			}
		} else {
			offlineAll = append(offlineAll, c)
		}
	}
	lessNewer := func(a, b candidate) bool {
		aZero, bZero := a.st.ProbedAt.IsZero(), b.st.ProbedAt.IsZero()
		if aZero != bZero {
			return !aZero
		}
		if !a.st.ProbedAt.Equal(b.st.ProbedAt) {
			return a.st.ProbedAt.After(b.st.ProbedAt)
		}
		return a.key < b.key
	}
	if len(onlineReady) > 0 {
		sort.Slice(onlineReady, func(i, j int) bool { return lessNewer(onlineReady[i], onlineReady[j]) })
		st := onlineReady[0].st
		st.State = MicrosandboxStateReady
		st.Ready = true
		st.Online = true
		st.Contribution = 1
		st.Reason = SanitizeReasonText("范围内在线平台节点已满足全部四项；" + st.Reason)
		return st
	}
	if len(onlineAll) > 0 {
		sort.Slice(onlineAll, func(i, j int) bool { return lessNewer(onlineAll[i], onlineAll[j]) })
		st := onlineAll[0].st
		if st.State != MicrosandboxStateUnsupported {
			st.State = MicrosandboxStateNotReady
		}
		st.Online = true
		st.Ready = false
		st.Contribution = 0
		return st
	}
	st := MicrosandboxStatus{
		State: MicrosandboxStateOffline, Online: false, Ready: false, Supported: true, Contribution: 0,
		ReasonCode: MicrosandboxCodePlatformOffline, Reason: "项目可调度范围内平台执行节点均离线，贡献 0 台",
		Checks: unknownChecks(MicrosandboxCodeUnknown, "平台节点离线"),
	}
	// Prefer the latest historical offline diagnosis if any exists, keeping one node only.
	if len(offlineAll) > 0 {
		sort.Slice(offlineAll, func(i, j int) bool { return lessNewer(offlineAll[i], offlineAll[j]) })
		c := offlineAll[0].st
		if !c.ProbedAt.IsZero() {
			st.OS, st.Arch = c.OS, c.Arch
			st.RunnerVersion, st.MsbVersion = c.RunnerVersion, c.MsbVersion
			st.ProbedAt, st.Checks = c.ProbedAt, c.Checks
		}
	}
	return st
}

var microsandboxTokenFallbackSeq atomic.Uint64

// NewMicrosandboxToken returns a 64-hex-character random probe token. It is the
// single implementation shared by RunnersRepo, httpapi and platform Engine.
func NewMicrosandboxToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err == nil {
		return hex.EncodeToString(b)
	}
	// Defensive fallback that still produces exactly 64 hex characters and never panics.
	fb := sha256.Sum256([]byte(strings.Join([]string{
		time.Now().UTC().Format(time.RFC3339Nano),
		strconv.Itoa(os.Getpid()),
		strconv.FormatUint(microsandboxTokenFallbackSeq.Add(1), 10),
	}, ":")))
	return hex.EncodeToString(fb[:])
}
