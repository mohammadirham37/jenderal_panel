package dbmanager

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/auth"
	"github.com/mohammadirham37/jenderal_panel/internal/httputil"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
	"github.com/mohammadirham37/jenderal_panel/internal/settings"
	"github.com/mohammadirham37/jenderal_panel/internal/taskrunner"
)

// Handler handles database management HTTP requests.
type Handler struct {
	svc      *Service
	audit    *audit.Service
	tasks    *taskrunner.Runner
	settings *settings.Service
	// onRestoreLimitChange, when set, runs after the restore upload limit
	// changes so dependent configuration (the panel domain's nginx
	// client_max_body_size) follows without waiting for a restart.
	onRestoreLimitChange func(context.Context)
}

// NewHandler creates a new database management Handler.
func NewHandler(svc *Service, auditSvc *audit.Service, tasks *taskrunner.Runner, settingsSvc *settings.Service) *Handler {
	return &Handler{svc: svc, audit: auditSvc, tasks: tasks, settings: settingsSvc}
}

// SetRestoreLimitNotifier wires the callback invoked after the restore upload
// limit is saved.
func (h *Handler) SetRestoreLimitNotifier(fn func(context.Context)) {
	h.onRestoreLimitChange = fn
}

// ListEngines returns the status of all database engines.
func (h *Handler) ListEngines(w http.ResponseWriter, r *http.Request) {
	statuses, err := h.svc.ListEngines(r.Context())
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, statuses)
}

// InstallEngine installs a database engine via background task.
func (h *Handler) InstallEngine(w http.ResponseWriter, r *http.Request) {
	engine := chi.URLParam(r, "engine")

	var pkg string
	switch engine {
	case "mysql":
		pkg = "mysql-server"
	case "postgresql":
		pkg = "postgresql"
	case "redis":
		pkg = "redis-server"
	default:
		httputil.JSONError(w, http.StatusBadRequest, "VALIDATION_ERROR", "unknown engine: "+engine)
		return
	}

	taskID := h.tasks.RunMultiple("Install "+engine, [][]string{
		{"apt-get", "update", "-qq"},
		{"apt-get", "install", "-y", "-o", "DPkg::Lock::Timeout=120", pkg},
	})

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "install_engine",
		Module: "dbmanager",
		Target: engine,
		Detail: "task:" + taskID,
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// PgvectorStatus reports pgvector availability and which managed
// PostgreSQL databases have the vector extension active.
func (h *Handler) PgvectorStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.svc.PgvectorStatus(r.Context())
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, status)
}

// InstallPgvector installs the pgvector apt package for the installed
// PostgreSQL version as a background task.
func (h *Handler) InstallPgvector(w http.ResponseWriter, r *http.Request) {
	script, err := h.svc.PgvectorInstallScript(r.Context())
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	taskID := h.tasks.Run("Install pgvector", "bash", "-c", script)

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "install_pgvector",
		Module: "dbmanager",
		Target: "postgresql",
		Detail: "task:" + taskID,
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusAccepted, map[string]string{"task_id": taskID})
}

