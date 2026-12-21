package website

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/auth"
	"github.com/mohammadirham37/jenderal_panel/internal/httputil"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
	"github.com/mohammadirham37/jenderal_panel/internal/sshaccount"
	"github.com/mohammadirham37/jenderal_panel/internal/taskrunner"
)

// Handler handles website management HTTP requests.
type Handler struct {
	svc   *Service
	audit *audit.Service
	tasks *taskrunner.Runner
	ssh   *sshaccount.Service
}

// NewHandler creates a new website HTTP handler.
func NewHandler(svc *Service, auditSvc *audit.Service, tasks ...*taskrunner.Runner) *Handler {
	h := &Handler{svc: svc, audit: auditSvc}
	if len(tasks) > 0 {
		h.tasks = tasks[0]
	}
	return h
}

// SetSSHAccounts wires the optional SSH account service used to keep site
// access in sync when website ownership changes.
func (h *Handler) SetSSHAccounts(svc *sshaccount.Service) {
	h.ssh = svc
}

// logAction writes an audit log entry for a mutating action.
func (h *Handler) logAction(r *http.Request, action, target, detail string) {
	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: action,
		Module: "website",
		Target: target,
		Detail: detail,
		IP:     r.RemoteAddr,
	})
}

// Create handles POST /api/websites. It returns 202 Accepted because
// provisioning happens asynchronously.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var req CreateRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	req.CreatedBy = user.ID

	website, err := h.svc.Create(r.Context(), req)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "create_website", website.ID, "created website "+website.Domain)
	httputil.JSON(w, http.StatusAccepted, website)
}

// Bandwidth handles GET /api/websites/{id}/bandwidth: the per-month traffic
// the site has served since access-log tracking began.
func (h *Handler) Bandwidth(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	months, err := h.svc.BandwidthMonthly(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, months)
}

// List handles GET /api/websites.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	websites, err := h.listScoped(r)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, websites)
}

// listScoped returns all websites for admins and only the caller's own
// websites for the user role.
func (h *Handler) listScoped(r *http.Request) ([]model.Website, error) {
	if auth.AdminFromContext(r.Context()) {
		return h.svc.List(r.Context())
	}
	user, _ := auth.UserFromContext(r.Context())
	return h.svc.ListByOwner(r.Context(), user.ID)
}

// TransferOwnership handles POST /websites/{id}/owner (admin only).
func (h *Handler) TransferOwnership(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	if req.UserID == "" {
		httputil.HandleError(w, model.NewValidationError("user_id is required"))
		return
	}

	// Capture the previous owner so the SSH account access can be revoked.
	previous, err := h.svc.Get(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	website, err := h.svc.TransferOwnership(r.Context(), id, req.UserID)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	// Re-run the ACL/group sync for both owners; SSH access follows
	// ownership. Failures are best effort and logged for the admin.
	if h.ssh != nil {
		if previous.CreatedBy != "" && previous.CreatedBy != req.UserID {
			if oldOwner, err := h.svc.OwnerUsername(r.Context(), previous.CreatedBy); err == nil && oldOwner != "" {
				_ = h.ssh.RevokeWebsite(r.Context(), oldOwner, website.WebUser)
			}
		}
		_ = h.ssh.SyncOwnedWebsites(r.Context(), req.UserID)
	}

	h.logAction(r, "transfer_website_ownership", website.ID,
		"transferred ownership of "+website.Domain+" to user "+req.UserID)
	httputil.JSON(w, http.StatusOK, website)
}

// RepairSSHAccess re-applies the owning panel user's SSH account access to
// the website (group membership plus ACLs). Website-scoped: the scope
// middleware already enforced ownership. It is a no-op when the owner has no
// SSH account or Linux account.
func (h *Handler) RepairSSHAccess(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if h.ssh == nil {
		httputil.HandleError(w, model.NewDomainError("SSH_UNAVAILABLE",
			"SSH account management is not wired up", nil))
		return
	}
	if err := h.ssh.GrantWebsiteOwner(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "repair_website_ssh_access", id, "")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GetPhpSettings handles GET /api/websites/{id}/php-settings.
func (h *Handler) GetPhpSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := h.svc.GetPhpSettings(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, settings)
}

// SavePhpSettings handles PUT /api/websites/{id}/php-settings.
func (h *Handler) SavePhpSettings(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var settings map[string]string
	if err := httputil.DecodeJSON(r, &settings); err != nil {
		httputil.HandleError(w, err)
		return
	}
	if err := h.svc.SavePhpSettings(r.Context(), id, settings); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "update_php_settings", id, "updated per-site PHP settings")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GetFPMPool handles GET /api/websites/{id}/fpm-pool.
func (h *Handler) GetFPMPool(w http.ResponseWriter, r *http.Request) {
	view, err := h.svc.GetFPMPool(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, view)
}

// SaveFPMPool handles PUT /api/websites/{id}/fpm-pool.
func (h *Handler) SaveFPMPool(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req FPMPoolSettings
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	saved, err := h.svc.SaveFPMPool(r.Context(), id, req)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "update_fpm_pool", id, fmt.Sprintf("pm=%s max_children=%d", saved.PM, saved.MaxChildren))
	httputil.JSON(w, http.StatusOK, saved)
}

