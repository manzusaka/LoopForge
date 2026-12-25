package domain

import (
	"reflect"
	"testing"
)

func TestValidateSandboxAssets(t *testing.T) {
	docker := func(d *SandboxDockerfile) SandboxProfile {
		return SandboxProfile{ID: "box", Driver: SandboxDriverDocker, Dockerfile: d}
	}
	microsandbox := func() SandboxProfile {
		return SandboxProfile{
			ID: "micro", Driver: SandboxDriverMicrosandbox, Toolchain: "go",
			Dockerfile:  &SandboxDockerfile{Content: "FROM golang", Files: map[string]string{"src/app.go": "package main"}},
			Environment: map[string]string{"GOFLAGS": "-mod=readonly"}, ReadOnlyRootFS: true,
			CPUMillicores: 2000, MemoryMiB: 4096, StorageMiB: 8192,
		}
	}
	for _, tc := range []struct {
		name    string
		profile SandboxProfile
		valid   bool
	}{
		{"docker", docker(&SandboxDockerfile{Content: "FROM debian", Files: map[string]string{"etc/a.conf": "x"}}), true},
		{"docker without dockerfile", docker(nil), false},
		{"docker blank dockerfile", docker(&SandboxDockerfile{Content: " "}), false},
		{"docker context escape", docker(&SandboxDockerfile{Content: "FROM debian", Files: map[string]string{"../escape": "x"}}), false},
		{"native", SandboxProfile{Driver: SandboxDriverNative, Environment: map[string]string{"PHP_VERSION": "8.3.0"}}, true},
		{"native with dockerfile", SandboxProfile{Driver: SandboxDriverNative, Dockerfile: &SandboxDockerfile{Content: "FROM x"}}, false},
		{"native bad variable", SandboxProfile{Driver: SandboxDriverNative, Environment: map[string]string{"BAD=NAME": "1"}}, false},
		{"native with limits", SandboxProfile{Driver: SandboxDriverNative, CPUMillicores: 1000}, false},
		{"docker with limits", SandboxProfile{Driver: SandboxDriverDocker, Dockerfile: &SandboxDockerfile{Content: "FROM debian"}, CPUMillicores: 1250, MemoryMiB: 768, StorageMiB: 16384}, true},
		{"docker CPU too low", SandboxProfile{Driver: SandboxDriverDocker, Dockerfile: &SandboxDockerfile{Content: "FROM debian"}, CPUMillicores: 9}, false},
		{"docker memory overflow", SandboxProfile{Driver: SandboxDriverDocker, Dockerfile: &SandboxDockerfile{Content: "FROM debian"}, MemoryMiB: DockerSandboxMaxMemoryMiB + 1}, false},
		{"docker storage negative", SandboxProfile{Driver: SandboxDriverDocker, Dockerfile: &SandboxDockerfile{Content: "FROM debian"}, StorageMiB: -1}, false},
		{"docker storage overflow", SandboxProfile{Driver: SandboxDriverDocker, Dockerfile: &SandboxDockerfile{Content: "FROM debian"}, StorageMiB: DockerSandboxMaxStorageMiB + 1}, false},
		{"microsandbox complete recipe", microsandbox(), true},
		{"microsandbox privileged", func() SandboxProfile { p := microsandbox(); p.Privileged = true; return p }(), false},
		{"microsandbox blank dockerfile", func() SandboxProfile { p := microsandbox(); p.Dockerfile.Content = " \n\t"; return p }(), false},
		{"microsandbox context escape", func() SandboxProfile {
			p := microsandbox()
			p.Dockerfile.Files = map[string]string{"../escape": "x"}
			return p
		}(), false},
		{"microsandbox backslash context", func() SandboxProfile {
			p := microsandbox()
			p.Dockerfile.Files = map[string]string{`..\escape`: "x"}
			return p
		}(), false},
		{"microsandbox negative storage", func() SandboxProfile { p := microsandbox(); p.StorageMiB = -1; return p }(), false},
		{"microsandbox bad environment", func() SandboxProfile {
			p := microsandbox()
			p.Environment = map[string]string{"BAD=NAME": "x"}
			return p
		}(), false},
		{"microsandbox zero limits", func() SandboxProfile {
			p := microsandbox()
			p.CPUMillicores = 0
			p.MemoryMiB = 0
			p.StorageMiB = 0
			return p
		}(), true},
		{"local", SandboxProfile{Driver: SandboxDriverLocal}, false},
		{"unknown driver", SandboxProfile{Driver: "vm"}, false},
	} {
		if err := ValidateSandboxAssets(tc.profile); (err == nil) != tc.valid {
			t.Errorf("%s: err = %v, want valid %v", tc.name, err, tc.valid)
		}
	}
}

