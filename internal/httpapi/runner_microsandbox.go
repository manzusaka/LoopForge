package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"agentflow/internal/config"
	"agentflow/internal/domain"
	"agentflow/internal/repo"
)

func newMicrosandboxProbeToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return randomID() + randomID()
	}
	return hex.EncodeToString(b)
}

func loadMicrosandboxSettings() config.MicrosandboxConfig {
	return config.LoadMicrosandboxConfig()
}

func microsandboxProbePayload(token string) domain.RunnerMicrosandboxProbeConfig {
	c := loadMicrosandboxSettings()
	return domain.RunnerMicrosandboxProbeConfig{
		IntervalSeconds:  int(c.Interval / time.Second),
		TimeoutSeconds:   int(c.Timeout / time.Second),
		MinRunnerVersion: c.MinRunnerVersion,
		MinMsbVersion:    c.MinMsbVersion,
		ProbeToken:       token,
	}
}

func currentMicrosandboxThresholds() domain.MicrosandboxThresholds {
	c := loadMicrosandboxSettings()
	return domain.MicrosandboxThresholds{MinRunnerVersion: c.MinRunnerVersion, MinMsbVersion: c.MinMsbVersion}
}

func (h *runnersHandlers) aggregatePlatformMicrosandbox(projectID string) domain.MicrosandboxStatus {
	if h.engine != nil {
		return h.engine.PlatformMicrosandboxNodes(projectID)
	}
	return domain.AggregatePlatformMicrosandbox(nil, currentMicrosandboxThresholds())
}

type microsandboxAutoAssignView struct {
	Enabled              bool `json:"enabled"`
	ReadyCount           int  `json:"readyCount"`
	PersonalSharedCount  int  `json:"personalSharedCount"`
	PlatformContribution int  `json:"platformContribution"`
}

func (h *runnersHandlers) microsandboxAutoAssignSummary(userID int64, projectID string, defaults repo.RunnerDefaults, platform domain.MicrosandboxStatus, cfg config.MicrosandboxConfig) microsandboxAutoAssignView {
	th := domain.MicrosandboxThresholds{MinRunnerVersion: cfg.MinRunnerVersion, MinMsbVersion: cfg.MinMsbVersion}
	personalShared := 0
	if projectID != "" {
		seen := map[string]struct{}{}
		for _, view := range h.repo.RunnersForUser(userID, projectID) {
			r := view.Runner
			if _, dup := seen[r.ID]; dup {
				continue
			}
			seen[r.ID] = struct{}{}
			if !view.CanUseInProject || r.Status != domain.RunnerStatusOnline {
				continue
			}
			st := domain.EvaluateRunnerMicrosandbox(r, th)
			if st.Ready {
				personalShared++
			}
		}
	}
	contribution := platform.Contribution
	if contribution < 0 {
		contribution = 0
	} else if contribution > 1 {
		contribution = 1
	}
	enabled := projectID != "" && defaults.ProjectRunnerMode == domain.RunnerSelectionModeAuto
	readyCount := 0
	if enabled {
		readyCount = personalShared + contribution
	}
	return microsandboxAutoAssignView{
		Enabled: enabled, ReadyCount: readyCount,
		PersonalSharedCount: personalShared, PlatformContribution: contribution,
	}
}
