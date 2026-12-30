package httpapi

import (
	"net/http"
	"strings"

	"agentflow/internal/apperr"
	"agentflow/internal/domain"
	"agentflow/internal/locale"
	"agentflow/internal/repo"

	"github.com/gin-gonic/gin"
)

const (
	sandboxReferenceUnavailableCode      = "sandbox-reference-unavailable"
	sandboxShareConfirmationRequiredCode = "sandbox-share-confirmation-required"
	sandboxShareForbiddenCode            = "sandbox-share-forbidden"
)

func sandboxShareForbiddenError(c *gin.Context) *apperr.Error {
	lang := locale.Request(c.Request)
	return apperr.New(apperr.Forbidden, lang.Text(
		"你没有该沙箱的共享权限，请联系沙箱维护者或选择其他已共享沙箱。",
		"You do not have permission to share this sandbox. Ask the sandbox maintainer or choose an already shared sandbox.",
	)).With("code", sandboxShareForbiddenCode)
}

// canShareSandboxProfile is a side-effect-free predicate mirroring the sandbox
// asset write permission rules: project sandboxes require project write
// permission, platform/reserved sandboxes require platform admin. It is a deps
// method so transaction rechecks can run the exact same check on tx-bound repos.
func (d deps) canShareSandboxProfile(c *gin.Context, profile domain.SandboxProfile) bool {
	if !authRequired() {
		return true
	}
	global := strings.TrimSpace(profile.ProjectID) == "" || strings.EqualFold(strings.TrimSpace(profile.ID), repo.DefaultSandboxProfileID)
	if global {
		if d.isPlatformAdmin(c.Request) {
			return true
		}
		_, ok := d.requestUser(c.Request, true)
		return !ok
	}
	user, ok := d.requestUser(c.Request, true)
	if !ok || d.isPlatformAdmin(c.Request) {
		return true
	}
	return d.projectWriterAllowed(c, profile.ProjectID, user.ID)
}

// validateWorkflowSandboxBinding checks the final sandbox reference of a
// non-generic LOOP before any database write and normalizes/defaults none of it.
// Returns sharePrivateSandbox=true only when the caller explicitly confirmed
// sharing a private sandbox and holds share permission (rechecked in the tx).
func (h *catalogHandlers) validateWorkflowSandboxBinding(c *gin.Context, v domain.WorkflowDefinition, previousProjectID string, confirmShare bool) (sharePrivateSandbox bool, ok bool) {
	lang := locale.Request(c.Request)
	projectID := domain.KeepCatalogProjectID(v.ProjectID, previousProjectID)
	if v.AutoSelectSandbox {
		return false, true
	}
	id := strings.TrimSpace(v.SandboxProfileID)
	if id == "" {
		c.JSON(http.StatusBadRequest, map[string]string{"error": "workflow sandboxProfileId is required", "code": sandboxReferenceUnavailableCode})
		return false, false
	}
	profile, exists := h.repo.Sandbox(id)
	if !exists {
		c.JSON(http.StatusBadRequest, map[string]string{"error": "sandbox profile not found", "code": sandboxReferenceUnavailableCode})
		return false, false
	}
	if !domain.CatalogVisible(profile.ProjectID, profile.Shared, projectID) {
		c.JSON(http.StatusBadRequest, map[string]string{"error": "沙箱不属于当前项目且尚未共享", "code": sandboxReferenceUnavailableCode})
		return false, false
	}
	if !domain.SelectionSandboxDriver(profile.Driver) {
		c.JSON(http.StatusBadRequest, map[string]string{
			"error": lang.Text("所选运行沙箱类型不可用，请重新选择", "The selected sandbox driver is not supported. Choose another sandbox."),
			"code":  sandboxReferenceUnavailableCode,
		})
		return false, false
	}
	if v.Shared && !profile.Shared {
		if !confirmShare {
			c.JSON(http.StatusBadRequest, map[string]string{
				"error": lang.Text("共享 LOOP 绑定的沙箱尚未共享，请确认共享沙箱后再保存", "The sandbox bound to this shared LOOP is private. Confirm sharing the sandbox before saving."),
				"code":  sandboxShareConfirmationRequiredCode,
			})
			return false, false
		}
		if !h.canShareSandboxProfile(c, profile) {
			respond(c, sandboxShareForbiddenError(c))
			return false, false
		}
		return true, true
	}
	return false, true
}

// validateRepositoryPreferredSandbox validates the final preferred sandbox ID
// on every repository save (including when the field was omitted in the body).
func (h *catalogHandlers) validateRepositoryPreferredSandbox(c *gin.Context, projectID, sandboxID string) bool {
	lang := locale.Request(c.Request)
	id := strings.TrimSpace(sandboxID)
	if id == "" {
		return true
	}
	fail := func(msg string) bool {
		c.JSON(http.StatusBadRequest, map[string]string{"error": msg, "code": sandboxReferenceUnavailableCode})
		return false
	}
	profile, exists := h.repo.Sandbox(id)
	if !exists {
		return fail(lang.Text("首选沙箱不存在，请重新选择或改为跟随 LOOP 的设置", "The preferred sandbox does not exist. Choose another sandbox or follow the LOOP setting."))
	}
	if !domain.CatalogVisible(profile.ProjectID, profile.Shared, projectID) {
		return fail(lang.Text("首选沙箱不属于当前项目且尚未共享", "The preferred sandbox is not in this project and is not shared yet."))
	}
	if profile.Privileged {
		return fail(lang.Text("首选沙箱不能是特权沙箱，请重新选择", "The preferred sandbox cannot be a privileged sandbox. Choose another sandbox."))
	}
	if !domain.SelectionSandboxDriver(profile.Driver) {
		return fail(lang.Text("所选首选沙箱类型不可用，请重新选择", "The selected preferred sandbox driver is not supported. Choose another sandbox."))
	}
	return true
}
