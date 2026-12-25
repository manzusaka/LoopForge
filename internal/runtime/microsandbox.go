package runtime

import (
	"context"
	"os"
	"os/exec"
	goruntime "runtime"
	"sync"
	"time"
)

var microsandboxAvailabilityProbe = probeMicrosandboxAvailability

var microsandboxAvailability struct {
	sync.Mutex
	checked time.Time
	ok      bool
}

// MicrosandboxAvailable performs a short-lived, read-only local capability
// probe. Missing, failed, or unknown prerequisites are conservatively false.
func MicrosandboxAvailable() bool {
	microsandboxAvailability.Lock()
	defer microsandboxAvailability.Unlock()
	if time.Since(microsandboxAvailability.checked) < 30*time.Second {
		return microsandboxAvailability.ok
	}
	microsandboxAvailability.checked = time.Now()
	microsandboxAvailability.ok = microsandboxAvailabilityProbe()
	return microsandboxAvailability.ok
}

func probeMicrosandboxAvailability() bool {
	if goruntime.GOOS != "linux" || (goruntime.GOARCH != "amd64" && goruntime.GOARCH != "arm64") {
		return false
	}
	kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = kvm.Close()
	if _, err := exec.LookPath("msb"); err != nil || !DockerReady() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "msb", "--version").Run() == nil
}
