package domain

import "testing"

func TestSelectionSandboxDriver(t *testing.T) {
	cases := []struct {
		driver string
		want   bool
	}{
		{"docker", true},
		{"microsandbox", true},
		{"native", true},
		{"seatbelt", true},
		{"bwrap", true},
		{" microsandbox ", true},
		{" docker\n", true},
		{"local", false},
		{"local ", false},
		{"Docker", false},
		{"", false},
		{"   ", false},
		{"qemu", false},
	}
	for _, tc := range cases {
		if got := SelectionSandboxDriver(tc.driver); got != tc.want {
			t.Errorf("SelectionSandboxDriver(%q) = %v, want %v", tc.driver, got, tc.want)
		}
	}
	if ConversationSandboxDriver(SandboxDriverMicrosandbox) {
		t.Fatal("ConversationSandboxDriver must still reject microsandbox (FR-003 boundary)")
	}
}