// GetHealthCheck handles GET /api/websites/{id}/health.
func (h *Handler) GetHealthCheck(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	hc, err := h.svc.GetHealthCheck(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, hc)
}

// SaveHealthCheck handles PUT /api/websites/{id}/health.
func (h *Handler) SaveHealthCheck(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var hc HealthCheck
	if err := httputil.DecodeJSON(r, &hc); err != nil {
		httputil.HandleError(w, err)
		return
	}
	hc.WebsiteID = id
	if err := h.svc.SaveHealthCheck(r.Context(), id, hc); err != nil {
		httputil.HandleError(w, err)
		return
	}
	saved, err := h.svc.GetHealthCheck(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, saved)
}

// CheckHealthNow handles POST /api/websites/{id}/health/check — runs one
// probe immediately and returns the result.
func (h *Handler) CheckHealthNow(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	hc, err := h.svc.ProbeNow(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "health_check_now", id, "manual health check: "+
		strconv.Itoa(hc.LastStatus)+" ("+strconv.FormatInt(hc.LastLatencyMS, 10)+"ms)")
	httputil.JSON(w, http.StatusOK, hc)
}

// Diagnose handles POST /api/websites/{id}/diagnose: server-side checks that
// explain 404/403 answers (vhost, document root, nginx access, PHP-FPM,
// Laravel layout).
func (h *Handler) Diagnose(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	report, err := h.svc.Diagnose(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "website.diagnose", id, "overall: "+report.Overall)
	httputil.JSON(w, http.StatusOK, report)
}

// RepairServing handles POST /api/websites/{id}/repair-serving: re-applies
// the nginx worker's filesystem access after a diagnose found permission
// problems.
func (h *Handler) RepairServing(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.svc.RepairServing(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "website.repair_serving", id, "")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "repaired"})
}

// RepairAll handles POST /api/websites/repair-all (admin only): rebuild the
// web server access and HTTP/HTTPS vhosts of every active website as one
// background task.
func (h *Handler) RepairAll(w http.ResponseWriter, r *http.Request) {
	taskID, err := h.svc.RunRepairAllTask(r.Context())
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "website.repair_all", "websites", "task:"+taskID)
	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// GetAppService handles GET /api/websites/{id}/app.
func (h *Handler) GetAppService(w http.ResponseWriter, r *http.Request) {
	status, err := h.svc.GetAppService(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, status)
}

// SaveAppService handles PUT /api/websites/{id}/app.
func (h *Handler) SaveAppService(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		StartCommand string `json:"start_command"`
		BuildCommand string `json:"build_command"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	status, err := h.svc.SaveAppService(r.Context(), id, req.StartCommand, req.BuildCommand)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "update_app_service", id, "updated app service config (port "+strconv.Itoa(status.Port)+")")
	httputil.JSON(w, http.StatusOK, status)
}

// SetAppAutoBuild handles PUT /api/websites/{id}/app/auto-build.
func (h *Handler) SetAppAutoBuild(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		AutoBuild *bool `json:"auto_build"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	if req.AutoBuild == nil {
		httputil.HandleError(w, model.NewValidationError("auto_build is required"))
		return
	}
	if err := h.svc.SetAppAutoBuild(r.Context(), id, *req.AutoBuild); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "set_app_auto_build", id, "auto build on deploy: "+strconv.FormatBool(*req.AutoBuild))
	httputil.JSON(w, http.StatusOK, map[string]bool{"auto_build": *req.AutoBuild})
}