// EnablePgvector activates the vector extension in a managed PostgreSQL
// database.
func (h *Handler) EnablePgvector(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.svc.EnableDatabaseVector(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "enable_pgvector",
		Module: "dbmanager",
		Target: id,
		Detail: "enabled the pgvector extension",
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// StartEngine starts a database engine service.
func (h *Handler) StartEngine(w http.ResponseWriter, r *http.Request) {
	engine := chi.URLParam(r, "engine")

	if err := h.svc.StartEngine(r.Context(), engine); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "start_engine",
		Module: "dbmanager",
		Target: engine,
		Detail: fmt.Sprintf("started database engine %s", engine),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// StopEngine stops a database engine service.
func (h *Handler) StopEngine(w http.ResponseWriter, r *http.Request) {
	engine := chi.URLParam(r, "engine")

	if err := h.svc.StopEngine(r.Context(), engine); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "stop_engine",
		Module: "dbmanager",
		Target: engine,
		Detail: fmt.Sprintf("stopped database engine %s", engine),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// RestartEngine restarts a database engine service.
func (h *Handler) RestartEngine(w http.ResponseWriter, r *http.Request) {
	engine := chi.URLParam(r, "engine")

	if err := h.svc.RestartEngine(r.Context(), engine); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "restart_engine",
		Module: "dbmanager",
		Target: engine,
		Detail: fmt.Sprintf("restarted database engine %s", engine),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// createDatabaseRequest is the JSON body for creating a database.
type createDatabaseRequest struct {
	Name    string `json:"name"`
	Engine  string `json:"engine"`
	Charset string `json:"charset"`
}

// ListDatabases returns all managed databases (admins) or the caller's own
// databases (user role).
func (h *Handler) ListDatabases(w http.ResponseWriter, r *http.Request) {
	var (
		dbs []model.ManagedDatabase
		err error
	)
	if auth.AdminFromContext(r.Context()) {
		dbs, err = h.svc.ListDatabases(r.Context())
	} else {
		user, _ := auth.UserFromContext(r.Context())
		dbs, err = h.svc.ListDatabasesByOwner(r.Context(), user.ID)
	}
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, dbs)
}

// CreateDatabase creates a new managed database.
func (h *Handler) CreateDatabase(w http.ResponseWriter, r *http.Request) {
	var req createDatabaseRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	mdb, err := h.svc.CreateDatabase(r.Context(), req.Name, req.Engine, req.Charset, user.ID)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "create_database",
		Module: "dbmanager",
		Target: req.Name,
		Detail: fmt.Sprintf("created %s database %s", req.Engine, req.Name),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusCreated, mdb)
}

// DropDatabase drops a managed database by ID.
func (h *Handler) DropDatabase(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	if err := h.svc.DropDatabase(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "drop_database",
		Module: "dbmanager",
		Target: id,
		Detail: fmt.Sprintf("dropped database %s", id),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// createDBUserRequest is the JSON body for creating a database user.
type createDBUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Engine   string `json:"engine"`
}

// ListDBUsers returns all database users (admins) or the caller's own
// database users (user role).
func (h *Handler) ListDBUsers(w http.ResponseWriter, r *http.Request) {
	var (
		users []model.DBUser
		err   error
	)
	if auth.AdminFromContext(r.Context()) {
		users, err = h.svc.ListDBUsers(r.Context())
	} else {
		user, _ := auth.UserFromContext(r.Context())
		users, err = h.svc.ListDBUsersByOwner(r.Context(), user.ID)
	}
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, users)
}

// CreateDBUser creates a new database user.
func (h *Handler) CreateDBUser(w http.ResponseWriter, r *http.Request) {
	var req createDBUserRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	u, err := h.svc.CreateDBUser(r.Context(), req.Username, req.Password, req.Engine, user.ID)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "create_db_user",
		Module: "dbmanager",
		Target: req.Username,
		Detail: fmt.Sprintf("created %s user %s", req.Engine, req.Username),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusCreated, u)
}

// DropDBUser drops a database user by ID.
func (h *Handler) DropDBUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	if !h.canManageDBUser(r, id) {
		httputil.HandleError(w, model.ErrForbidden)
		return
	}

	if err := h.svc.DropDBUser(r.Context(), id); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "drop_db_user",
		Module: "dbmanager",
		Target: id,
		Detail: fmt.Sprintf("dropped database user %s", id),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// resetPasswordRequest is the JSON body for resetting a user password.
type resetPasswordRequest struct {
	Password string `json:"password"`
}

// ResetPassword resets the password for a database user.
func (h *Handler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	if !h.canManageDBUser(r, id) {
		httputil.HandleError(w, model.ErrForbidden)
		return
	}

	var req resetPasswordRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	if err := h.svc.ResetPassword(r.Context(), id, req.Password); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "reset_db_password",
		Module: "dbmanager",
		Target: id,
		Detail: fmt.Sprintf("reset password for database user %s", id),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// grantPrivilegesRequest is the JSON body for granting privileges.
type grantPrivilegesRequest struct {
	UserID     string `json:"user_id"`
	DatabaseID string `json:"database_id"`
	// Access is "full" (the default) or "readonly".
	Access string `json:"access,omitempty"`
}

// GrantPrivileges grants privileges on a database to a user.
func (h *Handler) GrantPrivileges(w http.ResponseWriter, r *http.Request) {
	var req grantPrivilegesRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	// Both sides of a grant must belong to the caller: the database and the
	// account that gains access to it.
	if !h.canManageDatabase(r, req.DatabaseID) || !h.canManageDBUser(r, req.UserID) {
		httputil.HandleError(w, model.ErrForbidden)
		return
	}

	if req.Access == "" {
		req.Access = AccessFull
	}
	if err := h.svc.GrantAccess(r.Context(), req.UserID, req.DatabaseID, req.Access); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "grant_privileges",
		Module: "dbmanager",
		Target: fmt.Sprintf("user=%s db=%s", req.UserID, req.DatabaseID),
		Detail: fmt.Sprintf("granted %s access on database %s to user %s", req.Access, req.DatabaseID, req.UserID),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// RevokePrivileges removes the grant of a database user on a managed
// database. Like granting, this is gated on owning the database: the engine
// REVOKE is scoped to that database, so the db user's own creator does not
// matter (a user may revoke an admin-created db user's access to their db).
func (h *Handler) RevokePrivileges(w http.ResponseWriter, r *http.Request) {
	var req grantPrivilegesRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	// The route already names the db user; some clients send only the
	// database_id in the body.
	if req.UserID == "" {
		req.UserID = chi.URLParam(r, "id")
	}

	if !h.canManageDatabase(r, req.DatabaseID) || !h.canManageDBUser(r, req.UserID) {
		httputil.HandleError(w, model.ErrForbidden)
		return
	}

	if err := h.svc.RevokePrivileges(r.Context(), req.UserID, req.DatabaseID); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "revoke_privileges",
		Module: "dbmanager",
		Target: fmt.Sprintf("user=%s db=%s", req.UserID, req.DatabaseID),
		Detail: fmt.Sprintf("revoked privileges on database %s from user %s", req.DatabaseID, req.UserID),
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ListGrants returns the recorded database grants (admins) or the grants
// visible to the caller (user role).
func (h *Handler) ListGrants(w http.ResponseWriter, r *http.Request) {
	ownerID := ""
	if !auth.AdminFromContext(r.Context()) {
		user, _ := auth.UserFromContext(r.Context())
		ownerID = user.ID
	}
	grants, err := h.svc.ListGrants(r.Context(), ownerID)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, grants)
}

// ─── Database management (phpMyAdmin-like) ────────────────────────

// canManageDatabase reports whether the caller may act on the database:
// admins on any database, users only on databases they created.
func (h *Handler) canManageDatabase(r *http.Request, databaseID string) bool {
	if auth.AdminFromContext(r.Context()) {
		return true
	}
	user, _ := auth.UserFromContext(r.Context())
	db, err := h.svc.GetDatabase(r.Context(), databaseID)
	return err == nil && auth.CanManageResource(false, user.ID, db.CreatedBy)
}

// canManageDBUser reports whether the caller may act on the database user:
// admins on any user, users only on database users they created.
func (h *Handler) canManageDBUser(r *http.Request, dbUserID string) bool {
	if auth.AdminFromContext(r.Context()) {
		return true
	}
	user, _ := auth.UserFromContext(r.Context())
	dbUser, err := h.svc.GetDBUser(r.Context(), dbUserID)
	return err == nil && auth.CanManageResource(false, user.ID, dbUser.CreatedBy)
}

// ExportDatabase handles GET /databases/{id}/export?format=sql|sql.gz and
// streams the dump as a download attachment.
func (h *Handler) ExportDatabase(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	format := r.URL.Query().Get("format")
	if format == "" {
		format = string(ExportSQL)
	}

	exp, err := h.svc.PrepareExportDatabase(r.Context(), id, format)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "export_database",
		Module: "dbmanager",
		Target: id,
		Detail: "exported as " + format + " (" + exp.Filename + ")",
		IP:     r.RemoteAddr,
	})

	w.Header().Set("Content-Type", exp.ContentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+exp.Filename+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(exp.Size, 10))
	// Errors after this point can only abort the connection mid-download.
	_ = exp.Write(w)
}

// Restore upload limit: stored in the settings table as megabytes, applied
// per request so a change takes effect without a restart. When the setting
// is unset or unreadable the historical 2 GB default applies.
const (
	restoreMaxMBSetting = "databases.restore_max_mb"
	defaultRestoreMaxMB = 2048
	minRestoreMaxMB     = 1
	maxRestoreMaxMB     = 102400
)

// restoreMaxMB resolves the configured limit in megabytes, falling back to
// the default when the setting is unset, unreadable, or out of range.
func (h *Handler) restoreMaxMB(ctx context.Context) int64 {
	if h.settings != nil {
		if raw, ok, err := h.settings.Get(ctx, restoreMaxMBSetting); err == nil && ok {
			if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil &&
				parsed >= minRestoreMaxMB && parsed <= maxRestoreMaxMB {
				return parsed
			}
		}
	}
	return defaultRestoreMaxMB
}

// restoreLimit resolves the effective upload cap: its byte value plus a
// human-readable label for error messages.
func (h *Handler) restoreLimit(ctx context.Context) (int64, string) {
	mb := h.restoreMaxMB(ctx)
	return mb << 20, formatLimitMB(mb)
}

// formatLimitMB renders a megabyte count for user-facing messages:
// below 1 GB as MB, otherwise as GB (with a decimal when not whole).
func formatLimitMB(mb int64) string {
	if mb < 1024 {
		return fmt.Sprintf("%d MB", mb)
	}
	whole, frac := mb/1024, mb%1024
	if frac == 0 {
		return fmt.Sprintf("%d GB", whole)
	}
	return fmt.Sprintf("%.1f GB", float64(mb)/1024)
}

// GetRestoreLimit handles GET /databases/restore-limit.
func (h *Handler) GetRestoreLimit(w http.ResponseWriter, r *http.Request) {
	mb := h.restoreMaxMB(r.Context())
	httputil.JSON(w, http.StatusOK, map[string]any{"max_mb": mb, "label": formatLimitMB(mb)})
}

// setRestoreLimitRequest is the JSON body for updating the restore limit.
type setRestoreLimitRequest struct {
	MaxMB int64 `json:"max_mb"`
}

// SetRestoreLimit handles PUT /databases/restore-limit. Saving also refreshes
// the panel domain vhost (best-effort) so its nginx body-size cap follows.
func (h *Handler) SetRestoreLimit(w http.ResponseWriter, r *http.Request) {
	var req setRestoreLimitRequest
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	if req.MaxMB < minRestoreMaxMB || req.MaxMB > maxRestoreMaxMB {
		httputil.JSONError(w, http.StatusBadRequest, "VALIDATION_ERROR",
			fmt.Sprintf("max_mb must be between %d and %d", minRestoreMaxMB, maxRestoreMaxMB))
		return
	}

	if err := h.settings.Set(r.Context(), restoreMaxMBSetting, strconv.FormatInt(req.MaxMB, 10)); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "set_restore_limit",
		Module: "dbmanager",
		Target: restoreMaxMBSetting,
		Detail: fmt.Sprintf("restore upload limit set to %s", formatLimitMB(req.MaxMB)),
		IP:     r.RemoteAddr,
	})

	if h.onRestoreLimitChange != nil {
		h.onRestoreLimitChange(r.Context())
	}

	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// restoreMultipartMemory bounds how much of the uploaded dump ParseMultipart
// keeps in RAM; larger file parts spill to temp files and are streamed into
// the engine from there (the 2 GB cap itself is MaxBytesReader's job).
const restoreMultipartMemory = 32 << 20

// RestoreDatabase handles POST /databases/{id}/restore. Expects a multipart
// form with a "file" field holding a plain or gzipped SQL dump; the dump
// replaces the current contents of the database.
func (h *Handler) RestoreDatabase(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	limitBytes, limitLabel := h.restoreLimit(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, limitBytes)
	if err := r.ParseMultipartForm(restoreMultipartMemory); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			httputil.JSONError(w, http.StatusRequestEntityTooLarge,
				"RESTORE_FILE_TOO_LARGE", "restore file exceeds the "+limitLabel+" limit")
			return
		}
		httputil.JSONError(w, http.StatusBadRequest, "VALIDATION_ERROR", "could not read the uploaded file: "+err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httputil.JSONError(w, http.StatusBadRequest, "VALIDATION_ERROR", "missing dump file")
		return
	}
	defer file.Close()

	if err := h.svc.RestoreDatabase(r.Context(), id, file); err != nil {
		httputil.HandleError(w, err)
		return
	}

	user, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: user.ID,
		Action: "restore_database",
		Module: "dbmanager",
		Target: id,
		Detail: "restored from " + header.Filename,
		IP:     r.RemoteAddr,
	})
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// manageTokenFromRequest extracts the management session token header.
func manageTokenFromRequest(r *http.Request) string {
	return r.Header.Get("X-DB-Manage-Token")
}

