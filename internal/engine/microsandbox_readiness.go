package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"runtime"
	"strings"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/domain"
	"agentflow/internal/msbprobe"
	"agentflow/internal/repo"
)

const (
	MicrosandboxNodeKindPersonal       = "personal"
	MicrosandboxNodeKindShared         = "shared"
	MicrosandboxNodeKindPlatformPool   = "platform_pool"
	MicrosandboxNodeKindPlatformLocal  = "platform_local"
	MicrosandboxNodeKindPlatformWorker = "platform_worker"
)

type microsandboxProbeState struct {
	sched  *msbprobe.Scheduler
	bootID string
}

func microsandboxThresholdsFromConfig(c config.MicrosandboxConfig) domain.MicrosandboxThresholds {
	return domain.MicrosandboxThresholds{MinRunnerVersion: c.MinRunnerVersion, MinMsbVersion: c.MinMsbVersion}
}

func newMicrosandboxBootID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(b)
}

// StartMicrosandboxProbe starts this platform execution process's local
// scheduler once, using the shared internal/msbprobe implementation and the
// centralized AGENTFLOW_MICROSANDBOX_* configuration.
func (e *Engine) StartMicrosandboxProbe(ctx context.Context) {
	if e == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	e.mu.Lock()
	if e.msbProbe != nil {
		e.mu.Unlock()
		return
	}
	cfg := config.LoadMicrosandboxConfig()
	bootID := newMicrosandboxBootID()
	instanceID := e.instanceID
	sched := msbprobe.NewScheduler(msbprobe.Config{
		Interval: cfg.Interval, Timeout: cfg.Timeout,
		MinRunnerVersion: cfg.MinRunnerVersion, MinMsbVersion: cfg.MinMsbVersion,
		RunnerVersion: domain.RunnerVersionMicrosandbox,
		ProbeToken:    bootID, InstanceID: instanceID,
	})
	e.msbProbe = &microsandboxProbeState{sched: sched, bootID: bootID}
	e.mu.Unlock()
	go sched.Run(ctx)
}

func (e *Engine) microsandboxScheduler() *msbprobe.Scheduler {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.msbProbe == nil {
		return nil
	}
	return e.msbProbe.sched
}

func (e *Engine) currentMicrosandboxReport() *domain.RunnerMicrosandboxReport {
	sched := e.microsandboxScheduler()
	if sched == nil {
		return nil
	}
	return sched.Latest()
}

type microsandboxPlatformEntry struct {
	kind       string
	runnerID   string
	instanceID string
	obs        domain.MicrosandboxNodeObservation
}

func (e *Engine) platformMicrosandboxEntries(projectID string) []microsandboxPlatformEntry {
	if e == nil || e.repo == nil {
		return nil
	}
	projectID = strings.TrimSpace(projectID)
	e.mu.Lock()
	pool := e.cloudPool
	selfInstanceID := e.instanceID
	e.mu.Unlock()
	serves := pool.serves(projectID)
	var out []microsandboxPlatformEntry
	seenKeys := map[string]struct{}{}

	for _, r := range e.repo.Runners() {
		if strings.TrimSpace(pool.Label) == "" || !poolRunnerCapable(r, pool.Label) || !serves {
			continue
		}
		key := "pool:" + r.ID
		seenKeys[key] = struct{}{}
		out = append(out, microsandboxPlatformEntry{
			kind: MicrosandboxNodeKindPlatformPool, runnerID: r.ID,
			obs: domain.MicrosandboxNodeObservation{
				Key: key, OS: r.OS, Arch: r.Arch, RunnerVersion: r.RunnerVersion,
				Online: r.Status == domain.RunnerStatusOnline, ProbeToken: r.MicrosandboxProbeToken, Report: r.MicrosandboxReport,
			},
		})
	}

	localIncluded := e.executes() && !(pool.Required && serves)
	localKey := "local:" + selfInstanceID
	if localIncluded {
		seenKeys[localKey] = struct{}{}
		seenKeys["instance:"+selfInstanceID] = struct{}{}
		rep := e.currentMicrosandboxReport()
		osName, arch, rv := runtime.GOOS, runtime.GOARCH, domain.RunnerVersionMicrosandbox
		if rep != nil {
			if rep.OS != "" {
				osName = rep.OS
			}
			if rep.Arch != "" {
				arch = rep.Arch
			}
			if rep.RunnerVersion != "" {
				rv = rep.RunnerVersion
			}
		}
		out = append(out, microsandboxPlatformEntry{
			kind: MicrosandboxNodeKindPlatformLocal, instanceID: selfInstanceID,
			obs: domain.MicrosandboxNodeObservation{
				Key: localKey, OS: osName, Arch: arch, RunnerVersion: rv, Online: true, Report: rep,
			},
		})
	}

	if workers, err := e.repo.LiveEngineInstancesWithMicrosandbox(time.Now().UTC()); err == nil {
		for _, w := range workers {
			if w.InstanceID == selfInstanceID {
				// Self is represented by local memory cache (or excluded with local).
				continue
			}
			key := "worker:" + w.InstanceID
			if _, dup := seenKeys[key]; dup {
				continue
			}
			seenKeys[key] = struct{}{}
			osName, arch, rv := runtime.GOOS, runtime.GOARCH, domain.RunnerVersionMicrosandbox
			if w.MicrosandboxReport != nil {
				if w.MicrosandboxReport.OS != "" {
					osName = w.MicrosandboxReport.OS
				}
				if w.MicrosandboxReport.Arch != "" {
					arch = w.MicrosandboxReport.Arch
				}
				if w.MicrosandboxReport.RunnerVersion != "" {
					rv = w.MicrosandboxReport.RunnerVersion
				}
			}
			out = append(out, microsandboxPlatformEntry{
				kind: MicrosandboxNodeKindPlatformWorker, instanceID: w.InstanceID,
				obs: domain.MicrosandboxNodeObservation{
					Key: key, OS: osName, Arch: arch, RunnerVersion: rv, Online: true, Report: w.MicrosandboxReport,
				},
			})
		}
	}
	return out
}