// GoCacheSize handles GET /api/v1/websites/{id}/app/go-cache.
func (h *Handler) GoCacheSize(w http.ResponseWriter, r *http.Request) {
	size, err := h.svc.GoCacheSize(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, size)
}

// ClearGoCache handles POST /api/v1/websites/{id}/app/go-cache/clear. The
// body's scope is "build" (compiled packages only) or "all" (also the
// downloaded modules, the default).
func (h *Handler) ClearGoCache(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Scope string `json:"scope"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil && err != io.EOF {
			httputil.HandleError(w, model.NewValidationError("invalid request body"))
			return
		}
	}
	switch req.Scope {
	case "", "all", "build":
	default:
		httputil.HandleError(w, model.NewValidationError("scope must be build or all"))
		return
	}
	withModules := req.Scope != "build"
	freed, err := h.svc.ClearGoCache(r.Context(), id, withModules)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	scope := "build and module caches"
	if !withModules {
		scope = "build cache"
	}
	h.logAction(r, "clear_go_cache", id, scope+", freed "+strconv.FormatInt(freed, 10)+" bytes")
	httputil.JSON(w, http.StatusOK, map[string]int64{"bytes_freed": freed})
}

// AppAction handles POST /api/websites/{id}/app/{action} for
// start/stop/restart.
func (h *Handler) AppAction(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	action := chi.URLParam(r, "action")
	if err := h.svc.AppAction(r.Context(), id, action); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "app_"+action, id, action+" app service")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// AppBuild handles POST /api/websites/{id}/app/build and runs the build
// command + service restart as a background task.
func (h *Handler) AppBuild(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	taskID, err := h.svc.RunAppBuildTask(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "app_build", id, "started app build task")
	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// WpStatus handles GET /api/websites/{id}/wp.
func (h *Handler) WpStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.svc.WpStatus(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, status)
}

// WpAction handles POST /api/websites/{id}/wp/{action} and runs the wp-cli
// maintenance action as a background task (202 with the task ID).
func (h *Handler) WpAction(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	action := chi.URLParam(r, "action")
	taskID, err := h.svc.WpRunTask(r.Context(), id, action)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "wp_"+action, id, "ran wp-cli "+action)
	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// WpDetect handles GET /api/websites/{id}/wp/detect.
func (h *Handler) WpDetect(w http.ResponseWriter, r *http.Request) {
	detected, err := h.svc.DetectWordPress(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]bool{"wordpress": detected})
}

// WpHardening handles GET /api/websites/{id}/wp/hardening.
func (h *Handler) WpHardening(w http.ResponseWriter, r *http.Request) {
	settings, err := h.svc.GetWpHardening(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, settings)
}

// ApplyWpHardening handles PUT /api/websites/{id}/wp/hardening.
func (h *Handler) ApplyWpHardening(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req WpHardening
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	settings, err := h.svc.ApplyWpHardening(r.Context(), id, req)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "wp_hardening", id, "applied WordPress security hardening")
	httputil.JSON(w, http.StatusOK, settings)
}

// ConfigureDeployWebhook handles PUT /api/websites/{id}/deploy-webhook.
// Stores the repository/branch the webhook deploys and returns the secret.
func (h *Handler) ConfigureDeployWebhook(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	secret, err := h.svc.ConfigureDeployWebhook(r.Context(), id, req.Repo, req.Branch)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "configure_deploy_webhook", id, "configured deploy webhook for "+req.Repo)
	httputil.JSON(w, http.StatusOK, map[string]string{"secret": secret})
}

// DisableDeployWebhook handles DELETE /api/websites/{id}/deploy-webhook.
func (h *Handler) DisableDeployWebhook(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.svc.DisableDeployWebhook(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "disable_deploy_webhook", id, "disabled deploy webhook")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// OctaneStatus handles GET /api/websites/{id}/octane.
func (h *Handler) OctaneStatus(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	status, err := h.svc.OctaneStatus(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, status)
}

// OctaneEnable handles POST /api/websites/{id}/octane/enable and returns the
// background task that installs Octane and starts the server.
func (h *Handler) OctaneEnable(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	taskID, err := h.svc.EnableOctane(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "octane_enable", id, "enabling Laravel Octane")
	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// OctaneStart handles POST /api/websites/{id}/octane/start and returns the
// background task that prepares the app and starts the Octane server (202).
func (h *Handler) OctaneStart(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	taskID, err := h.svc.StartOctaneTask(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "octane_start", id, "starting Laravel Octane")
	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// OctaneDisable handles POST /api/websites/{id}/octane/disable.
func (h *Handler) OctaneDisable(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.svc.DisableOctane(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "octane_disable", id, "disabled Laravel Octane")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// OctaneAction handles POST /api/websites/{id}/octane/{action} for
// start/stop/restart.
func (h *Handler) OctaneAction(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	action := chi.URLParam(r, "action")
	if err := h.svc.OctaneAction(r.Context(), id, action); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "octane_"+action, id, action+" Octane server")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// OctaneReload handles POST /api/websites/{id}/octane/reload and returns the
// background task for the zero-downtime reload.
func (h *Handler) OctaneReload(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	taskID, err := h.svc.ReloadOctane(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "octane_reload", id, "reloaded Octane workers")
	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// OctaneWorkers handles PUT /api/websites/{id}/octane/workers.
func (h *Handler) OctaneWorkers(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Workers int `json:"workers"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	site, err := h.svc.SetOctaneWorkers(r.Context(), id, req.Workers)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "octane_workers", id, strconv.Itoa(req.Workers)+" Octane workers")
	httputil.JSON(w, http.StatusOK, site)
}

