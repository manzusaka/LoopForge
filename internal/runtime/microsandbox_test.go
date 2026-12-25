package runtime

import (
	"testing"
	"time"
)

func TestMicrosandboxAvailableUsesConservativeCachedProbe(t *testing.T) {
	oldProbe := microsandboxAvailabilityProbe
	t.Cleanup(func() {
		microsandboxAvailability.Lock()
		microsandboxAvailabilityProbe = oldProbe
		microsandboxAvailability.checked = time.Time{}
		microsandboxAvailability.ok = false
		microsandboxAvailability.Unlock()
	})
	reset := func() {
		microsandboxAvailability.Lock()
		microsandboxAvailability.checked = time.Time{}
		microsandboxAvailability.ok = false
		microsandboxAvailability.Unlock()
	}

	calls := 0
	microsandboxAvailabilityProbe = func() bool { calls++; return true }
	reset()
	if !MicrosandboxAvailable() || !MicrosandboxAvailable() || calls != 1 {
		t.Fatalf("successful probe was not cached: calls=%d", calls)
	}
	microsandboxAvailabilityProbe = func() bool { calls++; return false }
	if !MicrosandboxAvailable() {
		t.Fatal("cache should retain the recent successful probe")
	}
	reset()
	if MicrosandboxAvailable() {
		t.Fatal("failed probe must report unavailable")
	}
	reset()
	if MicrosandboxAvailable() {
		t.Fatal("unknown or exceptional probe outcomes must remain unavailable")
	}
}
