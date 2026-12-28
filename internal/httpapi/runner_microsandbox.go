package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"

	"github.com/gin-gonic/gin"
)

// runnerMicrosandboxRefreshRPCTimeout bounds one manual-refresh RPC. Tests
// shrink it so a hung runner control channel can be simulated quickly.
var runnerMicrosandboxRefreshRPCTimeout = 20 * time.Second

// runnerCardView wraps a runner project view with the server-derived
// Microsandbox readiness fields the machine card renders. State derivation
// lives on domain.Runner so admission and display share one implementation.
type runnerCardView struct {
	repo.RunnerProjectView
	MicrosandboxState            string `json:"microsandboxState"`
	MicrosandboxProblems         int    `json:"microsandboxProblems"`
	MicrosandboxChecking         bool   `json:"microsandboxChecking"`
	CanRefreshMicrosandbox       bool   `json:"canRefreshMicrosandbox"`
	MinMicrosandboxRunnerVersion string `json:"minMicrosandboxRunnerVersion,omitempty"`
}

func runnerCardViews(list []repo.RunnerProjectView, canRefresh func(domain.Runner) bool) []runnerCardView {
	out := make([]runnerCardView, 0, len(list))
	for _, view := range list {
		state := view.Runner.MicrosandboxReadinessState(time.Now())
		out = append(out, runnerCardView{
			RunnerProjectView:            view,
			MicrosandboxState:            string(state),
			MicrosandboxProblems:         view.Runner.MicrosandboxReadiness.Problems(),
			MicrosandboxChecking:         view.Runner.MicrosandboxChecking,
			CanRefreshMicrosandbox:       canRefresh(view.Runner),
			MinMicrosandboxRunnerVersion: domain.RunnerVersionMicrosandbox,
		})
	}
	return out
}

// 路由: g.POST("/api/runners/:id/microsandbox/readiness/refresh", h.runnerMicrosandboxRefresh)
// runnerMicrosandboxRefresh triggers one read-only readiness round on a
// machine. It merges with an in-flight round on the runner, never installs
// anything and never restarts services; results are persisted like a
// heartbeat round.
func (h *runnersHandlers) runnerMicrosandboxRefresh(c *gin.Context) {
	user, ok := h.requestUser(c.Request, true)
	if !ok || user.ID <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录后刷新执行机器检测"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	projectID := strings.TrimSpace(c.Query("projectId"))
	if id == "platform" {
		if !h.isPlatformAdmin(c.Request) {
			c.JSON(http.StatusForbidden, gin.H{"error": "只有平台管理员可以刷新平台执行机器检测"})
			return
		}
		report, err := runtime.RunReadiness(c.Request.Context())
		if err != nil {
			respond(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"report": report, "state": string(runtime.MicrosandboxPlatformState())})
		return
	}
	runner, found := h.repo.Runner(id)
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "执行机器不存在"})
		return
	}
	if !runnerCanRefreshMicrosandbox(h, runner, user.ID, projectID, h.isPlatformAdmin(c.Request)) {
		c.JSON(http.StatusForbidden, gin.H{"error": "没有该执行机器的使用权限，无法刷新 Microsandbox 检测"})
		return
	}
	if !domain.RunnerVersionAtLeast(runner.RunnerVersion, domain.RunnerVersionMicrosandbox) {
		// Old daemons would answer the unknown operation with an error; do
		// not send the RPC at all.
		c.JSON(http.StatusConflict, gin.H{
			"code":  "runner_upgrade_required",
			"error": "该执行机器版本过低，升级 Runner 后才会进行就绪检测",
		})
		return
	}
	if runner.Status != domain.RunnerStatusOnline {
		c.JSON(http.StatusConflict, gin.H{
			"code":  "runner_offline",
			"error": "执行机器离线，无法刷新检测；请先在该机器上启动执行机器服务",
		})
		return
	}
	if err := h.repo.SaveMicrosandboxReadiness(id, nil, true); err != nil {
		if errors.Is(err, repo.ErrRunnerNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "执行机器不存在"})
		} else {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "标记检测状态失败"})
		}
		return
	}
	rpcCtx, cancel := context.WithTimeout(c.Request.Context(), runnerMicrosandboxRefreshRPCTimeout)
	defer cancel()
	response, err := h.runnerControls.requestWorkspace(rpcCtx, id, domain.RunnerWorkspaceRequest{
		Operation: domain.RunnerWorkspaceOperationReadiness,
	})
	if err != nil {
		if errors.Is(rpcCtx.Err(), context.DeadlineExceeded) {
			// The RPC timed out but the runner-side round may still be
			// running. Keep the checking marker set so the response, the
			// database and the card all agree: the next heartbeat settles it.
			if markErr := h.repo.SaveMicrosandboxReadiness(id, nil, true); errors.Is(markErr, repo.ErrRunnerNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "执行机器不存在"})
				return
			}
			current, _ := h.repo.Runner(id)
			c.JSON(http.StatusAccepted, gin.H{
				"checking": true, "state": string(domain.MicrosandboxStateChecking),
				"report": current.MicrosandboxReadiness,
			})
			return
		}
		// A client disconnect is not a detection timeout (R7-L-7): the caller
		// is gone, so release the checking marker instead of parking the
		// machine in "checking" until the next heartbeat.
		if rpcCtx.Err() != nil {
			_ = h.repo.SaveMicrosandboxReadiness(id, nil, false)
			return
		}
		if clearErr := h.repo.SaveMicrosandboxReadiness(id, nil, false); errors.Is(clearErr, repo.ErrRunnerNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "执行机器不存在"})
			return
		}
		c.JSON(http.StatusConflict, gin.H{
			"code":  "runner_control_unavailable",
			"error": "执行机器控制通道未连接，无法刷新检测",
		})
		return
	}
	if response.Error != "" {
		_ = h.repo.SaveMicrosandboxReadiness(id, nil, false)
		// The runner answered with its own status (concurrency 429, self-update
		// 409): pass it through instead of masking every refusal as 502.
		status := response.Status
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		c.JSON(status, gin.H{"code": response.Code, "error": response.Error})
		return
	}
	var report domain.MicrosandboxReadiness
	if err := json.Unmarshal(response.Payload, &report); err != nil {
		_ = h.repo.SaveMicrosandboxReadiness(id, nil, false)
		c.JSON(http.StatusBadGateway, gin.H{"error": "执行机器返回了无效的检测结果"})
		return
	}
	// Freshness is judged against the server clock (same as heartbeats), so
	// persist the server receive time instead of the runner's local CheckedAt.
	report.CheckedAt = time.Now().UTC()
	if err := h.repo.SaveMicrosandboxReadiness(id, &report, false); err != nil {
		respond(c, err)
		return
	}
	refreshed, _ := h.repo.Runner(id)
	c.JSON(http.StatusOK, gin.H{
		"report":               refreshed.MicrosandboxReadiness,
		"state":                string(refreshed.MicrosandboxReadinessState(time.Now())),
		"microsandboxProblems": refreshed.MicrosandboxReadiness.Problems(),
	})
}

// runnerCanRefreshMicrosandbox mirrors the machine-use semantics: owner,
// platform admin, or a project whose owner shared the machine.
func runnerCanRefreshMicrosandbox(h *runnersHandlers, runner domain.Runner, userID int64, projectID string, platformAdmin bool) bool {
	if platformAdmin {
		return true
	}
	if runner.OwnerUserID > 0 && runner.OwnerUserID == userID {
		return true
	}
	return projectID != "" && userID > 0 && h.repo.CanUseRunner(runner, projectID, userID)
}