// OctaneLog handles GET /api/websites/{id}/logs/octane.
func (h *Handler) OctaneLog(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	lines := parseLines(r)

	content, err := h.svc.GetLogs(r.Context(), id, "octane", lines)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"content": content})
}

// Options handles GET /api/websites/options.
func (h *Handler) Options(w http.ResponseWriter, r *http.Request) {
	options, err := h.svc.Options(r.Context())
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, options)
}

// Get handles GET /api/websites/{id}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	website, err := h.svc.Get(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, website)
}

// Update handles PUT /api/websites/{id}.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req UpdateRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	if err := h.svc.Update(r.Context(), id, req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "update_website", id, "updated website")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Delete handles DELETE /api/websites/{id}.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	if err := h.svc.Delete(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "delete_website", id, "deleted website")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Suspend handles POST /api/websites/{id}/suspend.
func (h *Handler) Suspend(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.svc.Suspend(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "suspend_website", id, "suspended website")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Enable handles POST /api/websites/{id}/enable.
func (h *Handler) Enable(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.svc.Enable(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "enable_website", id, "enabled website")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Retry handles POST /api/websites/{id}/retry.
func (h *Handler) Retry(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.svc.Retry(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "retry_website", id, "retrying website provisioning")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GetConfig handles GET /api/websites/{id}/config.
func (h *Handler) GetConfig(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	variant := r.URL.Query().Get("variant")
	content, exists, err := h.svc.GetConfig(r.Context(), id, variant)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]any{"content": content, "exists": exists})
}

// SaveConfig handles PUT /api/websites/{id}/config.
func (h *Handler) SaveConfig(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Content string `json:"content"`
		Variant string `json:"variant"`
	}
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}

	if err := h.svc.SaveConfig(r.Context(), id, body.Content, body.Variant); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "save_website_config", id, "saved website "+body.Variant+" nginx config")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// SetNginxProfile handles PUT /api/websites/{id}/nginx-profile.
func (h *Handler) SetNginxProfile(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Profile string `json:"profile"`
	}
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}

	site, err := h.svc.SetNginxProfile(r.Context(), id, body.Profile)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "set_website_nginx_profile", id, "set nginx template profile to "+site.NginxProfile)
	httputil.JSON(w, http.StatusOK, map[string]string{
		"status":    "ok",
		"profile":   site.NginxProfile,
		"effective": NginxProfileForWebsite(site),
	})
}

