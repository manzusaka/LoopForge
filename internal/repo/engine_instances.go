package repo

import (
	"encoding/json"
	"strings"
	"time"

	"gorm.io/gorm/clause"

	"agentflow/internal/domain"
)

// EngineInstance is a live api/worker process that can receive run-control
// interrupts. The row expires if heartbeats stop, same idea as a run lease.
type EngineInstance struct {
	InstanceID         string
	Role               string
	ControlURL         string
	WorkspaceHost      string
	MicrosandboxReport *domain.RunnerMicrosandboxReport
}

// EngineInstancesRepo stores advertised worker interrupt URLs.
type EngineInstancesRepo struct {
	*deps
}

func (r *EngineInstancesRepo) HeartbeatEngineInstance(inst EngineInstance, ttl time.Duration) error {
	id := strings.TrimSpace(inst.InstanceID)
	if id == "" || ttl <= 0 {
		return ErrRunLeaseLost
	}
	now := time.Now().UTC()
	row := engineInstanceRow{
		InstanceID:    id,
		Role:          strings.TrimSpace(inst.Role),
		ControlURL:    strings.TrimRight(strings.TrimSpace(inst.ControlURL), "/"),
		WorkspaceHost: strings.TrimSpace(inst.WorkspaceHost),
		HeartbeatAt:   now,
		LeaseUntil:    now.Add(ttl),
	}
	assignCols := []string{"role", "control_url", "workspace_host", "heartbeat_at", "lease_until"}
	if inst.MicrosandboxReport == nil {
		// nil report (e.g. process restart first beat) clears old success record.
		row.MicrosandboxReport = nil
		assignCols = append(assignCols, "microsandbox_report")
	} else if raw, err := json.Marshal(inst.MicrosandboxReport); err == nil {
		row.MicrosandboxReport = raw
		assignCols = append(assignCols, "microsandbox_report")
	}
	return r.DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "instance_id"}},
		DoUpdates: clause.AssignmentColumns(assignCols),
	}).Create(&row).Error
}

// LiveEngineInstancesWithMicrosandbox returns unexpired worker/all instances
// together with their latest persisted Microsandbox report (if any).
func (r *EngineInstancesRepo) LiveEngineInstancesWithMicrosandbox(now time.Time) ([]EngineInstance, error) {
	var rows []engineInstanceRow
	err := r.DB.Where("lease_until > ? AND role IN ?", now.UTC(), []string{"worker", "all"}).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]EngineInstance, 0, len(rows))
	for _, row := range rows {
		inst := EngineInstance{
			InstanceID: row.InstanceID, Role: row.Role, ControlURL: row.ControlURL, WorkspaceHost: row.WorkspaceHost,
		}
		if len(row.MicrosandboxReport) > 0 {
			var rep domain.RunnerMicrosandboxReport
			if json.Unmarshal(row.MicrosandboxReport, &rep) == nil {
				inst.MicrosandboxReport = &rep
			}
		}
		out = append(out, inst)
	}
	return out, nil
}

func (r *EngineInstancesRepo) DeleteEngineInstance(instanceID string) error {
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return nil
	}
	return r.DB.Where("instance_id = ?", id).Delete(&engineInstanceRow{}).Error
}

// WorkspaceHostAlive reports whether a live worker still advertises host, i.e.
// whether a workspace bound there may still be served by its owner.
func (r *EngineInstancesRepo) WorkspaceHostAlive(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	var count int64
	err := r.DB.Model(&engineInstanceRow{}).
		Where("workspace_host = ? AND lease_until > ? AND role IN ?", host, time.Now().UTC(), []string{"worker", "all"}).
		Count(&count).Error
	if err != nil {
		// Unknown liveness keeps the bind: rebuilding a workspace that is
		// still alive elsewhere would drop its uncommitted work.
		return true
	}
	return count > 0
}

func (r *EngineInstancesRepo) EngineInstanceControlURL(instanceID string) string {
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return ""
	}
	var row engineInstanceRow
	err := r.DB.Where("instance_id = ? AND control_url <> '' AND lease_until > ?", id, time.Now().UTC()).Take(&row).Error
	if err != nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(row.ControlURL), "/")
}

// HasLiveWorker reports whether at least one worker (or combined) process has
// a non-expired heartbeat in engine_instances.
func (r *EngineInstancesRepo) HasLiveWorker() bool {
	var count int64
	err := r.DB.Model(&engineInstanceRow{}).
		Where("lease_until > ? AND role IN ?", time.Now().UTC(), []string{"worker", "all"}).
		Count(&count).Error
	return err == nil && count > 0
}

func (r *EngineInstancesRepo) LiveWorkerControlURLs() []string {
	var rows []engineInstanceRow
	if err := r.DB.Where("control_url <> '' AND lease_until > ? AND role IN ?", time.Now().UTC(), []string{"worker", "all"}).Find(&rows).Error; err != nil {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		u := strings.TrimRight(strings.TrimSpace(row.ControlURL), "/")
		if u == "" {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func (r *EngineInstancesRepo) WorkspaceHostControlURL(host string) string {
	var row engineInstanceRow
	if r.DB.Where("workspace_host = ? AND control_url <> '' AND lease_until > ? AND role IN ?", host, time.Now().UTC(), []string{"worker", "all"}).Order("heartbeat_at DESC").Take(&row).Error != nil {
		return ""
	}
	return strings.TrimRight(row.ControlURL, "/")
}
