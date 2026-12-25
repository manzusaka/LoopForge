package domain

import "testing"

func TestValidAssistantWorkspaceDriver(t *testing.T) {
	for _, driver := range []string{"", SandboxDriverDocker, SandboxDriverNative, SandboxDriverMicrosandbox} {
		if !ValidAssistantWorkspaceDriver(driver) {
			t.Errorf("driver %q should be accepted", driver)
		}
	}
	for _, driver := range []string{"local", "seatbelt", "bwrap", "kvm", " docker "} {
		if ValidAssistantWorkspaceDriver(driver) {
			t.Errorf("driver %q should be rejected", driver)
		}
	}
}