func TestRunnerSandboxNamesTheRecipeAfterTheSandbox(t *testing.T) {
	spec := RunnerSandbox(SandboxProfile{ID: "go", Name: "Go", ProjectID: "p", Driver: SandboxDriverDocker, Dockerfile: &SandboxDockerfile{Content: "FROM golang", Files: map[string]string{"a": "b"}}})
	if spec.Dockerfile == nil || spec.Dockerfile.ID != "go" || spec.Dockerfile.Name != "Go" || spec.Dockerfile.Content != "FROM golang" || spec.Dockerfile.Files["a"] != "b" || spec.Profile.DockerfileID != "go" {
		t.Fatalf("docker spec = %+v", spec)
	}
	if spec.Profile.Dockerfile != nil {
		t.Fatalf("the spec profile must not carry the embedded recipe: %+v", spec.Profile)
	}
	if spec := RunnerSandbox(SandboxProfile{ID: "bare", Driver: SandboxDriverNative, Environment: map[string]string{"A": "1"}}); spec.Dockerfile != nil || spec.Profile.Environment["A"] != "1" {
		t.Fatalf("a native sandbox = %+v", spec)
	}
}

func TestMicrosandboxSandboxCapabilities(t *testing.T) {
	profile := SandboxProfile{Driver: SandboxDriverMicrosandbox}
	if !profile.SupportsDependencyCache() {
		t.Fatal("Microsandbox should support the Docker-compatible dependency cache")
	}
	if profile.SupportsIsolatedCommandGate() {
		t.Fatal("Microsandbox must not claim the Docker-only isolated command gate")
	}
	profile.ReadOnlyRootFS = true
	if profile.SupportsDependencyCache() {
		t.Fatal("a read-only root filesystem must disable dependency caching")
	}
}

func TestRunnerSandboxDeepCopiesNestedConfiguration(t *testing.T) {
	profile := SandboxProfile{
		ID: "micro", Driver: SandboxDriverMicrosandbox,
		Environment: map[string]string{"TOKEN": "version-1", "KEEP": "yes"},
		Dockerfile: &SandboxDockerfile{Content: "FROM golang", Files: map[string]string{
			"keep.txt": "version-1", "remove.txt": "present",
		}},
	}
	first := RunnerSandbox(profile)
	second := RunnerSandbox(profile)

	profile.Environment["TOKEN"] = "version-2"
	profile.Environment["NEW"] = "source-only"
	delete(profile.Environment, "KEEP")
	profile.Dockerfile.Files["keep.txt"] = "version-2"
	profile.Dockerfile.Files["new.txt"] = "source-only"
	delete(profile.Dockerfile.Files, "remove.txt")

	wantEnvironment := map[string]string{"TOKEN": "version-1", "KEEP": "yes"}
	wantFiles := map[string]string{"keep.txt": "version-1", "remove.txt": "present"}
	if !reflect.DeepEqual(first.Profile.Environment, wantEnvironment) || !reflect.DeepEqual(first.Dockerfile.Files, wantFiles) {
		t.Fatalf("source mutation polluted snapshot: %+v", first)
	}
	first.Profile.Environment["TOKEN"] = "snapshot-1-only"
	first.Dockerfile.Files["keep.txt"] = "snapshot-1-only"
	if !reflect.DeepEqual(second.Profile.Environment, wantEnvironment) || !reflect.DeepEqual(second.Dockerfile.Files, wantFiles) {
		t.Fatalf("snapshots share nested maps: %+v", second)
	}
}

func TestRunnerSandboxLeavesCatalogDescriptionBehind(t *testing.T) {
	profile := SandboxProfile{ID: "go", Name: "Go", Description: "团队 Go 构建环境", Driver: SandboxDriverNative}
	spec := RunnerSandbox(profile)
	if spec.Profile.Description != "" {
		t.Fatalf("the runner spec must not carry catalog copy: %+v", spec.Profile)
	}
	if profile.Description != "团队 Go 构建环境" {
		t.Fatalf("RunnerSandbox must not mutate the stored profile: %+v", profile)
	}
	plain := RunnerSandbox(SandboxProfile{ID: "go", Name: "Go", Driver: SandboxDriverNative})
	if !reflect.DeepEqual(spec, plain) {
		t.Fatalf("editing a description changed the execution spec:\n%+v\n%+v", spec, plain)
	}
}

func TestValidateMCPPathEntries(t *testing.T) {
	valid := MCPServerDefinition{ID: "custom", Name: "Custom", Transport: "stdio", Command: "zg", PathEntries: []string{"tools/bin"}}
	if err := ValidateMCPServer(valid); err != nil {
		t.Fatal(err)
	}
	valid.PathEntries = []string{"../escape"}
	if err := ValidateMCPServer(valid); err == nil {
		t.Fatal("path traversal in MCP pathEntries should be rejected")
	}
	valid.PathEntries = []string{"/usr/local/bin"}
	if err := ValidateMCPServer(valid); err == nil {
		t.Fatal("absolute MCP pathEntries should be rejected")
	}
}
