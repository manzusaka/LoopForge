package msbprobe

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)

// DoctorResult summarizes one host-only `msb doctor` invocation.
type DoctorResult struct {
	HostReady         bool
	KVMAccessOK       bool
	KVMFailure        bool
	KVMFailureCode    string
	KVMFailureReason  string
	RuntimeFailure    bool
	RuntimeComponents []string
	RuntimeOK         bool
	TimedOut          bool
	HasRuntimeCheck   bool
}

// ParseDoctorOutput classifies plain-text host `msb doctor` output without
// returning raw host paths or lines. Both stdout and stderr are inspected.
func ParseDoctorOutput(stdout, stderr string, exitCode int, timedOut bool) DoctorResult {
	res := DoctorResult{TimedOut: timedOut}
	combined := ansiRE.ReplaceAllString(stdout+"\n"+stderr, "")
	for _, raw := range strings.Split(combined, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "•") || strings.HasPrefix(line, "→") {
			continue
		}
		lowerLine := strings.ToLower(line)
		if strings.HasPrefix(lowerLine, "warn") {
			continue
		}
		r, size := utf8.DecodeRuneInString(line)
		status := ""
		switch r {
		case '✓', '✔':
			status = "pass"
		case '✗', '✘', '×':
			status = "fail"
		case '!', '⚠':
			status = "warn"
		default:
			continue
		}
		rest := strings.TrimSpace(line[size:])
		restLower := strings.ToLower(rest)
		if strings.Contains(rest, "Host setup is ready") {
			if status == "pass" && !timedOut {
				res.HostReady = true
			}
			continue
		}
		// Informational labels are never check items.
		if strings.HasPrefix(rest, "MSB_HOME") || strings.HasPrefix(rest, "Platform") || strings.HasPrefix(rest, "Version") || strings.HasPrefix(rest, "Secret store") {
			continue
		}
		isKVM := strings.HasPrefix(rest, "KVM") || strings.HasPrefix(rest, "kvm") || strings.HasPrefix(rest, "CPU virt") || strings.Contains(restLower, "kvm ")
		if status == "warn" {
			if exitCode == 0 {
				continue
			}
			// Non-fatal-looking warning with non-zero exit: only treat known KVM failure text as KVM failure.
			if isKVM && (strings.Contains(restLower, "permission") || strings.Contains(restLower, "denied")) {
				status = "fail"
			} else {
				continue
			}
		}
		if isKVM {
			if status == "fail" {
				res.KVMFailure = true
				isAccess := strings.HasPrefix(rest, "KVM access") || strings.Contains(restLower, "permission") || strings.Contains(restLower, "denied") || strings.Contains(rest, "权限")
				if isAccess {
					res.KVMFailureCode = "kvm_permission"
					res.KVMFailureReason = "KVM 设备存在但当前执行身份访问权限不足"
				} else if res.KVMFailureCode == "" {
					res.KVMFailureCode = "kvm_unavailable"
					res.KVMFailureReason = "CPU 虚拟化或 KVM 配置不可用"
				}
			} else if status == "pass" {
				if strings.HasPrefix(rest, "KVM access") {
					res.KVMAccessOK = true
				}
			}
			continue
		}
		// Remaining status lines belong to the runtime group (msb, libkrunfw, future deps).
		res.HasRuntimeCheck = true
		if status == "fail" {
			res.RuntimeFailure = true
			switch {
			case strings.HasPrefix(rest, "libkrunfw"):
				if !containsString(res.RuntimeComponents, "libkrunfw") {
					res.RuntimeComponents = append(res.RuntimeComponents, "libkrunfw")
				}
			case strings.HasPrefix(rest, "msb "):
				if !containsString(res.RuntimeComponents, "msb") {
					res.RuntimeComponents = append(res.RuntimeComponents, "msb")
				}
			}
		}
	}
	res.RuntimeOK = !res.RuntimeFailure && !timedOut && (res.HostReady || (exitCode == 0 && res.HasRuntimeCheck))
	return res
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
