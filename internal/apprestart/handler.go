package apprestart

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/auth"
	"github.com/mohammadirham37/jenderal_panel/internal/httputil"
)

// Handler serves the restart access endpoints.
type Handler struct {
	svc   *Service
	audit *audit.Service
}

// NewHandler creates the restart access handler.
func NewHandler(svc *Service, auditSvc *audit.Service) *Handler {
	return &Handler{svc: svc, audit: auditSvc}
}

func (h *Handler) logAction(r *http.Request, action, target, detail string) {
	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID, Action: action, Module: "website", Target: target, Detail: detail, IP: r.RemoteAddr,
	})
}

// Status handles GET /websites/{id}/app/restart-access.
func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	st, err := h.svc.Status(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, st)
}

// SetSSH handles PUT /websites/{id}/app/restart-access.
func (h *Handler) SetSSH(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		SSHEnabled bool `json:"ssh_enabled"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	st, err := h.svc.SetSSHEnabled(r.Context(), id, req.SSHEnabled)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	if req.SSHEnabled {
		h.logAction(r, "app_restart_ssh_enable", id, "allowed SSH account "+st.SSHUser+" to restart "+st.Unit)
	} else {
		h.logAction(r, "app_restart_ssh_disable", id, "revoked SSH app restart for "+st.Unit)
	}
	httputil.JSON(w, http.StatusOK, st)
}

// GenerateToken handles POST /websites/{id}/app/restart-token; the token is
// only ever returned here.
func (h *Handler) GenerateToken(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	token, err := h.svc.GenerateToken(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "app_restart_token_generate", id, "generated a new app restart token")
	httputil.JSON(w, http.StatusOK, map[string]string{"token": token, "hook_path": HookPath(id)})
}

// RevokeToken handles DELETE /websites/{id}/app/restart-token.
func (h *Handler) RevokeToken(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.svc.RevokeToken(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}
	h.logAction(r, "app_restart_token_revoke", id, "revoked the app restart token")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Hook handles POST /api/v1/websites/{id}/app/restart-hook: public, token
// authenticated (X-Restart-Token or Authorization: Bearer), for deploy
// scripts. The token never travels in the URL so it stays out of logs.
func (h *Handler) Hook(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	token := strings.TrimSpace(r.Header.Get("X-Restart-Token"))
	if token == "" {
		if v := r.Header.Get("Authorization"); strings.HasPrefix(v, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
		}
	}
	if err := h.svc.RestartWithToken(r.Context(), id, token); err != nil {
		httputil.HandleError(w, err)
		return
	}
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		Action: "app_restart_token", Module: "website", Target: id,
		Detail: "app restarted with the restart token", IP: r.RemoteAddr,
	})
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "restarted", "unit": UnitName(id)})
}
