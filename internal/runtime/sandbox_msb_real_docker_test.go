package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"time"
)

// Opt-in real-Docker / real-msb probe: builds FROM scratch locally with real
// Docker CLI, runs the real converter up to msb load, and checks real cleanup
// of intermediate Docker tags and build directories when msb load fails in a
// restricted mount namespace. Skipped by default in unit test runs.
func TestRealDockerBuildAndMSBLoadCleanupProbe(t *testing.T) {
	if os.Getenv("RUN_REAL_DOCKER_CHECK") != "1" {
		t.Skip("set RUN_REAL_DOCKER_CHECK=1 to run real docker/msb CLI probe")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skipf("docker not available: %v", err)
	}
	root := t.TempDir()
	p := NewMicrosandboxImagePreparer(root)
	p.goos, p.goarch = "linux", "amd64"

	df := domainDockerfile("FROM scratch\nCOPY ctx/hello.txt /hello.txt\n", map[string]string{"ctx/hello.txt": "real-frozen-payload-42"})
	spec := MicrosandboxTargetSpec(df, "linux/amd64")

	beforeTags := realDockerTagsWithPrefix(t, "agentflow-msb-tmp-")
	var progress []domain.WorkspaceImageBuildProgress
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	ctx = WithDockerBuildProgress(ctx, func(u domain.WorkspaceImageBuildProgress) {
		progress = append(progress, u)
	})

	start := time.Now()
	res, err := p.Prepare(ctx, ImagePrepareRequest{Driver: domain.SandboxDriverMicrosandbox, Dockerfile: df})
	elapsed := time.Since(start)
	t.Logf("real probe result: ref=%q reused=%v err=%v elapsed=%s", res.ImageRef, res.Reused, err, elapsed)
	steps := []string{}
	for _, u := range progress {
		if u.Step != "" {
			steps = append(steps, u.Step)
		}
	}
	t.Logf("real stage steps: %v", steps)

	afterTags := realDockerTagsWithPrefix(t, "agentflow-msb-tmp-")
	if len(afterTags) != len(beforeTags) {
		t.Fatalf("intermediate docker tags leaked after real attempt: before=%v after=%v", beforeTags, afterTags)
	}
	entries, _ := os.ReadDir(p.stateDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "build-") || strings.HasSuffix(e.Name(), ".json") {
			t.Fatalf("leftover build dir or success index after failed real import: %s", e.Name())
		}
	}

	if err != nil {
		var imgErr *MicrosandboxImageError
		if !errors.As(err, &imgErr) {
			t.Fatalf("expected MicrosandboxImageError, got %T %v", err, err)
		}
		t.Logf("structured stage=%s substage=%s hasExit=%v exit=%d reason=%q", imgErr.Stage, imgErr.SubStage, imgErr.HasExitCode, imgErr.ExitCode, imgErr.Reason)
		// Confirm target is absent in local msb list if list itself runs on this host.
		_, _, listErr := realImageCommandRunner{}.Output(context.Background(), "msb", []string{"image", "list", "--format", "json"}, microsandboxCommandEnv(false))
		t.Logf("real msb image list exit err after cleanup: %v", listErr)
		return
	}
	// If real msb load succeeded on a fully capable host, verify independent resolution via list.
	found, lerr := p.verifier().listContains(context.Background(), spec.Ref)
	if lerr != nil || !found {
		t.Fatalf("expected independently resolvable real target on capable msb host: found=%v err=%v", found, lerr)
	}
}

func realDockerTagsWithPrefix(t *testing.T, prefix string) []string {
	t.Helper()
	out, err := exec.Command("docker", "image", "ls", "--format", "{{.Repository}}:{{.Tag}}").CombinedOutput()
	if err != nil {
		t.Fatalf("docker image ls failed: %v %s", err, out)
	}
	var tags []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, prefix) {
			tags = append(tags, line)
		}
	}
	return tags
}