// UnlockManage handles POST /databases/users/{id}/manage/unlock.
func (h *Handler) UnlockManage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Password string `json:"password"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	panelUser, _ := auth.UserFromContext(r.Context())
	panelUserID := ""
	if panelUser.ID != "" {
		panelUserID = panelUser.ID
	}

	token, engine, username, err := h.svc.UnlockManage(r.Context(), id, req.Password, panelUserID)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}

	h.audit.Log(r.Context(), audit.LogEntry{
		UserID: panelUserID,
		Action: "db_manage_unlock",
		Module: "dbmanager",
		Target: username,
		Detail: "unlocked database management session",
		IP:     r.RemoteAddr,
	})

	httputil.JSON(w, http.StatusOK, map[string]string{
		"token":    token,
		"engine":   engine,
		"username": username,
	})
}

// LockManage handles POST /databases/manage/{token}/lock.
func (h *Handler) LockManage(w http.ResponseWriter, r *http.Request) {
	h.svc.CloseManage(manageTokenFromRequest(r))
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ManageDatabases handles GET /databases/manage/{token}/databases.
func (h *Handler) ManageDatabases(w http.ResponseWriter, r *http.Request) {
	names, err := h.svc.ManageDatabases(r.Context(), manageTokenFromRequest(r))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, names)
}

// ManageTables handles GET /databases/manage/{token}/tables?database=.
func (h *Handler) ManageTables(w http.ResponseWriter, r *http.Request) {
	tables, err := h.svc.ManageTables(r.Context(), manageTokenFromRequest(r), r.URL.Query().Get("database"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, tables)
}

// ManageStructure handles GET /databases/manage/{token}/structure?database=&table=.
func (h *Handler) ManageStructure(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	columns, err := h.svc.ManageStructure(r.Context(), manageTokenFromRequest(r), query.Get("database"), query.Get("table"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, columns)
}

// ManageSchemaDiagram handles GET /databases/manage/{token}/schema?database=.
func (h *Handler) ManageSchemaDiagram(w http.ResponseWriter, r *http.Request) {
	diagram, err := h.svc.SchemaDiagram(r.Context(), manageTokenFromRequest(r), r.URL.Query().Get("database"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, diagram)
}

// ManageRows handles GET /databases/manage/{token}/rows.
func (h *Handler) ManageRows(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	page, _ := strconv.Atoi(query.Get("page"))
	perPage, _ := strconv.Atoi(query.Get("per_page"))
	rows, err := h.svc.ManageRows(r.Context(), manageTokenFromRequest(r), query.Get("database"), query.Get("table"), RowsQuery{
		Page:    page,
		PerPage: perPage,
		Sort:    query.Get("sort"),
		Desc:    query.Get("dir") == "desc",
		Search:  query.Get("search"),
	})
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, rows)
}

// ManageQuery handles POST /databases/manage/{token}/query.
func (h *Handler) ManageQuery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database string `json:"database"`
		SQL      string `json:"sql"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	result, err := h.svc.ManageQuery(r.Context(), manageTokenFromRequest(r), req.Database, req.SQL)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, result)
}

