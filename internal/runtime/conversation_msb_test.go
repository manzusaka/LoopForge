package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/domain"
)

// R6-H-1 regression: a Microsandbox conversation profile must pass the
// ConversationProcessPool.start driver gate and actually reach sandbox
// creation, CLI resolution and the sandbox exec path — previously the gate
// rejected microsandbox with 「对话工作区只支持 Docker 或 native 沙箱」 before
// any factory call, making the entire msb conversation path dead code.
func TestConversationProcessPoolStartsMicrosandboxConversation(t *testing.T) {
	if err := exec.Command("python3", "-c", "import json,urllib.request").Run(); err != nil {
		t.Skip("python3 unavailable for the native approval hook gate")
	}
	log := installFakeMSB(t)
	t.Setenv("MSB_GUEST_CLI", "/opt/loopforge/conversation-cli/bin/codebuddy")
	usePassingReadinessLoop(t)
	root, workspace := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var factoryCalls atomic.Int32
	factory := func(envCtx context.Context, nativeRoot string) (Sandbox, func(), error) {
		factoryCalls.Add(1)
		if nativeRoot != root {
			t.Errorf("factory must receive the conversation root, got %s", nativeRoot)
		}
		profile, dockerfile := testMSBProfile()
		sb, err := createMicrosandbox(envCtx, "conversation-test", workspace, profile, SandboxRequirements{ConversationRoot: nativeRoot}, dockerfile)
		if err != nil {
			return nil, nil, err
		}
		if err := ConfigureConversationSandbox(envCtx, sb, nativeRoot); err != nil {
			return nil, nil, err
		}
		return sb, func() {}, nil
	}
	pool := &ConversationProcessPool{}
	spec := &domain.RunnerSandboxSpec{Profile: domain.SandboxProfile{ID: "msb-conv", Driver: domain.SandboxDriverMicrosandbox}}
	start, err := pool.Handle(ctx, root, workspace, spec, ConversationProcessRequest{
		Operation: "start",
		Command:   &ConversationCommand{Provider: "codebuddy", Argv: []string{"codebuddy"}},
	}, nil, factory)
	if err != nil {
		t.Fatalf("microsandbox conversation start must pass the driver gate: %v", err)
	}
	if start.ID == "" {
		t.Fatal("start must return a conversation process id")
	}
	if factoryCalls.Load() != 1 {
		t.Fatalf("factory must run exactly once, got %d", factoryCalls.Load())
	}
	joined := strings.Join(msbLogLines(t, log), "\n")
	if !strings.Contains(joined, "--mount-dir "+workspace+":/workspace") {
		t.Fatalf("the conversation VM must mount the run workspace: %s", joined)
	}
	// ensureMsbCLI probes the preinstalled CLI inside the VM before start
	// returns; the fake msb records that probe as an exec round.
	var probes int
	for _, line := range msbLogLines(t, log) {
		if strings.HasPrefix(line, "exec ") && strings.Contains(line, "command -v") {
			probes++
		}
	}
	if probes == 0 {
		t.Fatalf("start must resolve the conversation CLI inside the VM: %s", joined)
	}
	_ = os.Remove(filepath.Join(root, "probe-marker"))
}
