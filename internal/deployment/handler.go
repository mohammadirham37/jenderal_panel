package deployment

import (
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/auth"
	"github.com/mohammadirham37/jenderal_panel/internal/httputil"
)

// Handler handles deployment HTTP requests.
type Handler struct {
	svc   *Service
	audit *audit.Service
}

// NewHandler creates a new deployment HTTP handler.
func NewHandler(svc *Service, auditSvc *audit.Service) *Handler {
	return &Handler{svc: svc, audit: auditSvc}
}

// logAction writes an audit log entry for a deployment action.
func (h *Handler) logAction(r *http.Request, action, target, detail string) {
	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: action,
		Module: "deployment",
		Target: target,
		Detail: detail,
		IP:     r.RemoteAddr,
	})
}

// Deploy handles POST /api/websites/{id}/deployments.
// It creates a new deployment and returns 202 Accepted.
// maxWebhookBody caps the webhook payload read for signature checks.
const maxWebhookBody = 5 << 20

// Webhook handles POST /api/v1/websites/{id}/deploy-webhook — a public,
// credential-authenticated endpoint that git hosts call on push. It starts a
// deployment using the website's stored repository and branch. Accepted
// credentials: X-Deploy-Token, Authorization: Bearer, X-Gitlab-Token, or an
// HMAC-SHA256 signature (X-Hub-Signature-256 / X-Gitea-Signature). The
// secret is never accepted in the URL, which would leak it into access logs.
func (h *Handler) Webhook(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		httputil.JSONError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "webhook payload is too large")
		return
	}
	auth := WebhookAuth{Body: body}
	for _, header := range []string{"X-Deploy-Token", "X-Gitlab-Token"} {
		if v := strings.TrimSpace(r.Header.Get(header)); v != "" {
			auth.Token = v
			break
		}
	}
	if v := r.Header.Get("Authorization"); auth.Token == "" && strings.HasPrefix(v, "Bearer ") {
		auth.Token = strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
	}
	for _, header := range []string{"X-Hub-Signature-256", "X-Gitea-Signature", "X-Gogs-Signature"} {
		if v := strings.TrimSpace(r.Header.Get(header)); v != "" {
			auth.Signature = v
			break
		}
	}
	// Bitbucket Cloud sends its HMAC-SHA256 as X-Hub-Signature: sha256=...
	// (GitHub's legacy X-Hub-Signature is SHA-1 and is not accepted).
	if v := strings.TrimSpace(r.Header.Get("X-Hub-Signature")); auth.Signature == "" && strings.HasPrefix(v, "sha256=") {
		auth.Signature = v
	}
	for _, header := range []string{"X-GitHub-Event", "X-Gitea-Event", "X-Gogs-Event", "X-Gitlab-Event", "X-Event-Key"} {
		if v := strings.TrimSpace(r.Header.Get(header)); v != "" {
			auth.Event = v
			break
		}
	}

	result, err := h.svc.WebhookDeploy(r.Context(), id, auth)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	switch result.Status {
	case "deploying":
		h.logAction(r, "deploy_webhook", id, "webhook started deployment "+result.Deployment.ID)
		httputil.JSON(w, http.StatusAccepted, map[string]string{"status": result.Status, "deployment_id": result.Deployment.ID})
	default:
		httputil.JSON(w, http.StatusOK, result)
	}
}

// Deploy handles POST /api/websites/{id}/deploy.
func (h *Handler) Deploy(w http.ResponseWriter, r *http.Request) {
	websiteID := chi.URLParam(r, "id")

	var body struct {
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
	}
	if err := httputil.DecodeJSON(r, &body); err != nil {
		httputil.HandleError(w, err)
		return
	}

	d, err := h.svc.Deploy(r.Context(), websiteID, body.Repo, body.Branch)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "deploy_website", websiteID, "started deployment "+d.ID+" branch "+body.Branch)
	httputil.JSON(w, http.StatusAccepted, redactForClient(d))
}

// List handles GET /api/websites/{id}/deployments.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	websiteID := chi.URLParam(r, "id")

	deployments, err := h.svc.ListByWebsite(r.Context(), websiteID)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	for i := range deployments {
		deployments[i] = redactForClient(deployments[i])
	}
	httputil.JSON(w, http.StatusOK, deployments)
}

// Get handles GET /api/deployments/{id}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	d, err := h.svc.GetDeployment(r.Context(), id)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	httputil.JSON(w, http.StatusOK, redactForClient(d))
}

// Cancel handles POST /api/deployments/{id}/cancel — clears a stuck pending
// deployment so it no longer shows as queued.
func (h *Handler) Cancel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	if err := h.svc.CancelDeployment(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "cancel_deployment", id, "")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

// Delete handles DELETE /api/deployments/{id}.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	if err := h.svc.DeleteDeployment(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.logAction(r, "delete_deployment", id, "")
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