// PlatformMicrosandboxNodes aggregates the current project-scope platform
// nodes into one Msb view (contribution 0 or 1, never cross-node spliced).
func (e *Engine) PlatformMicrosandboxNodes(projectID string) domain.MicrosandboxStatus {
	th := microsandboxThresholdsFromConfig(config.LoadMicrosandboxConfig())
	entries := e.platformMicrosandboxEntries(projectID)
	obs := make([]domain.MicrosandboxNodeObservation, 0, len(entries))
	for _, en := range entries {
		obs = append(obs, en.obs)
	}
	return domain.AggregatePlatformMicrosandbox(obs, th)
}

// MicrosandboxNodesForProject returns server-verified per-node Microsandbox
// results for FR-005 selection and FR-006 admission. Only online && Msb.Ready
// nodes are Microsandbox-usable candidates (load is intentionally ignored).
func (e *Engine) MicrosandboxNodesForProject(projectID string, userID int64) ([]domain.MicrosandboxNodeResult, error) {
	projectID = strings.TrimSpace(projectID)
	if e == nil || e.repo == nil || projectID == "" {
		return nil, repo.ErrRunnerProjectDenied
	}
	project, ok := e.repo.Project(projectID)
	if !ok {
		return nil, repo.ErrRunnerProjectDenied
	}
	if project.ArchivedAt != nil || !project.HasWritableMember(userID) {
		return nil, repo.ErrRunnerProjectDenied
	}
	th := microsandboxThresholdsFromConfig(config.LoadMicrosandboxConfig())
	var out []domain.MicrosandboxNodeResult
	seenRunner := map[string]struct{}{}
	for _, view := range e.repo.RunnersForUser(userID, projectID) {
		r := view.Runner
		if !view.CanUseInProject {
			continue
		}
		if _, dup := seenRunner[r.ID]; dup {
			continue
		}
		seenRunner[r.ID] = struct{}{}
		kind := MicrosandboxNodeKindShared
		if r.OwnerUserID == userID {
			kind = MicrosandboxNodeKindPersonal
		}
		st := domain.EvaluateRunnerMicrosandbox(r, th)
		out = append(out, domain.MicrosandboxNodeResult{
			RunnerID: r.ID, Kind: kind, Online: st.Online, Msb: st,
		})
	}
	for _, en := range e.platformMicrosandboxEntries(projectID) {
		st := domain.EvaluateNodeMicrosandbox(en.obs.OS, en.obs.Arch, en.obs.RunnerVersion, en.obs.Online, en.obs.Report, en.obs.ProbeToken, th)
		out = append(out, domain.MicrosandboxNodeResult{
			RunnerID: en.runnerID, InstanceID: en.instanceID, Kind: en.kind, Online: st.Online, Msb: st,
		})
	}
	return out, nil
}