// ManageDropTable handles POST /databases/manage/{token}/drop-table.
func (h *Handler) ManageDropTable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database string `json:"database"`
		Table    string `json:"table"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	if err := h.svc.ManageDropTable(r.Context(), manageTokenFromRequest(r), req.Database, req.Table); err != nil {
		httputil.HandleError(w, err)
		return
	}

	panelUser, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: panelUser.ID,
		Action: "db_manage_drop_table",
		Module: "dbmanager",
		Target: fmt.Sprintf("%s.%s", req.Database, req.Table),
		Detail: "dropped table via database manager",
		IP:     r.RemoteAddr,
	})
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ManageEmptyTable handles POST /databases/manage/{token}/empty-table.
func (h *Handler) ManageEmptyTable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database string `json:"database"`
		Table    string `json:"table"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}

	if err := h.svc.ManageEmptyTable(r.Context(), manageTokenFromRequest(r), req.Database, req.Table); err != nil {
		httputil.HandleError(w, err)
		return
	}

	panelUser, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: panelUser.ID,
		Action: "db_manage_empty_table",
		Module: "dbmanager",
		Target: fmt.Sprintf("%s.%s", req.Database, req.Table),
		Detail: "emptied table via database manager",
		IP:     r.RemoteAddr,
	})
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ManageRestore handles POST /databases/manage/{token}/restore. Expects a
// multipart form with a "database" field and a "file" field holding a plain
// or gzipped SQL dump; the dump replaces the current contents of the
// selected database using the management session's credentials.
func (h *Handler) ManageRestore(w http.ResponseWriter, r *http.Request) {
	limitBytes, limitLabel := h.restoreLimit(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, limitBytes)
	if err := r.ParseMultipartForm(restoreMultipartMemory); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			httputil.JSONError(w, http.StatusRequestEntityTooLarge,
				"RESTORE_FILE_TOO_LARGE", "restore file exceeds the "+limitLabel+" limit")
			return
		}
		httputil.JSONError(w, http.StatusBadRequest, "VALIDATION_ERROR", "could not read the uploaded file: "+err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httputil.JSONError(w, http.StatusBadRequest, "VALIDATION_ERROR", "missing dump file")
		return
	}
	defer file.Close()
	database := r.FormValue("database")

	if err := h.svc.ManageRestore(r.Context(), manageTokenFromRequest(r), database, file); err != nil {
		httputil.HandleError(w, err)
		return
	}

	panelUser, _ := auth.UserFromContext(r.Context())
	_ = h.audit.Log(r.Context(), audit.LogEntry{
		UserID: panelUser.ID,
		Action: "db_manage_restore",
		Module: "dbmanager",
		Target: database,
		Detail: "restored from " + header.Filename,
		IP:     r.RemoteAddr,
	})
	httputil.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ManageObjects handles GET /databases/manage/{token}/objects?database=.
func (h *Handler) ManageObjects(w http.ResponseWriter, r *http.Request) {
	objects, err := h.svc.ManageObjects(r.Context(), manageTokenFromRequest(r), r.URL.Query().Get("database"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, objects)
}

// ManageObjectDefinition handles GET /databases/manage/{token}/definition.
func (h *Handler) ManageObjectDefinition(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	definition, err := h.svc.ManageObjectDefinition(r.Context(), manageTokenFromRequest(r),
		query.Get("database"), query.Get("kind"), query.Get("name"))
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, map[string]string{"definition": definition})
}

// rowValuesRequest carries column names plus values (null = SQL NULL).
type rowValuesRequest struct {
	Columns []string  `json:"columns"`
	Values  []*string `json:"values"`
}

func (req rowValuesRequest) toRowValues() ManagedRowValues {
	return ManagedRowValues{Columns: req.Columns, Values: req.Values}
}

// ManageInsertRow handles POST /databases/manage/{token}/insert-row.
func (h *Handler) ManageInsertRow(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database string           `json:"database"`
		Table    string           `json:"table"`
		Columns  []string         `json:"columns"`
		Values   []*string        `json:"values"`
		Row      rowValuesRequest `json:"-"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	result, err := h.svc.ManageInsertRow(r.Context(), manageTokenFromRequest(r), req.Database, req.Table,
		ManagedRowValues{Columns: req.Columns, Values: req.Values})
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, result)
}

// ManageUpdateRow handles POST /databases/manage/{token}/update-row.
func (h *Handler) ManageUpdateRow(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database string           `json:"database"`
		Table    string           `json:"table"`
		Keys     rowValuesRequest `json:"keys"`
		Set      rowValuesRequest `json:"set"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	result, err := h.svc.ManageUpdateRow(r.Context(), manageTokenFromRequest(r), req.Database, req.Table,
		req.Keys.toRowValues(), req.Set.toRowValues())
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, result)
}

