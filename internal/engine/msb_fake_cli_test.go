package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

type fakeCLICounts struct {
	build           int
	load            int
	dockerRMTmp     int
	sandboxOpen     int
	tmpTagRemaining int
}

// setupFakeDockerAndMSBCLI installs stateful python-backed `docker` and `msb`
// scripts into a fresh PATH entry, sharing a flock-protected JSON state file.
// No real daemon, registry or msb runtime is touched.
func setupFakeDockerAndMSBCLI(t *testing.T, defaultPlatform string) string {
	t.Helper()
	stateDir := t.TempDir()
	binDir := filepath.Join(stateDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	common := fmt.Sprintf(`
import json, os, sys, fcntl

STATE_DIR = %q
STATE_FILE = os.path.join(STATE_DIR, "cli_state.json")
LOG_FILE = os.path.join(STATE_DIR, "calls.jsonl")

def locked(fn):
    f = open(os.path.join(STATE_DIR, "state.lock"), "a+")
    try:
        fcntl.flock(f.fileno(), fcntl.LOCK_EX)
        state = {"docker_tags": {}, "msb": {}, "build_count": 0, "load_count": 0}
        if os.path.exists(STATE_FILE):
            with open(STATE_FILE) as rf:
                state = json.load(rf)
        out = fn(state)
        tmp = STATE_FILE + ".tmp." + str(os.getpid())
        with open(tmp, "w") as wf:
            json.dump(state, wf)
        os.replace(tmp, STATE_FILE)
        return out
    finally:
        fcntl.flock(f.fileno(), fcntl.LOCK_UN)
        f.close()

def log_call(kind, args):
    with open(LOG_FILE, "a") as lf:
        lf.write(json.dumps({"kind": kind, "args": args}) + "\n")
`, stateDir)

	dockerPy := `#!/usr/bin/env python3
` + common + `
args = sys.argv[1:]
log_call("docker", args)

def run(args):
    if not args:
        return 0
    if args[0] == "build":
        tag = args[args.index("-t") + 1]
        platform = args[args.index("--platform") + 1] if "--platform" in args else "linux/amd64"
        ctx = args[-1]
        files = {}
        for root, _, names in os.walk(ctx):
            for n in names:
                p = os.path.join(root, n)
                rel = os.path.relpath(p, ctx)
                with open(p) as rf:
                    files[rel] = rf.read()
        def mut(st):
            st["build_count"] += 1
            st["docker_tags"][tag] = platform
            st["last_build_files"] = files
            st["last_platform"] = platform
        locked(mut)
        if os.path.exists(os.path.join(STATE_DIR, "FAIL_BUILD")):
            sys.stderr.write("build failed token=should-be-redacted\n")
            return 42
        return 0
    if args[:2] == ["image", "inspect"]:
        target = args[-1]
        fmt_arg = args[args.index("--format") + 1] if "--format" in args else ""
        def q(st):
            if target not in st["docker_tags"]:
                return None
            return st["docker_tags"][target]
        plat = locked(q)
        if plat is None:
            sys.stderr.write("Error: No such image: " + target + "\n")
            return 1
        if fmt_arg == "{{.Os}}/{{.Architecture}}":
            print(plat)
        else:
            print("sha256:" + "ab" * 20)
        return 0
    if args and args[0] == "save":
        tar = args[args.index("-o") + 1]
        with open(tar, "wb") as wf:
            wf.write(b"fake-tar-bytes")
        return 0
    if args[:2] == ["image", "rm"]:
        tag = args[-1]
        def rm(st):
            existed = tag in st["docker_tags"]
            st["docker_tags"].pop(tag, None)
            return existed
        if not locked(rm):
            sys.stderr.write("Error: No such image: " + tag + "\n")
            return 1
        return 0
    if args and args[0] == "run":
        return 0
    return 0

sys.exit(run(args))
`
	msbPy := `#!/usr/bin/env python3
` + common + `
args = sys.argv[1:]
log_call("msb", args)

def run(args):
    if args[:3] == ["image", "list", "--format"]:
        def l(st):
            return sorted(st["msb"].keys())
        print(json.dumps(locked(l)))
        return 0
    if len(args) >= 2 and args[0] == "image" and args[1] == "inspect":
        ref = args[2]
        if ":" not in ref.split("/")[-1]:
            ref += ":latest"
        def q(st):
            return st["msb"].get(ref)
        plat = locked(q)
        if plat is None:
            sys.stderr.write("not found\n")
            return 1
        arch = plat.split("/")[-1]
        print(json.dumps({"architecture": arch, "os": "linux"}))
        return 0
    if args and args[0] == "load":
        ref = args[args.index("-t") + 1]
        if ":" not in ref.split("/")[-1]:
            ref += ":latest"
        tar = args[args.index("-i") + 1]
        if not os.path.exists(tar):
            sys.stderr.write("missing input\n")
            return 2
        def ins(st):
            st["load_count"] += 1
            st["msb"][ref] = st.get("last_platform", "` + defaultPlatform + `")
        locked(ins)
        if os.path.exists(os.path.join(STATE_DIR, "FAIL_LOAD")):
            sys.stderr.write("msb load boom password=leakme\n")
            return 3
        return 0
    if args[:2] == ["image", "remove"]:
        ref = args[-1]
        if ":" not in ref.split("/")[-1]:
            ref += ":latest"
        def rm(st):
            st["msb"].pop(ref, None)
        locked(rm)
        return 0
    return 0

sys.exit(run(args))
`
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte(dockerPy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "msb"), []byte(msbPy), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return stateDir
}

func readFakeCLICounts(t *testing.T, stateDir string) fakeCLICounts {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, "calls.jsonl"))
	if err != nil {
		return fakeCLICounts{}
	}
	stRaw, _ := os.ReadFile(filepath.Join(stateDir, "cli_state.json"))
	var st struct {
		DockerTags map[string]string `json:"docker_tags"`
		MSB        map[string]string `json:"msb"`
	}
	_ = json.Unmarshal(stRaw, &st)
	out := fakeCLICounts{}
	for _, line := range splitLines(string(raw)) {
		if line == "" {
			continue
		}
		var c struct {
			Kind string   `json:"kind"`
			Args []string `json:"args"`
		}
		if json.Unmarshal([]byte(line), &c) != nil {
			continue
		}
		if c.Kind == "docker" && len(c.Args) > 0 && c.Args[0] == "build" {
			out.build++
		}
		if c.Kind == "msb" && len(c.Args) > 0 && c.Args[0] == "load" {
			out.load++
		}
		if c.Kind == "docker" && len(c.Args) >= 3 && c.Args[0] == "image" && c.Args[1] == "rm" && len(c.Args[2]) > 0 && stringsHasPrefix(c.Args[2], "agentflow-msb-tmp-") {
			out.dockerRMTmp++
		}
		if c.Kind == "docker" && len(c.Args) > 0 && c.Args[0] == "run" {
			out.sandboxOpen++
		}
	}
	for tag := range st.DockerTags {
		if stringsHasPrefix(tag, "agentflow-msb-tmp-") {
			out.tmpTagRemaining++
		}
	}
	return out
}

func splitLines(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == '\n' {
			out = append(out, cur)
			cur = ""
		} else {
			cur += string(r)
		}
	}
	return append(out, cur)
}

func stringsHasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }
