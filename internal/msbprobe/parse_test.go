package msbprobe

import (
	"strings"
	"testing"
)

const realDoctor086 = `  • Platform            Linux x86_64
  • Version             v0.8.7
  • MSB_HOME            /home/alice/.microsandbox
  • Secret store        keyring (default)
  ✓ msb                 /home/alice/.microsandbox/bin/msb
  ✓ libkrunfw           /home/alice/.microsandbox/lib/libkrunfw.so.5.6.1
warn: Root clone: copy fallback — reflink unavailable
  ✓ CPU virt            vmx
  ✓ KVM device          /dev/kvm
  ✓ KVM access          read/write
  ✓ KVM APICv           enabled by KVM policy
warn: MSB_HOME does not support reflink clones
  → clone=auto will use independent sparse copies
  ✓ Host setup is ready.
`

func TestParseDoctorOutputRealFormat(t *testing.T) {
	r := ParseDoctorOutput("", realDoctor086, 0, false)
	if !r.HostReady || r.KVMFailure || !r.KVMAccessOK || r.RuntimeFailure || !r.RuntimeOK {
		t.Fatalf("real doctor output should be healthy: %+v", r)
	}
}

func TestParseDoctorFailureGroups(t *testing.T) {
	perm := strings.Replace(realDoctor086, "✓ KVM access          read/write", "✗ KVM access          permission denied", 1)
	r := ParseDoctorOutput(perm, "", 1, false)
	if r.KVMFailureCode != "kvm_permission" || !r.RuntimeOK {
		t.Fatalf("permission failure misclassified: %+v", r)
	}
	lib := strings.Replace(realDoctor086, "✓ libkrunfw           /home/alice/.microsandbox/lib/libkrunfw.so.5.6.1", "✗ libkrunfw           missing /home/alice/lib.so", 1)
	r = ParseDoctorOutput(lib, "", 1, false)
	if !r.RuntimeFailure || r.KVMFailure || len(r.RuntimeComponents) != 1 || r.RuntimeComponents[0] != "libkrunfw" {
		t.Fatalf("libkrunfw failure misclassified: %+v", r)
	}
	garbage := ParseDoctorOutput("", "error: unexpected argument '--format' found\nUsage: msb doctor", 2, false)
	if garbage.HostReady || garbage.RuntimeOK || garbage.KVMAccessOK || garbage.TimedOut {
		t.Fatalf("garbage must not pass: %+v", garbage)
	}
}