// ManageDeleteRow handles POST /databases/manage/{token}/delete-row.
func (h *Handler) ManageDeleteRow(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database string           `json:"database"`
		Table    string           `json:"table"`
		Keys     rowValuesRequest `json:"keys"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	result, err := h.svc.ManageDeleteRow(r.Context(), manageTokenFromRequest(r), req.Database, req.Table, req.Keys.toRowValues())
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, result)
}

// ManageAddColumn handles POST /databases/manage/{token}/add-column.
func (h *Handler) ManageAddColumn(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database string            `json:"database"`
		Table    string            `json:"table"`
		Spec     ManagedColumnSpec `json:"spec"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	result, err := h.svc.ManageAddColumn(r.Context(), manageTokenFromRequest(r), req.Database, req.Table, req.Spec)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, result)
}

// ManageDropColumn handles POST /databases/manage/{token}/drop-column.
func (h *Handler) ManageDropColumn(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database string `json:"database"`
		Table    string `json:"table"`
		Column   string `json:"column"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	result, err := h.svc.ManageDropColumn(r.Context(), manageTokenFromRequest(r), req.Database, req.Table, req.Column)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, result)
}

// ManageModifyColumn handles POST /databases/manage/{token}/modify-column.
func (h *Handler) ManageModifyColumn(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database string            `json:"database"`
		Table    string            `json:"table"`
		Original string            `json:"original"`
		Spec     ManagedColumnSpec `json:"spec"`
	}
	if err := httputil.DecodeJSON(r, &req); err != nil {
		httputil.HandleError(w, err)
		return
	}
	result, err := h.svc.ManageModifyColumn(r.Context(), manageTokenFromRequest(r), req.Database, req.Table, req.Original, req.Spec)
	if err != nil {
		httputil.HandleError(w, err)
		return
	}
	httputil.JSON(w, http.StatusOK, result)
}