// ChangeStack handles PUT /api/websites/{id}/stack: switch the website to
// another technology while keeping its files, domains and certificates.
func (h *Handler) ChangeStack(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body ChangeStackRequest
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}
	before, err := h.svc.Get(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	site, err := h.svc.ChangeStack(r.Context(), id, body)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "change_website_stack", id, "changed technology of "+site.Domain+" from "+stackLabel(before)+" to "+stackLabel(site))
	httputil.JSON(w, http.StatusOK, site)
}

func stackLabel(w model.Website) string {
	label := w.AppType
	if w.AppRuntime != "" && w.AppRuntime != w.AppType {
		label += "/" + w.AppRuntime
	}
	if w.PHPVersion != "" {
		label += " (PHP " + w.PHPVersion + ")"
	}
	return label
}

// SetProxy handles PUT /api/websites/{id}/proxy: update the reverse-proxy
// upstream and regenerate the vhost.
func (h *Handler) SetProxy(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Scheme string `json:"scheme"`
		Host   string `json:"host"`
		Port   int    `json:"port"`
	}
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}

	site, err := h.svc.SetProxy(r.Context(), id, body.Scheme, body.Host, body.Port)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "set_website_proxy", id, fmt.Sprintf("set upstream to %s:%d", site.ProxyHost, site.ProxyPort))
	httputil.JSON(w, http.StatusOK, site)
}

// SetForceHTTPS handles PUT /api/websites/{id}/force-https.
func (h *Handler) SetForceHTTPS(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}

	site, err := h.svc.SetForceHTTPS(r.Context(), id, body.Enabled)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	state := "off"
	if site.ForceHTTPS {
		state = "on"
	}
	h.logAction(r, "set_website_force_https", id, "force https "+state)
	httputil.JSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"force_https": site.ForceHTTPS,
	})
}

// ChangeDomain handles PUT /api/websites/{id}/domain: replaces the primary
// domain (the old one is removed completely).
func (h *Handler) ChangeDomain(w http.ResponseWriter, r *http.Request) {
	websiteID := chi.URLParam(r, "id")
	var body struct {
		Domain string `json:"domain"`
	}
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}
	before, err := h.svc.Get(r.Context(), websiteID)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	result, err := h.svc.ChangeDomain(r.Context(), websiteID, body.Domain)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "change_domain", websiteID, "changed domain from "+before.Domain+" to "+result.Website.Domain)
	httputil.JSON(w, http.StatusOK, result)
}

// GetCustomRules handles GET /api/websites/{id}/nginx-custom.
func (h *Handler) GetCustomRules(w http.ResponseWriter, r *http.Request) {
	view, err := h.svc.GetCustomRules(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, view)
}

// SaveCustomRules handles PUT /api/websites/{id}/nginx-custom: the owner's
// validated nginx rules for their own server blocks.
func (h *Handler) SaveCustomRules(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Content string `json:"content"`
	}
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}
	view, err := h.svc.SaveCustomRules(r.Context(), id, body.Content)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "save_custom_nginx_rules", id, "saved custom nginx rules")
	httputil.JSON(w, http.StatusOK, view)
}

// AddDomain handles POST /api/websites/{id}/domains.
func (h *Handler) AddDomain(w http.ResponseWriter, r *http.Request) {
	websiteID := chi.URLParam(r, "id")
	var body struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}

	if err := h.svc.AddDomain(r.Context(), websiteID, body.Name, body.Type); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "add_domain", websiteID, "added domain "+body.Name)
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// RemoveDomain handles DELETE /api/websites/{id}/domains/{domainID}.
func (h *Handler) RemoveDomain(w http.ResponseWriter, r *http.Request) {
	websiteID := chi.URLParam(r, "id")
	domainID := chi.URLParam(r, "domainID")

	if err := h.svc.RemoveDomain(r.Context(), websiteID, domainID); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "remove_domain", websiteID, "removed domain "+domainID)
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// AccessLog handles GET /api/websites/{id}/logs/access.
func (h *Handler) AccessLog(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	lines := parseLines(r)

	content, err := h.svc.GetLogs(r.Context(), id, "access", lines)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"content": content})
}

// ErrorLog handles GET /api/websites/{id}/logs/error.
func (h *Handler) ErrorLog(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	lines := parseLines(r)

	content, err := h.svc.GetLogs(r.Context(), id, "error", lines)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"content": content})
}

// LogFiles handles GET /api/v1/websites/{id}/logs/files.
func (h *Handler) LogFiles(w http.ResponseWriter, r *http.Request) {
	files, err := h.svc.LogFiles(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, files)
}

// ClearLogs handles POST /api/v1/websites/{id}/logs/clear with
// {"target": "access"|"error"|"php-error"|"php-slow"|"all"}.
func (h *Handler) ClearLogs(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Target string `json:"target"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		httputil.HandleError(w, model.NewValidationError("invalid request body"))
		return
	}
	freed, err := h.svc.ClearLogs(r.Context(), id, req.Target)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "clear_logs", id, req.Target+" logs, freed "+strconv.FormatInt(freed, 10)+" bytes")
	httputil.JSON(w, http.StatusOK, map[string]int64{"bytes_freed": freed})
}

// GenerateDeployKey handles POST /api/websites/{id}/deploy-key.
func (h *Handler) GenerateDeployKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	pubKey, err := h.svc.GenerateDeployKey(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "website.deploy_key.generate", id, "")
	httputil.JSON(w, http.StatusOK, map[string]string{"public_key": pubKey})
}

// GetDeployKey handles GET /api/websites/{id}/deploy-key.
func (h *Handler) GetDeployKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	pubKey, exists, err := h.svc.GetDeployKey(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	if !exists {
		httputil.JSONError(w, http.StatusNotFound, "NOT_FOUND", "no deploy key found")
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"public_key": pubKey})
}

// DeleteDeployKey handles DELETE /api/websites/{id}/deploy-key.
func (h *Handler) DeleteDeployKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.svc.DeleteDeployKey(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "website.deploy_key.delete", id, "")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GetCommandPresets handles GET /api/websites/{id}/command-presets.
func (h *Handler) GetCommandPresets(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	presets, err := h.svc.GetCommandPresets(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, presets)
}

// RunCommand handles POST /api/websites/{id}/run-command.
func (h *Handler) RunCommand(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Command string `json:"command"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	taskID, err := h.svc.RunCommand(r.Context(), id, req.Command)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "website.run_command", id, req.Command)
	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// UploadDeploy handles POST /api/websites/{id}/upload-deploy.
func (h *Handler) UploadDeploy(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.ParseMultipartForm(500 << 20) // 500MB max
	file, header, err := r.FormFile("file")
	if err != nil {
		httputil.JSONError(w, http.StatusBadRequest, "VALIDATION_ERROR", "file required")
		return
	}
	defer file.Close()
	taskID, err := h.svc.UploadArchive(r.Context(), id, file, header.Filename)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "website.upload_deploy", id, header.Filename)
	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// GetEnv handles GET /api/websites/{id}/env.
func (h *Handler) GetEnv(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	content, exists, err := h.svc.GetEnvFile(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	httputil.JSON(w, http.StatusOK, map[string]any{"exists": exists, "content": content})
}

// UpdateEnv handles PUT /api/websites/{id}/env.
func (h *Handler) UpdateEnv(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	var body struct {
		Content string `json:"content"`
	}
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}

	if err := h.svc.UpdateEnvFile(r.Context(), id, body.Content); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "website.env.update", id, "")
	httputil.JSON(w, http.StatusOK, map[string]bool{"updated": true})
}

// parseLines extracts the "lines" query parameter, defaulting to 100.
func parseLines(r *http.Request) int {
	if s := r.URL.Query().Get("lines"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return n
		}
	}
	return 100
}

// Benchmark handles POST /api/websites/{id}/benchmark and starts a background
// load test against the site's local Nginx chain. It returns 202 with the
// task ID; results land in the task output as a ##RESULT_JSON## line.
func (h *Handler) Benchmark(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var opts BenchmarkOptions
	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		httputil.HandleError(w, model.NewValidationError("invalid request body"))
		return
	}
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &opts); err != nil {
			httputil.HandleError(w, model.NewValidationError("invalid JSON body"))
			return
		}
	}
	taskID, err := h.svc.BenchmarkWebsite(r.Context(), id, opts)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "website_benchmark", id, "started a website load test")
	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}
