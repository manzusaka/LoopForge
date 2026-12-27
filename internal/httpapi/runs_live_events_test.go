package httpapi

import (
	"encoding/json"
	"testing"
	"time"

	"agentflow/internal/domain"
)

// R6-M-1: the live SSE frame must keep the admission events the REST RunView
// payload carries (queue reason, launch-failure banner, rebind banner); a
// frame without them previously serialized events:null and the frontend
// wiped the banners on the first live update.
func TestPublicLiveRunKeepsMicrosandboxAdmissionEvents(t *testing.T) {
	queued := domain.Run{
		ID: "queued-msb", Status: "queued",
		ExecutionContext: domain.TelemetryContext{ExecutionPool: domain.ExecutionPoolProjectAuto},
		Events: []domain.RunEvent{
			{ID: "e1", Type: domain.RunEventSandboxSelected, Message: "sandbox"},
			{ID: "e2", Type: domain.RunEventQueued, Message: "等待兼容机器容量（Microsandbox 就绪机器名额已满）", Timestamp: time.Now().UTC()},
		},
		WorkflowSnapshot: domain.WorkflowDefinition{CollaborationMode: "sop"},
	}
	view := publicLiveRun(queued)
	types := map[string]bool{}
	for _, event := range view.Events {
		types[event.Type] = true
	}
	if !types[domain.RunEventSandboxSelected] || !types[domain.RunEventQueued] {
		t.Fatalf("queued live frame lost admission events: %+v", view.Events)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Events []domain.RunEvent `json:"events"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Events) == 0 {
		t.Fatalf("live SSE frame serialized events as null: %s", raw)
	}

	resourceFailed := domain.Run{
		ID: "oom-msb", Status: "failed",
		ExecutionContext: domain.TelemetryContext{ExecutionPool: domain.ExecutionPoolProjectAuto, ExecutionMode: "runner"},
		Events: []domain.RunEvent{
			{ID: "f1", Type: domain.RunEventLaunchFailed, Code: domain.RunRecoverySandboxResourcesExhausted,
				Message: "执行机器：物理资源不足，已直接停止", Timestamp: time.Now().UTC()},
		},
		WorkflowSnapshot: domain.WorkflowDefinition{CollaborationMode: "sop"},
	}
	view = publicLiveRun(resourceFailed)
	found := false
	for _, event := range view.Events {
		if event.Type == domain.RunEventLaunchFailed && event.Code == domain.RunRecoverySandboxResourcesExhausted {
			found = true
		}
	}
	if !found {
		t.Fatalf("resource-exhaustion live frame lost the launch-failure banner event: %+v", view.Events)
	}

	unbound := domain.Run{
		ID: "rebound-msb", Status: "running",
		ExecutionContext: domain.TelemetryContext{ExecutionPool: domain.ExecutionPoolProjectAuto, ExecutionMode: "runner"},
		Events: []domain.RunEvent{
			{ID: "u1", Type: domain.RunEventExecutionUnbound, Message: "已更换执行机器", Timestamp: time.Now().UTC()},
		},
		WorkflowSnapshot: domain.WorkflowDefinition{CollaborationMode: "sop"},
	}
	view = publicLiveRun(unbound)
	found = false
	for _, event := range view.Events {
		if event.Type == domain.RunEventExecutionUnbound {
			found = true
		}
	}
	if !found {
		t.Fatalf("rebound live frame lost the unbound banner event: %+v", view.Events)
	}
}
