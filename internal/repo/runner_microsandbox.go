package repo

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"time"

	"agentflow/internal/domain"
	"gorm.io/gorm"
)

const runnerOfflineThreshold = 90 * time.Second

func newMicrosandboxProbeToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failure is unrecoverable; use time-based fallback entropy so
		// the column remains non-empty rather than disabling heartbeat.
		return hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))[:64]
	}
	return hex.EncodeToString(b)
}

// applyMicrosandboxHeartbeat computes token rotation and report persistence
// inside the caller's row-locked transaction. It never runs external commands.
func (r *RunnersRepo) applyMicrosandboxHeartbeat(tx *gorm.DB, row runnerRow, report domain.RunnerHeartbeat, now time.Time, updates map[string]any) (string, error) {
	currentToken := row.MicrosandboxProbeToken
	if currentToken == "" {
		currentToken = newMicrosandboxProbeToken()
		updates["microsandbox_probe_token"] = currentToken
	}

	var storedReport *domain.RunnerMicrosandboxReport
	if len(row.MicrosandboxReport) > 0 {
		var rep domain.RunnerMicrosandboxReport
		if err := json.Unmarshal(row.MicrosandboxReport, &rep); err == nil {
			storedReport = &rep
		}
	}

	instanceChanged := report.InstanceID != "" && storedReport != nil && storedReport.InstanceID != "" && report.InstanceID != storedReport.InstanceID
	offlineRecovery := row.Status != domain.RunnerStatusOnline || row.LastSeenAt == nil || row.LastSeenAt.Before(now.Add(-runnerOfflineThreshold))

	if instanceChanged || offlineRecovery {
		currentToken = newMicrosandboxProbeToken()
		updates["microsandbox_probe_token"] = currentToken
		// Advance the remembered instance ID on the historical report copy while
		// keeping its original probedAt and original report token. This preserves
		// history for display, keeps old success invalid via token mismatch, and
		// prevents rotating the token again on the very next heartbeat.
		if storedReport != nil && report.InstanceID != "" {
			copyRep := *storedReport
			copyRep.InstanceID = report.InstanceID
			if raw, err := json.Marshal(copyRep); err == nil {
				updates["microsandbox_report"] = string(raw)
				storedReport = &copyRep
			}
		}
	}

	incoming := report.Microsandbox
	if incoming == nil {
		return currentToken, nil
	}
	rep := domain.SanitizeMicrosandboxReport(*incoming)
	if report.InstanceID != "" {
		rep.InstanceID = report.InstanceID
	}
	if rep.ProbedAt.IsZero() || rep.ProbeToken == "" || rep.ProbeToken != currentToken {
		// Invalid or stale-token report: ignore only the report column, never fail heartbeat.
		return currentToken, nil
	}
	if storedReport != nil && storedReport.ProbeToken == currentToken {
		if rep.ProbedAt.Before(storedReport.ProbedAt) {
			return currentToken, nil
		}
		if rep.ProbedAt.Equal(storedReport.ProbedAt) {
			oldJSON, _ := json.Marshal(storedReport)
			newJSON, _ := json.Marshal(rep)
			if string(oldJSON) == string(newJSON) {
				// Identical cached probe: skip rewriting microsandbox_report column.
				return currentToken, nil
			}
		}
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		return currentToken, nil
	}
	updates["microsandbox_report"] = string(raw)
	return currentToken, nil
}
