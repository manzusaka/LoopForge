package engine

import "agentflow/internal/runtime"

// Tests replace this narrow read-only probe; production always uses the
// platform's conservative local capability check.
var microsandboxPlatformAvailable = runtime.MicrosandboxAvailable
