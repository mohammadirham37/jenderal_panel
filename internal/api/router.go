package api

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/mohammadirham37/jenderal_panel/internal/alert"
	"github.com/mohammadirham37/jenderal_panel/internal/apprestart"
	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/auth"
	"github.com/mohammadirham37/jenderal_panel/internal/backup"
	"github.com/mohammadirham37/jenderal_panel/internal/cloudflared"
	"github.com/mohammadirham37/jenderal_panel/internal/cron"
	"github.com/mohammadirham37/jenderal_panel/internal/dbconfig"
	"github.com/mohammadirham37/jenderal_panel/internal/dbmanager"
	"github.com/mohammadirham37/jenderal_panel/internal/depaudit"
	"github.com/mohammadirham37/jenderal_panel/internal/dependency"
	"github.com/mohammadirham37/jenderal_panel/internal/deployment"
	"github.com/mohammadirham37/jenderal_panel/internal/diskusage"
	"github.com/mohammadirham37/jenderal_panel/internal/docker"
	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/fail2ban"
	"github.com/mohammadirham37/jenderal_panel/internal/filemanager"
	"github.com/mohammadirham37/jenderal_panel/internal/firewall"
	"github.com/mohammadirham37/jenderal_panel/internal/frankenphp"
	"github.com/mohammadirham37/jenderal_panel/internal/goruntime"
	"github.com/mohammadirham37/jenderal_panel/internal/malware"
	"github.com/mohammadirham37/jenderal_panel/internal/nginx"
	"github.com/mohammadirham37/jenderal_panel/internal/nodejs"
	"github.com/mohammadirham37/jenderal_panel/internal/notification"
	"github.com/mohammadirham37/jenderal_panel/internal/paneldomain"
	"github.com/mohammadirham37/jenderal_panel/internal/php"
	"github.com/mohammadirham37/jenderal_panel/internal/process"
	"github.com/mohammadirham37/jenderal_panel/internal/queue"
	"github.com/mohammadirham37/jenderal_panel/internal/releaseupgrade"
	"github.com/mohammadirham37/jenderal_panel/internal/runtimebin"
	"github.com/mohammadirham37/jenderal_panel/internal/security"
	"github.com/mohammadirham37/jenderal_panel/internal/service"
	"github.com/mohammadirham37/jenderal_panel/internal/settings"
	"github.com/mohammadirham37/jenderal_panel/internal/sshaccount"
	"github.com/mohammadirham37/jenderal_panel/internal/sshserver"
	"github.com/mohammadirham37/jenderal_panel/internal/ssl"
	"github.com/mohammadirham37/jenderal_panel/internal/supervisor"
	"github.com/mohammadirham37/jenderal_panel/internal/system"
	"github.com/mohammadirham37/jenderal_panel/internal/taskrunner"
	"github.com/mohammadirham37/jenderal_panel/internal/terminal"
	"github.com/mohammadirham37/jenderal_panel/internal/trafficguard"
	"github.com/mohammadirham37/jenderal_panel/internal/update"
	"github.com/mohammadirham37/jenderal_panel/internal/user"
	"github.com/mohammadirham37/jenderal_panel/internal/waf"
	"github.com/mohammadirham37/jenderal_panel/internal/website"
	"github.com/mohammadirham37/jenderal_panel/internal/websitestaging"
)

type Dependencies struct {
	DB              *sql.DB
	Logger          *slog.Logger
	AuthSvc         *auth.Service
	RBAC            *auth.RBAC
	AuditSvc        *audit.Service
	SystemInfo      *system.Info
	Metrics         *system.MetricsCollector
	DiskUsageSvc    *diskusage.Service
	StagingSvc      *websitestaging.Service
	ServiceMgr      service.ServiceManager
	SettingsSvc     *settings.Service
	NginxSvc        *nginx.Service
	FirewallSvc     *firewall.Service
	ProcessSvc      *process.Service
	LogSvc          *system.LogService
	WebsiteSvc      *website.Service
	PHPSvc          *php.Service
	SSLSvc          *ssl.Service
	DeploymentSvc   *deployment.Service
	DependencySvc   *dependency.Service
	CronSvc         *cron.Service
	DBConfigSvc     *dbconfig.Service
	QueueSvc        *queue.Service
	NodeSvc         *nodejs.Service
	DBManagerSvc    *dbmanager.Service
	DockerSvc       *docker.Service
	BackupSvc       *backup.Service
	AlertSvc        *alert.Service
	NotifSvc        *notification.Service
	FileManagerSvc  *filemanager.Service
	UpdateSvc       *update.Service
	ReleaseUpgrade  *releaseupgrade.Service
	DepAudit        *depaudit.Service
	Exec            executor.CommandExecutor
	Tasks           *taskrunner.Runner
	SecuritySvc     *security.Service
	SecurityEvents  *security.EventService
	WAFSvc          *waf.Service
	Fail2banSvc     *fail2ban.Service
	MalwareSvc      *malware.Service
	MalwareRepo     *malware.Repository
	PanelDomainSvc  *paneldomain.Service
	AppRestartSvc   *apprestart.Service
	RuntimeBinSvc   *runtimebin.Service
	TrafficGuardSvc *trafficguard.Service
	SecuritySetup   *security.SetupService
	SSHAccountSvc   *sshaccount.Service
	SSHServerSvc    *sshserver.Service
	FrankenphpSvc   *frankenphp.Service
	CloudflaredSvc  *cloudflared.Service
	SupervisorSvc   *supervisor.Service
	GoRuntimeSvc    *goruntime.Service
	StaticHandler   http.Handler
}

func NewRouter(deps Dependencies) http.Handler {
	r := chi.NewRouter()

	// Global middleware
	r.Use(SafeRealIP)
	r.Use(RequestIDMiddleware)
	r.Use(RecovererMiddleware)
	r.Use(LoggingMiddleware(deps.Logger))
	r.Use(SecurityHeaders)

	// Handlers
	authHandler := auth.NewHandler(deps.AuthSvc, deps.RBAC, deps.AuditSvc)
	authHandler.SetNotifier(deps.NotifSvc)
	systemHandler := system.NewHandler(deps.SystemInfo, deps.Metrics, deps.AuditSvc, deps.LogSvc)
	serviceHandler := service.NewHandler(deps.ServiceMgr, deps.AuditSvc)
	dependencyHandler := dependency.NewHandler(deps.DependencySvc, deps.AuditSvc, deps.Tasks)
	userHandler := user.NewHandler(deps.AuthSvc, deps.RBAC, deps.AuditSvc, deps.SSHAccountSvc)
	auditHandler := audit.NewHandler(deps.AuditSvc)
	settingsHandler := settings.NewHandler(deps.SettingsSvc)
	nginxHandler := nginx.NewHandler(deps.NginxSvc, deps.AuditSvc)
	firewallHandler := firewall.NewHandler(deps.FirewallSvc, deps.AuditSvc)
	processHandler := process.NewHandler(deps.ProcessSvc, deps.AuditSvc)
	diskUsageHandler := diskusage.NewHandler(deps.DiskUsageSvc, deps.AuditSvc, deps.Tasks)
	stagingHandler := websitestaging.NewHandler(deps.StagingSvc)
	websiteHandler := website.NewHandler(deps.WebsiteSvc, deps.AuditSvc, deps.Tasks)
	websiteHandler.SetSSHAccounts(deps.SSHAccountSvc)
	sshKeyHandler := sshaccount.NewHandler(deps.SSHAccountSvc)
	sshPortHandler := sshserver.NewHandler(deps.SSHServerSvc)
	frankenphpHandler := frankenphp.NewHandler(deps.FrankenphpSvc)
	cloudflaredHandler := cloudflared.NewHandler(deps.CloudflaredSvc, deps.Tasks, deps.AuditSvc)
	supervisorHandler := supervisor.NewHandler(deps.SupervisorSvc, deps.AuditSvc)
	goRuntimeHandler := goruntime.NewHandler(deps.GoRuntimeSvc)
	phpHandler := php.NewHandler(deps.PHPSvc, deps.AuditSvc, deps.Tasks)
	sslHandler := ssl.NewHandler(deps.SSLSvc, deps.AuditSvc)
	deployHandler := deployment.NewHandler(deps.DeploymentSvc, deps.AuditSvc)
	cronHandler := cron.NewHandler(deps.CronSvc, deps.AuditSvc)
	dbConfigHandler := dbconfig.NewHandler(deps.DBConfigSvc, deps.AuditSvc)
	queueHandler := queue.NewHandler(deps.QueueSvc, deps.AuditSvc)
	nodeHandler := nodejs.NewHandler(deps.NodeSvc, deps.AuditSvc, deps.Tasks)
	taskHandler := taskrunner.NewHandler(deps.Tasks)
	dbHandler := dbmanager.NewHandler(deps.DBManagerSvc, deps.AuditSvc, deps.Tasks, deps.SettingsSvc)
	dbHandler.SetRestoreLimitNotifier(deps.PanelDomainSvc.RefreshVhost)
	dockerHandler := docker.NewHandler(deps.DockerSvc, deps.AuditSvc, deps.Tasks)
	backupHandler := backup.NewHandler(deps.BackupSvc, deps.AuditSvc)
	alertHandler := alert.NewHandler(deps.AlertSvc, deps.AuditSvc)
	notifHandler := notification.NewHandler(deps.NotifSvc, deps.AuditSvc)
	fileHandler := filemanager.NewHandler(deps.FileManagerSvc, deps.DB, deps.AuditSvc)
	terminalHandler := terminal.NewHandler(deps.Exec, deps.AuditSvc)
	updateHandler := update.NewHandler(deps.UpdateSvc, deps.AuditSvc)
	releaseUpgradeHandler := releaseupgrade.NewHandler(deps.ReleaseUpgrade, deps.AuditSvc)
	depAuditHandler := depaudit.NewHandler(deps.DepAudit, deps.AuditSvc)
	securityHandler := security.NewHandler(deps.SecuritySvc, deps.SecurityEvents, deps.AuditSvc)
	securityHandler.SetSetupService(deps.SecuritySetup, deps.Tasks)
	wafHandler := waf.NewHandler(deps.WAFSvc, deps.AuditSvc, deps.Tasks)
	if deps.WebsiteSvc != nil {
		wafHandler.SetSiteErrorLogResolver(func(ctx context.Context, websiteID string) (string, error) {
			site, err := deps.WebsiteSvc.Get(ctx, websiteID)
			if err != nil {
				return "", err
			}
			return "/home/" + site.WebUser + "/logs/error.log", nil
		})
	}
	fail2banHandler := fail2ban.NewHandler(deps.Fail2banSvc, deps.Tasks, deps.AuditSvc, deps.SecurityEvents)
	malwareHandler := malware.NewHandler(deps.MalwareSvc, deps.MalwareRepo, deps.Tasks, deps.AuditSvc)
	trafficHandler := trafficguard.NewHandler(deps.TrafficGuardSvc, deps.Tasks, deps.AuditSvc)
	panelDomainHandler := paneldomain.NewHandler(deps.PanelDomainSvc)
	appRestartHandler := apprestart.NewHandler(deps.AppRestartSvc, deps.AuditSvc)
	runtimeBinHandler := runtimebin.NewHandler(deps.RuntimeBinSvc)

	// API routes
	r.Route("/api/v1", func(r chi.Router) {
		// Public
		r.Post("/auth/login", authHandler.Login)
		r.Get("/auth/captcha", authHandler.Captcha)
		// Token-authenticated app restart for deploy scripts.
		r.Post("/websites/{id}/app/restart-hook", appRestartHandler.Hook)
		// Git host push webhook (token or HMAC signature authenticated).
		r.Post("/websites/{id}/deploy-webhook", deployHandler.Webhook)

		// Authenticated
		r.Group(func(r chi.Router) {
			r.Use(auth.SessionMiddleware(deps.AuthSvc))
			r.Use(auth.CSRFMiddleware)
			r.Use(deps.ScopeMiddleware)

			r.Post("/auth/logout", authHandler.Logout)
			r.Post("/auth/impersonate/stop", authHandler.StopImpersonation)
			r.Get("/auth/me", authHandler.Me)
			r.Get("/auth/sessions", authHandler.ListSessions)
			r.Delete("/auth/sessions/{sessionID}", authHandler.RevokeSession)

			// Dashboard
			r.Get("/dashboard", systemHandler.Dashboard)
			r.Get("/dashboard/metrics", systemHandler.DashboardMetrics)

			// Server
			r.Get("/server/info", systemHandler.GetInfo)
			r.With(auth.RequirePermission(deps.RBAC, "server.reboot")).
				Post("/server/reboot", systemHandler.Reboot)
			r.With(auth.RequirePermission(deps.RBAC, "server.hostname")).
				Post("/server/hostname", systemHandler.SetHostname)
			r.With(auth.RequirePermission(deps.RBAC, "server.timezone")).
				Post("/server/timezone", systemHandler.SetTimezone)

			// Disk usage & cleanup
			r.With(auth.RequirePermission(deps.RBAC, "disk.view")).
				Get("/disk/usage", diskUsageHandler.Overview)
			r.With(auth.RequirePermission(deps.RBAC, "disk.view")).
				Get("/disk/largest-files", diskUsageHandler.LargestFiles)
			r.With(auth.RequirePermission(deps.RBAC, "disk.view")).
				Post("/disk/plan", diskUsageHandler.PlanCleanup)
			r.With(auth.RequirePermission(deps.RBAC, "disk.manage")).
				Post("/disk/cleanup", diskUsageHandler.RunCleanup)
			r.With(auth.RequirePermission(deps.RBAC, "disk.manage")).
				Post("/disk/panel-data/compact", diskUsageHandler.CompactPanelData)
			r.With(auth.RequirePermission(deps.RBAC, "disk.manage")).
				Post("/disk/files/release", diskUsageHandler.ReleaseFile)
			// Folder-level breakdown of one website's home; the scope
			// middleware enforces ownership for /websites/{id}/... patterns.
			r.With(auth.RequirePermission(deps.RBAC, "disk.view")).
				Get("/websites/{id}/disk-usage", diskUsageHandler.WebsiteBreakdown)

			// Services
			r.With(auth.RequirePermission(deps.RBAC, "services.view")).
				Get("/services", serviceHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "services.view")).
				Get("/services/dependencies", dependencyHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "services.manage")).
				Post("/services/composer/install", dependencyHandler.InstallComposer)
			r.With(auth.RequirePermission(deps.RBAC, "services.manage")).
				Post("/services/composer/update", dependencyHandler.UpdateComposer)
			r.With(auth.RequirePermission(deps.RBAC, "services.manage")).
				Post("/services/{name}/start", serviceHandler.Start)
			r.With(auth.RequirePermission(deps.RBAC, "services.manage")).
				Post("/services/{name}/stop", serviceHandler.Stop)
			r.With(auth.RequirePermission(deps.RBAC, "services.manage")).
				Post("/services/{name}/restart", serviceHandler.Restart)
			r.With(auth.RequirePermission(deps.RBAC, "services.manage")).
				Post("/services/{name}/reload", serviceHandler.Reload)

			// Users
			r.With(auth.RequirePermission(deps.RBAC, "users.view")).
				Get("/users", userHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "users.create")).
				Post("/users", userHandler.Create)
			r.With(auth.RequirePermission(deps.RBAC, "users.view")).
				Get("/users/{id}", userHandler.Get)
			r.With(auth.RequirePermission(deps.RBAC, "users.update")).
				Put("/users/{id}", userHandler.Update)
			r.With(auth.RequirePermission(deps.RBAC, "users.update")).
				Put("/users/{id}/password", userHandler.UpdatePassword)
			r.With(auth.RequirePermission(deps.RBAC, "users.delete")).
				Delete("/users/{id}", userHandler.Delete)
			r.With(auth.RequirePermission(deps.RBAC, "users.impersonate")).
				Post("/users/{id}/login-as", userHandler.LoginAs)

			// SSH keys (admin manages any user's keys)
			r.With(auth.RequirePermission(deps.RBAC, "users.view")).
				Get("/users/{id}/ssh-keys", sshKeyHandler.ListUserKeys)
			r.With(auth.RequirePermission(deps.RBAC, "users.update")).
				Post("/users/{id}/ssh-keys", sshKeyHandler.AddUserKey)
			r.With(auth.RequirePermission(deps.RBAC, "users.update")).
				Delete("/users/{id}/ssh-keys/{keyID}", sshKeyHandler.DeleteUserKey)

			// Self-service SSH keys
			r.Get("/profile/ssh-keys", sshKeyHandler.ListOwnKeys)
			r.Post("/profile/ssh-keys", sshKeyHandler.AddOwnKey)
			r.Delete("/profile/ssh-keys/{keyID}", sshKeyHandler.DeleteOwnKey)

			// SSH port management (server-wide, admin only)
			r.With(auth.RequirePermission(deps.RBAC, "ssh.view")).
				Get("/ssh/port", sshPortHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "ssh.manage")).
				Post("/ssh/port/change", sshPortHandler.BeginChange)
			r.With(auth.RequirePermission(deps.RBAC, "ssh.manage")).
				Post("/ssh/port/change/finalize", sshPortHandler.Finalize)
			r.With(auth.RequirePermission(deps.RBAC, "ssh.manage")).
				Delete("/ssh/port/change", sshPortHandler.Cancel)
			r.With(auth.RequirePermission(deps.RBAC, "ssh.manage")).
				Post("/ssh/port/reapply", sshPortHandler.Reapply)

			// FrankenPHP (server-wide runtime for Laravel Octane)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/frankenphp", frankenphpHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "services.manage")).
				Post("/frankenphp/install", frankenphpHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "services.view")).
				Get("/goruntime", goRuntimeHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "services.manage")).
				Post("/goruntime/install", goRuntimeHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "services.view")).
				Get("/runtimes", runtimeBinHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "services.manage")).
				Post("/runtimes/{runtime}/install", runtimeBinHandler.Install)

			// Cloudflare Tunnel connector (server-wide, admin only)
			r.With(auth.RequirePermission(deps.RBAC, "tunnel.view")).
				Get("/cloudflared", cloudflaredHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "tunnel.manage")).
				Post("/cloudflared/install", cloudflaredHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "tunnel.manage")).
				Post("/cloudflared/connect", cloudflaredHandler.Connect)
			r.With(auth.RequirePermission(deps.RBAC, "tunnel.manage")).
				Post("/cloudflared/disconnect", cloudflaredHandler.Disconnect)
			r.With(auth.RequirePermission(deps.RBAC, "tunnel.manage")).
				Post("/cloudflared/restart", cloudflaredHandler.Restart)
			r.With(auth.RequirePermission(deps.RBAC, "tunnel.view")).
				Get("/cloudflared/logs", cloudflaredHandler.Logs)

			// Supervisor processes (server-wide, admin only)
			r.With(auth.RequirePermission(deps.RBAC, "supervisor.view")).
				Get("/supervisor", supervisorHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "supervisor.manage")).
				Post("/supervisor", supervisorHandler.Create)
			r.With(auth.RequirePermission(deps.RBAC, "supervisor.view")).
				Get("/supervisor/{id}/logs", supervisorHandler.Logs)
			r.With(auth.RequirePermission(deps.RBAC, "supervisor.manage")).
				Put("/supervisor/{id}", supervisorHandler.Update)
			r.With(auth.RequirePermission(deps.RBAC, "supervisor.manage")).
				Delete("/supervisor/{id}", supervisorHandler.Delete)
			r.With(auth.RequirePermission(deps.RBAC, "supervisor.manage")).
				Post("/supervisor/{id}/{action}", supervisorHandler.Action)

			// Panel domain (admin)
			r.With(auth.RequirePermission(deps.RBAC, "settings.view")).
				Get("/panel-domain", panelDomainHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "settings.update")).
				Post("/panel-domain/setup", panelDomainHandler.Setup)
			r.With(auth.RequirePermission(deps.RBAC, "settings.update")).
				Post("/panel-domain/renew", panelDomainHandler.Renew)
			r.With(auth.RequirePermission(deps.RBAC, "settings.update")).
				Post("/panel-domain/disable", panelDomainHandler.Disable)

			// Audit logs
			r.With(auth.RequirePermission(deps.RBAC, "audit.view")).
				Get("/audit-logs", auditHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "audit.view")).
				Get("/audit-logs/modules", auditHandler.Modules)

			// Settings
			r.With(auth.RequirePermission(deps.RBAC, "settings.view")).
				Get("/settings", settingsHandler.Get)
			r.With(auth.RequirePermission(deps.RBAC, "settings.update")).
				Put("/settings", settingsHandler.Update)

			// Nginx
			r.With(auth.RequirePermission(deps.RBAC, "nginx.view")).
				Get("/nginx/status", nginxHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Post("/nginx/install", nginxHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Post("/nginx/start", nginxHandler.Start)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Post("/nginx/stop", nginxHandler.Stop)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Post("/nginx/restart", nginxHandler.Restart)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Post("/nginx/reload", nginxHandler.Reload)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Post("/nginx/fix-port-conflict", nginxHandler.FixPortConflict)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Post("/nginx/test", nginxHandler.TestConfig)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.view")).
				Get("/nginx/config", nginxHandler.GetConfig)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.config")).
				Put("/nginx/config", nginxHandler.SaveConfig)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.view")).
				Get("/nginx/sites", nginxHandler.ListSites)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.view")).
				Get("/nginx/sites/{name}", nginxHandler.GetSiteConfig)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.config")).
				Put("/nginx/sites/{name}", nginxHandler.SaveSiteConfig)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Post("/nginx/sites/{name}/enable", nginxHandler.EnableSite)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Post("/nginx/sites/{name}/disable", nginxHandler.DisableSite)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.manage")).
				Delete("/nginx/sites/{name}", nginxHandler.DeleteSite)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.view")).
				Get("/nginx/logs/access", nginxHandler.AccessLog)
			r.With(auth.RequirePermission(deps.RBAC, "nginx.view")).
				Get("/nginx/logs/error", nginxHandler.ErrorLog)

			// Firewall
			r.With(auth.RequirePermission(deps.RBAC, "firewall.view")).
				Get("/firewall/status", firewallHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "firewall.manage")).
				Post("/firewall/enable", firewallHandler.Enable)
			r.With(auth.RequirePermission(deps.RBAC, "firewall.manage")).
				Post("/firewall/disable", firewallHandler.Disable)
			r.With(auth.RequirePermission(deps.RBAC, "firewall.view")).
				Get("/firewall/rules", firewallHandler.ListRules)
			r.With(auth.RequirePermission(deps.RBAC, "firewall.manage")).
				Post("/firewall/rules", firewallHandler.AddRule)
			r.With(auth.RequirePermission(deps.RBAC, "firewall.manage")).
				Delete("/firewall/rules/{number}", firewallHandler.DeleteRule)

			// Processes
			r.With(auth.RequirePermission(deps.RBAC, "processes.view")).
				Get("/processes", processHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "processes.kill")).
				Post("/processes/{pid}/kill", processHandler.Kill)

			// Logs
			r.With(auth.RequirePermission(deps.RBAC, "logs.view")).
				Get("/logs", systemHandler.ReadLog)

			// Websites
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/options", websiteHandler.Options)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites", websiteHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/sizes", diskUsageHandler.WebsiteSizes)
			r.With(auth.RequirePermission(deps.RBAC, "websites.create")).
				Post("/websites", websiteHandler.Create)
			// Fleet-wide maintenance: admin role only.
			r.With(auth.RequireRole(deps.RBAC, "admin")).
				Post("/websites/repair-all", websiteHandler.RepairAll)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}", websiteHandler.Get)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}", websiteHandler.Update)
			r.With(auth.RequirePermission(deps.RBAC, "websites.delete")).
				Delete("/websites/{id}", websiteHandler.Delete)
			r.With(auth.RequirePermission(deps.RBAC, "websites.suspend")).
				Post("/websites/{id}/suspend", websiteHandler.Suspend)
			r.With(auth.RequirePermission(deps.RBAC, "websites.create")).
				Post("/websites/{id}/staging", stagingHandler.Create)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/staging", stagingHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/enable", websiteHandler.Enable)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/retry", websiteHandler.Retry)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/repair-laravel", websiteHandler.RepairLaravel)
			r.With(auth.RequirePermission(deps.RBAC, "users.update")).
				Post("/websites/{id}/owner", websiteHandler.TransferOwnership)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/config", websiteHandler.GetConfig)
			// The raw vhost is loaded by the root nginx master, so editing it
			// is reserved for admins; owners change their site through the
			// template, proxy, and HTTPS settings below.
			r.With(auth.RequireRole(deps.RBAC, "admin")).
				Put("/websites/{id}/config", websiteHandler.SaveConfig)
			// Owners edit their site's nginx through validated custom rules
			// (allowlisted directives, paths confined to the site).
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/nginx-custom", websiteHandler.GetCustomRules)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/nginx-custom", websiteHandler.SaveCustomRules)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/nginx-profile", websiteHandler.SetNginxProfile)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/stack", websiteHandler.ChangeStack)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/proxy", websiteHandler.SetProxy)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/force-https", websiteHandler.SetForceHTTPS)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/bandwidth", websiteHandler.Bandwidth)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/logs/access", websiteHandler.AccessLog)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/logs/error", websiteHandler.ErrorLog)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/logs/files", websiteHandler.LogFiles)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/logs/clear", websiteHandler.ClearLogs)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/domain", websiteHandler.ChangeDomain)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/domains", websiteHandler.AddDomain)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Delete("/websites/{id}/domains/{did}", websiteHandler.RemoveDomain)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/deploy-key", websiteHandler.GenerateDeployKey)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/deploy-key", websiteHandler.GetDeployKey)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Delete("/websites/{id}/deploy-key", websiteHandler.DeleteDeployKey)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/command-presets", websiteHandler.GetCommandPresets)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/env", websiteHandler.GetEnv)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/env", websiteHandler.UpdateEnv)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/run-command", websiteHandler.RunCommand)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/upload-deploy", websiteHandler.UploadDeploy)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/repair-ssh-access", websiteHandler.RepairSSHAccess)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/repair-layout", websiteHandler.RepairLayout)

			// Laravel Octane (website-scoped; ownership handled by the scope
			// middleware)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/octane", websiteHandler.OctaneStatus)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/octane/enable", websiteHandler.OctaneEnable)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/octane/disable", websiteHandler.OctaneDisable)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/octane/start", websiteHandler.OctaneStart)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/octane/reload", websiteHandler.OctaneReload)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/octane/{action}", websiteHandler.OctaneAction)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/octane/workers", websiteHandler.OctaneWorkers)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/logs/octane", websiteHandler.OctaneLog)

			// Per-site PHP settings (.user.ini)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/php-settings", websiteHandler.GetPhpSettings)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/php-settings", websiteHandler.SavePhpSettings)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/fpm-pool", websiteHandler.GetFPMPool)
			// Dependency CVE report of one website (scope middleware
			// limits it to the site's owner).
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/dependencies", depAuditHandler.WebsiteReport)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/fpm-pool", websiteHandler.SaveFPMPool)

			// Website health check (website-scoped; ownership handled by the
			// scope middleware)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/health", websiteHandler.GetHealthCheck)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/health", websiteHandler.SaveHealthCheck)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/health/check", websiteHandler.CheckHealthNow)

			// Serving diagnostics: explain 404/403 answers and repair the
			// nginx worker's filesystem access.
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Post("/websites/{id}/diagnose", websiteHandler.Diagnose)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/repair-serving", websiteHandler.RepairServing)

			// App service (node; website-scoped, ownership via scope
			// middleware)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/app", websiteHandler.GetAppService)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/app", websiteHandler.SaveAppService)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/app/auto-build", websiteHandler.SetAppAutoBuild)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/app/go-cache", websiteHandler.GoCacheSize)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/app/go-cache/clear", websiteHandler.ClearGoCache)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/app/{action}", websiteHandler.AppAction)
			// Restart the app outside the panel: SSH sudo rule + token.
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/app/restart-access", appRestartHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/app/restart-access", appRestartHandler.SetSSH)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/app/restart-token", appRestartHandler.GenerateToken)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Delete("/websites/{id}/app/restart-token", appRestartHandler.RevokeToken)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/benchmark", websiteHandler.Benchmark)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/app/build", websiteHandler.AppBuild)

			// Node.js runtime (website-scoped; ownership handled by the
			// scope middleware, so website-level permissions are enough here)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/nodejs-runtime", nodeHandler.WebsiteRuntime)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/nodejs-runtime", nodeHandler.ChangeWebsiteRuntime)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Delete("/websites/{id}/nodejs-runtime", nodeHandler.RemoveWebsiteRuntime)

			// WordPress toolkit (website-scoped; ownership handled by the
			// scope middleware)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/wp", websiteHandler.WpStatus)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/wp/{action}", websiteHandler.WpAction)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/wp/detect", websiteHandler.WpDetect)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/wp/hardening", websiteHandler.WpHardening)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/wp/hardening", websiteHandler.ApplyWpHardening)

			// PHP
			r.With(auth.RequirePermission(deps.RBAC, "php.view")).
				Get("/php", phpHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/{version}/install", phpHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/{version}/reinstall", phpHandler.Reinstall)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/{version}/uninstall", phpHandler.Uninstall)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/{version}/restart", phpHandler.Restart)
			r.With(auth.RequirePermission(deps.RBAC, "php.view")).
				Get("/php/updates", phpHandler.Updates)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/updates/refresh", phpHandler.RefreshUpdates)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/updates/upgrade", phpHandler.UpgradeAll)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/{version}/upgrade", phpHandler.Upgrade)
			r.With(auth.RequirePermission(deps.RBAC, "php.view")).
				Get("/php/cli-default", phpHandler.CLIDefault)
			r.With(auth.RequireRole(deps.RBAC, "admin"), auth.RequirePermission(deps.RBAC, "php.manage")).
				Put("/php/cli-default", phpHandler.SetCLIDefault)
			r.With(auth.RequirePermission(deps.RBAC, "php.view")).
				Get("/php/{version}/config", phpHandler.GetConfig)
			r.With(auth.RequirePermission(deps.RBAC, "php.config")).
				Put("/php/{version}/config", phpHandler.SaveConfig)

			// PHP extensions (per-version enable/disable/install)
			r.With(auth.RequirePermission(deps.RBAC, "php.view")).
				Get("/php/{version}/extensions", phpHandler.Extensions)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/{version}/extensions/{ext}/enable", phpHandler.EnableExtension)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/{version}/extensions/{ext}/disable", phpHandler.DisableExtension)
			r.With(auth.RequirePermission(deps.RBAC, "php.manage")).
				Post("/php/{version}/extensions/{ext}/install", phpHandler.InstallExtension)

			// SSL
			// SSL (website-scoped; ownership handled by the scope middleware,
			// so website-level permissions are enough here)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/ssl", sslHandler.ListForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/hsts", sslHandler.GetHSTS)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/hsts", sslHandler.SetHSTS)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/ssl/issue", sslHandler.IssueForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/ssl/custom", sslHandler.InstallCustomForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/ssl/{certId}", sslHandler.GetForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/ssl/{certId}", sslHandler.UpdateForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/ssl/{certId}/renew", sslHandler.RenewForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/ssl/{certId}/revoke", sslHandler.RevokeForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.delete")).
				Delete("/websites/{id}/ssl/{certId}", sslHandler.DeleteForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "ssl.manage")).
				Post("/ssl/issue", sslHandler.Issue)
			r.With(auth.RequirePermission(deps.RBAC, "ssl.manage")).
				Post("/ssl/custom", sslHandler.InstallCustom)
			r.With(auth.RequirePermission(deps.RBAC, "ssl.view")).
				Get("/ssl", sslHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "ssl.view")).
				Get("/ssl/{id}", sslHandler.Get)
			r.With(auth.RequirePermission(deps.RBAC, "ssl.manage")).
				Put("/ssl/{id}", sslHandler.Update)
			r.With(auth.RequirePermission(deps.RBAC, "ssl.manage")).
				Post("/ssl/{id}/renew", sslHandler.Renew)
			r.With(auth.RequirePermission(deps.RBAC, "ssl.manage")).
				Post("/ssl/{id}/revoke", sslHandler.Revoke)
			r.With(auth.RequirePermission(deps.RBAC, "ssl.manage")).
				Delete("/ssl/{id}", sslHandler.Delete)

			// Deployments
			r.With(auth.RequirePermission(deps.RBAC, "deployments.deploy")).
				Post("/websites/{id}/deploy", deployHandler.Deploy)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/deploy-webhook", websiteHandler.ConfigureDeployWebhook)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Delete("/websites/{id}/deploy-webhook", websiteHandler.DisableDeployWebhook)
			r.With(auth.RequirePermission(deps.RBAC, "deployments.view")).
				Get("/websites/{id}/deployments", deployHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "deployments.view")).
				Get("/deployments/{id}", deployHandler.Get)
			r.With(auth.RequirePermission(deps.RBAC, "deployments.deploy")).
				Post("/deployments/{id}/cancel", deployHandler.Cancel)
			r.With(auth.RequirePermission(deps.RBAC, "deployments.deploy")).
				Delete("/deployments/{id}", deployHandler.Delete)

			// Cron Jobs
			// Cron jobs (website-scoped; ownership handled by the scope
			// middleware, so website-level permissions are enough here)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/cron-jobs", cronHandler.ListForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/cron-jobs", cronHandler.CreateForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/websites/{id}/cron-jobs/{jobId}", cronHandler.UpdateForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Delete("/websites/{id}/cron-jobs/{jobId}", cronHandler.DeleteForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/cron-jobs/{jobId}/enable", cronHandler.EnableForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/cron-jobs/{jobId}/disable", cronHandler.DisableForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/cron-jobs/{jobId}/test", cronHandler.TestForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "cron.view")).
				Get("/cron-jobs", cronHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "cron.manage")).
				Post("/cron-jobs", cronHandler.Create)
			r.With(auth.RequirePermission(deps.RBAC, "cron.view")).
				Get("/cron-jobs/{id}", cronHandler.Get)
			r.With(auth.RequirePermission(deps.RBAC, "cron.manage")).
				Put("/cron-jobs/{id}", cronHandler.Update)
			r.With(auth.RequirePermission(deps.RBAC, "cron.manage")).
				Delete("/cron-jobs/{id}", cronHandler.Delete)
			r.With(auth.RequirePermission(deps.RBAC, "cron.manage")).
				Post("/cron-jobs/{id}/enable", cronHandler.Enable)
			r.With(auth.RequirePermission(deps.RBAC, "cron.manage")).
				Post("/cron-jobs/{id}/disable", cronHandler.Disable)
			r.With(auth.RequirePermission(deps.RBAC, "cron.manage")).
				Post("/cron-jobs/{id}/test", cronHandler.Test)

			// Queue Workers (website-scoped; ownership handled by the scope
			// middleware, so website-level permissions are enough here)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/queue-workers", queueHandler.ListForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/queue-workers", queueHandler.CreateForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/queue-workers/{workerId}/start", queueHandler.StartForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/queue-workers/{workerId}/stop", queueHandler.StopForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Post("/websites/{id}/queue-workers/{workerId}/restart", queueHandler.RestartForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Delete("/websites/{id}/queue-workers/{workerId}", queueHandler.DeleteForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/queue-workers/{workerId}/status", queueHandler.StatusForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/queue-workers/{workerId}/logs", queueHandler.LogsForWebsite)
			r.With(auth.RequirePermission(deps.RBAC, "queue.view")).
				Get("/queue-workers", queueHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "queue.manage")).
				Post("/queue-workers", queueHandler.Create)
			r.With(auth.RequirePermission(deps.RBAC, "queue.view")).
				Get("/queue-workers/{id}", queueHandler.Get)
			r.With(auth.RequirePermission(deps.RBAC, "queue.manage")).
				Delete("/queue-workers/{id}", queueHandler.Delete)
			r.With(auth.RequirePermission(deps.RBAC, "queue.manage")).
				Post("/queue-workers/{id}/start", queueHandler.Start)
			r.With(auth.RequirePermission(deps.RBAC, "queue.manage")).
				Post("/queue-workers/{id}/stop", queueHandler.Stop)
			r.With(auth.RequirePermission(deps.RBAC, "queue.manage")).
				Post("/queue-workers/{id}/restart", queueHandler.Restart)

			// Node.js
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.view")).
				Get("/nodejs/runtimes", nodeHandler.ListRuntimes)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Post("/nodejs/runtimes/update", nodeHandler.UpdateAllRuntimes)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Post("/nodejs/runtimes/prune", nodeHandler.PruneAllRuntimes)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Post("/nodejs/runtimes/{websiteID}/update", nodeHandler.UpdateRuntime)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Post("/nodejs/runtimes/{websiteID}", nodeHandler.ChangeRuntime)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.view")).
				Get("/nodejs/global", nodeHandler.GlobalStatus)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Delete("/nodejs/global", nodeHandler.RemoveGlobal)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.view")).
				Get("/nodejs/versions", nodeHandler.ListVersions)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Post("/nodejs/install", nodeHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.view")).
				Get("/nodejs/apps", nodeHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Post("/nodejs/apps", nodeHandler.CreateApp)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.view")).
				Get("/nodejs/apps/{id}", nodeHandler.Get)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Delete("/nodejs/apps/{id}", nodeHandler.Delete)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Post("/nodejs/apps/{id}/start", nodeHandler.Start)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Post("/nodejs/apps/{id}/stop", nodeHandler.Stop)
			r.With(auth.RequirePermission(deps.RBAC, "nodejs.manage")).
				Post("/nodejs/apps/{id}/restart", nodeHandler.Restart)

			// Database Management
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/engines", dbHandler.ListEngines)
			// Installing, starting, and stopping an engine affects every
			// website's databases: admins only, whatever permissions a role
			// is given. Site owners may restart a stuck engine.
			r.With(auth.RequireRole(deps.RBAC, "admin"), auth.RequirePermission(deps.RBAC, "databases.config")).
				Post("/databases/engines/{engine}/install", dbHandler.InstallEngine)
			r.With(auth.RequireRole(deps.RBAC, "admin"), auth.RequirePermission(deps.RBAC, "databases.config")).
				Post("/databases/engines/{engine}/start", dbHandler.StartEngine)
			r.With(auth.RequireRole(deps.RBAC, "admin"), auth.RequirePermission(deps.RBAC, "databases.config")).
				Post("/databases/engines/{engine}/stop", dbHandler.StopEngine)
			r.With(auth.RequirePermission(deps.RBAC, "databases.restart")).
				Post("/databases/engines/{engine}/restart", dbHandler.RestartEngine)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/engines/postgresql/pgvector", dbHandler.PgvectorStatus)
			r.With(auth.RequirePermission(deps.RBAC, "databases.config")).
				Post("/databases/engines/postgresql/install-pgvector", dbHandler.InstallPgvector)
			r.With(auth.RequirePermission(deps.RBAC, "databases.create")).
				Post("/databases/{id}/enable-pgvector", dbHandler.EnablePgvector)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases", dbHandler.ListDatabases)
			r.With(auth.RequirePermission(deps.RBAC, "databases.create")).
				Post("/databases", dbHandler.CreateDatabase)
			r.With(auth.RequirePermission(deps.RBAC, "databases.delete")).
				Delete("/databases/{id}", dbHandler.DropDatabase)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/{id}/export", dbHandler.ExportDatabase)
			r.With(auth.RequirePermission(deps.RBAC, "databases.create")).
				Post("/databases/{id}/restore", dbHandler.RestoreDatabase)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/users", dbHandler.ListDBUsers)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/users", dbHandler.CreateDBUser)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Delete("/databases/users/{id}", dbHandler.DropDBUser)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/users/{id}/password", dbHandler.ResetPassword)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/users/{id}/grant", dbHandler.GrantPrivileges)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/users/{id}/revoke", dbHandler.RevokePrivileges)

			// Database server configuration (my.cnf / postgresql.conf) —
			// server-wide, admin-only via databases.config.
			r.With(auth.RequirePermission(deps.RBAC, "databases.config")).
				Get("/db-config/{engine}", dbConfigHandler.GetConfig)
			r.With(auth.RequirePermission(deps.RBAC, "databases.config")).
				Put("/db-config/{engine}", dbConfigHandler.SaveConfig)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/restore-limit", dbHandler.GetRestoreLimit)
			r.With(auth.RequirePermission(deps.RBAC, "databases.config")).
				Put("/databases/restore-limit", dbHandler.SetRestoreLimit)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/grants", dbHandler.ListGrants)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/users/{id}/manage/unlock", dbHandler.UnlockManage)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Post("/databases/manage/{token}/lock", dbHandler.LockManage)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/manage/{token}/databases", dbHandler.ManageDatabases)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/manage/{token}/tables", dbHandler.ManageTables)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/manage/{token}/structure", dbHandler.ManageStructure)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/manage/{token}/schema", dbHandler.ManageSchemaDiagram)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/manage/{token}/rows", dbHandler.ManageRows)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/query", dbHandler.ManageQuery)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/drop-table", dbHandler.ManageDropTable)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/empty-table", dbHandler.ManageEmptyTable)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/restore", dbHandler.ManageRestore)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/manage/{token}/objects", dbHandler.ManageObjects)
			r.With(auth.RequirePermission(deps.RBAC, "databases.view")).
				Get("/databases/manage/{token}/definition", dbHandler.ManageObjectDefinition)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/insert-row", dbHandler.ManageInsertRow)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/update-row", dbHandler.ManageUpdateRow)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/delete-row", dbHandler.ManageDeleteRow)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/add-column", dbHandler.ManageAddColumn)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/drop-column", dbHandler.ManageDropColumn)
			r.With(auth.RequirePermission(deps.RBAC, "databases.users")).
				Post("/databases/manage/{token}/modify-column", dbHandler.ManageModifyColumn)

			// Docker
			r.With(auth.RequirePermission(deps.RBAC, "docker.view")).
				Get("/docker/status", dockerHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/install", dockerHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/start", dockerHandler.Start)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/stop", dockerHandler.Stop)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/restart", dockerHandler.Restart)
			r.With(auth.RequirePermission(deps.RBAC, "docker.view")).
				Get("/docker/containers", dockerHandler.ListContainers)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/containers/{id}/start", dockerHandler.StartContainer)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/containers/{id}/stop", dockerHandler.StopContainer)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/containers/{id}/restart", dockerHandler.RestartContainer)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Delete("/docker/containers/{id}", dockerHandler.RemoveContainer)
			r.With(auth.RequirePermission(deps.RBAC, "docker.view")).
				Get("/docker/containers/{id}/logs", dockerHandler.ContainerLogs)
			r.With(auth.RequirePermission(deps.RBAC, "docker.view")).
				Get("/docker/containers/{id}/inspect", dockerHandler.InspectContainer)
			r.With(auth.RequirePermission(deps.RBAC, "docker.view")).
				Get("/docker/images", dockerHandler.ListImages)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/images/pull", dockerHandler.PullImage)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Delete("/docker/images/{id}", dockerHandler.RemoveImage)
			r.With(auth.RequirePermission(deps.RBAC, "docker.view")).
				Get("/docker/volumes", dockerHandler.ListVolumes)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/volumes", dockerHandler.CreateVolume)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Delete("/docker/volumes/{name}", dockerHandler.RemoveVolume)
			r.With(auth.RequirePermission(deps.RBAC, "docker.view")).
				Get("/docker/networks", dockerHandler.ListNetworks)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/networks", dockerHandler.CreateNetwork)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Delete("/docker/networks/{name}", dockerHandler.RemoveNetwork)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/compose/up", dockerHandler.ComposeUp)
			r.With(auth.RequirePermission(deps.RBAC, "docker.manage")).
				Post("/docker/compose/down", dockerHandler.ComposeDown)
			r.With(auth.RequirePermission(deps.RBAC, "docker.view")).
				Get("/docker/compose/status", dockerHandler.ComposeStatus)

			// Backups
			r.With(auth.RequirePermission(deps.RBAC, "backups.create")).
				Post("/backups", backupHandler.CreateBackup)
			r.With(auth.RequirePermission(deps.RBAC, "backups.create")).
				Post("/backups/import", backupHandler.ImportBackup)
			r.With(auth.RequirePermission(deps.RBAC, "backups.view")).
				Get("/backups", backupHandler.List)
			r.With(auth.RequirePermission(deps.RBAC, "backups.view")).
				Get("/backups/stats", backupHandler.Stats)
			// Pruning deletes expired backups for every tenant.
			r.With(auth.RequireRole(deps.RBAC, "admin")).
				Post("/backups/prune", backupHandler.Prune)
			r.With(auth.RequirePermission(deps.RBAC, "backups.view")).
				Get("/backups/{id}", backupHandler.Get)
			r.With(auth.RequirePermission(deps.RBAC, "backups.view")).
				Get("/backups/{id}/download", backupHandler.Download)
			r.With(auth.RequirePermission(deps.RBAC, "backups.delete")).
				Delete("/backups/{id}", backupHandler.Delete)
			r.With(auth.RequirePermission(deps.RBAC, "backups.restore")).
				Post("/backups/{id}/restore", backupHandler.Restore)
			r.With(auth.RequirePermission(deps.RBAC, "backups.view")).
				Get("/backup-schedules", backupHandler.ListSchedules)
			r.With(auth.RequirePermission(deps.RBAC, "backups.create")).
				Post("/backup-schedules", backupHandler.CreateSchedule)
			r.With(auth.RequirePermission(deps.RBAC, "backups.create")).
				Put("/backup-schedules/{id}", backupHandler.UpdateSchedule)
			r.With(auth.RequirePermission(deps.RBAC, "backups.delete")).
				Delete("/backup-schedules/{id}", backupHandler.DeleteSchedule)
			r.With(auth.RequirePermission(deps.RBAC, "backups.create")).
				Post("/backup-schedules/{id}/enable", backupHandler.EnableSchedule)
			r.With(auth.RequirePermission(deps.RBAC, "backups.create")).
				Post("/backup-schedules/{id}/disable", backupHandler.DisableSchedule)

			// Remote backup storage (config is admin-only)
			r.With(auth.RequirePermission(deps.RBAC, "backups.remote")).
				Get("/backup-remote/config", backupHandler.GetRemoteConfig)
			r.With(auth.RequirePermission(deps.RBAC, "backups.remote")).
				Put("/backup-remote/config", backupHandler.SaveRemoteConfig)
			r.With(auth.RequirePermission(deps.RBAC, "backups.remote")).
				Post("/backup-remote/test", backupHandler.TestRemote)
			r.With(auth.RequirePermission(deps.RBAC, "backups.remote")).
				Get("/backup-remote/gdrive/authorize", backupHandler.GDriveAuthorize)
			r.With(auth.RequirePermission(deps.RBAC, "backups.remote")).
				Post("/backup-remote/gdrive/exchange", backupHandler.GDriveExchange)
			r.With(auth.RequirePermission(deps.RBAC, "backups.create")).
				Post("/backups/{id}/upload", backupHandler.RetryUpload)

			// Tasks (background operations). The full list covers every
			// tenant's and the admin's work, so it stays admin-only; a
			// single task is readable by whoever holds its id, which is
			// how progress views follow their own task.
			r.With(auth.RequireRole(deps.RBAC, "admin")).
				Get("/tasks", taskHandler.List)
			r.Get("/tasks/{id}", taskHandler.Get)

			// Alerts
			r.With(auth.RequirePermission(deps.RBAC, "alerts.view")).
				Get("/alert-rules", alertHandler.ListRules)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.manage")).
				Post("/alert-rules", alertHandler.CreateRule)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.view")).
				Get("/alert-rules/{id}", alertHandler.GetRule)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.manage")).
				Put("/alert-rules/{id}", alertHandler.UpdateRule)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.manage")).
				Delete("/alert-rules/{id}", alertHandler.DeleteRule)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.view")).
				Get("/alert-history", alertHandler.ListHistory)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.view")).
				Get("/alerts/rules", alertHandler.ListRules)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.manage")).
				Post("/alerts/rules", alertHandler.CreateRule)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.manage")).
				Put("/alerts/rules/{id}", alertHandler.UpdateRule)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.manage")).
				Delete("/alerts/rules/{id}", alertHandler.DeleteRule)
			r.With(auth.RequirePermission(deps.RBAC, "alerts.view")).
				Get("/alerts/history", alertHandler.ListHistory)

			// Notifications
			r.With(auth.RequirePermission(deps.RBAC, "notifications.view")).
				Get("/notification-channels", notifHandler.ListChannels)
			r.With(auth.RequirePermission(deps.RBAC, "notifications.manage")).
				Post("/notification-channels", notifHandler.CreateChannel)
			r.With(auth.RequirePermission(deps.RBAC, "notifications.manage")).
				Put("/notification-channels/{id}", notifHandler.UpdateChannel)
			r.With(auth.RequirePermission(deps.RBAC, "notifications.manage")).
				Delete("/notification-channels/{id}", notifHandler.DeleteChannel)
			r.With(auth.RequirePermission(deps.RBAC, "notifications.manage")).
				Post("/notification-channels/{id}/test", notifHandler.TestChannel)
			r.With(auth.RequirePermission(deps.RBAC, "notifications.view")).
				Get("/notifications/channels", notifHandler.ListChannels)
			r.With(auth.RequirePermission(deps.RBAC, "notifications.manage")).
				Post("/notifications/channels", notifHandler.CreateChannel)
			r.With(auth.RequirePermission(deps.RBAC, "notifications.manage")).
				Put("/notifications/channels/{id}", notifHandler.UpdateChannel)
			r.With(auth.RequirePermission(deps.RBAC, "notifications.manage")).
				Delete("/notifications/channels/{id}", notifHandler.DeleteChannel)
			r.With(auth.RequirePermission(deps.RBAC, "notifications.manage")).
				Post("/notifications/channels/{id}/test", notifHandler.TestChannel)

			// TOTP
			r.Get("/auth/totp/status", authHandler.TOTPStatus)
			r.Post("/auth/totp/setup", authHandler.TOTPSetup)
			r.Post("/auth/totp/enable", authHandler.TOTPEnable)
			r.Post("/auth/totp/disable", authHandler.TOTPDisable)

			// File Manager
			r.With(auth.RequirePermission(deps.RBAC, "files.view")).
				Get("/websites/{id}/files", fileHandler.Browse)
			r.With(auth.RequirePermission(deps.RBAC, "files.view")).
				Get("/websites/{id}/files/read", fileHandler.ReadFile)
			r.With(auth.RequirePermission(deps.RBAC, "files.view")).
				Get("/websites/{id}/files/info", fileHandler.Info)
			r.With(auth.RequirePermission(deps.RBAC, "files.view")).
				Get("/websites/{id}/files/sizes", fileHandler.DirSizes)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/write", fileHandler.WriteFile)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/delete", fileHandler.DeleteFile)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Delete("/websites/{id}/files", fileHandler.DeleteFile)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/rename", fileHandler.Rename)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/copy", fileHandler.Copy)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/move", fileHandler.Move)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/mkdir", fileHandler.CreateDir)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/chmod", fileHandler.Chmod)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/zip", fileHandler.Zip)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/unzip", fileHandler.Unzip)
			r.With(auth.RequirePermission(deps.RBAC, "files.manage")).
				Post("/websites/{id}/files/upload", fileHandler.Upload)
			r.With(auth.RequirePermission(deps.RBAC, "files.view")).
				Get("/websites/{id}/files/download", fileHandler.Download)
			r.With(auth.RequirePermission(deps.RBAC, "files.view")).
				Get("/websites/{id}/files/download-zip", fileHandler.DownloadZip)

			// Self-Update
			r.With(auth.RequirePermission(deps.RBAC, "update.view")).
				Get("/update/current", updateHandler.Current)
			r.With(auth.RequirePermission(deps.RBAC, "update.view")).
				Get("/update/check", updateHandler.Check)
			r.With(auth.RequirePermission(deps.RBAC, "update.view")).
				Get("/update/changelog", updateHandler.Changelog)
			r.With(auth.RequirePermission(deps.RBAC, "update.perform")).
				Post("/update/perform", updateHandler.Perform)

			// Ubuntu package updates (apt) — admin-only via update.perform.
			r.With(auth.RequirePermission(deps.RBAC, "update.perform")).
				Post("/server/apt/update", updateHandler.AptUpdate)
			r.With(auth.RequirePermission(deps.RBAC, "update.perform")).
				Post("/server/apt/upgrade", updateHandler.AptUpgrade)
			r.With(auth.RequirePermission(deps.RBAC, "update.perform")).
				Get("/server/apt/last-upgrade", updateHandler.AptLastUpgrade)

			// Ubuntu release upgrade (24.04 -> 26.04) — admin-only.
			r.With(auth.RequirePermission(deps.RBAC, "server.release_upgrade")).
				Get("/server/release-upgrade", releaseUpgradeHandler.Preflight)
			r.With(auth.RequirePermission(deps.RBAC, "server.release_upgrade")).
				Post("/server/release-upgrade", releaseUpgradeHandler.Start)
			r.With(auth.RequirePermission(deps.RBAC, "server.release_upgrade")).
				Get("/server/release-upgrade/status", releaseUpgradeHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "server.release_upgrade")).
				Post("/server/release-upgrade/repair", releaseUpgradeHandler.Repair)
			r.With(auth.RequirePermission(deps.RBAC, "server.release_upgrade")).
				Get("/server/release-upgrade/cleanup", releaseUpgradeHandler.Cleanup)
			r.With(auth.RequirePermission(deps.RBAC, "server.release_upgrade")).
				Post("/server/release-upgrade/cleanup", releaseUpgradeHandler.RunCleanup)

			// Security Center
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/overview", securityHandler.Overview)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/posture", securityHandler.Posture)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).Get("/security/setup", securityHandler.SetupAssessment)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).Post("/security/setup/review", securityHandler.SetupReview)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).Post("/security/setup/apply", securityHandler.SetupApply)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).Post("/security/setup/resume", securityHandler.SetupResume)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/dependencies", depAuditHandler.Report)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/dependencies/scan", depAuditHandler.Scan)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/events", securityHandler.ListEvents)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/events/{id}/transition", securityHandler.TransitionEvent)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/fail2ban", fail2banHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/fail2ban/install", fail2banHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Put("/security/fail2ban/settings", fail2banHandler.Apply)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/fail2ban/start", fail2banHandler.Start)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/fail2ban/stop", fail2banHandler.Stop)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/fail2ban/restart", fail2banHandler.Restart)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/fail2ban/bans", fail2banHandler.Bans)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/fail2ban/bans", fail2banHandler.Ban)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Delete("/security/fail2ban/bans/{ip}", fail2banHandler.Unban)

			// Web application firewall (ModSecurity + OWASP CRS) and the
			// mod_evasive-style DoS protection.
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/waf", wafHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/waf/modsecurity/install", wafHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Put("/security/waf/modsecurity/mode", wafHandler.SetMode)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Put("/security/waf/dosevasive", wafHandler.ConfigureDoS)
			// Per-site WAF/DoS toggles (website-scoped; ownership handled by
			// the scope middleware, so website-level permissions are enough
			// here — site owners may protect their own sites)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/security/waf/sites/{id}", wafHandler.SiteProtection)
			r.With(auth.RequirePermission(deps.RBAC, "websites.update")).
				Put("/security/waf/sites/{id}", wafHandler.SetSiteProtection)
			r.With(auth.RequirePermission(deps.RBAC, "websites.view")).
				Get("/websites/{id}/protection-report", wafHandler.SiteReport)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/malware/status", malwareHandler.Status)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/malware/install", malwareHandler.Install)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/malware/signatures/update", malwareHandler.UpdateSignatures)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Put("/security/malware/on-access", malwareHandler.ConfigureOnAccess)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/malware/scans", malwareHandler.Scans)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Post("/security/malware/scans", malwareHandler.StartScan)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/malware/schedules", malwareHandler.Schedules)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).
				Put("/security/malware/schedules", malwareHandler.SaveSchedule)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).
				Get("/security/malware/quarantine", malwareHandler.Quarantine)
			r.With(auth.RequirePermission(deps.RBAC, "security.quarantine")).
				Get("/security/malware/quarantine/{id}/download", malwareHandler.Download)
			r.With(auth.RequirePermission(deps.RBAC, "security.quarantine")).
				Post("/security/malware/quarantine/{id}/restore", malwareHandler.Restore)
			r.With(auth.RequirePermission(deps.RBAC, "security.quarantine")).
				Post("/security/malware/quarantine/{id}/false-positive", malwareHandler.FalsePositive)
			r.With(auth.RequirePermission(deps.RBAC, "security.quarantine")).
				Delete("/security/malware/quarantine/{id}", malwareHandler.DeleteQuarantine)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).Get("/security/traffic/profiles", trafficHandler.Profiles)
			r.With(auth.RequirePermission(deps.RBAC, "security.view")).Get("/security/traffic/websites/{id}/buckets", trafficHandler.Buckets)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).Put("/security/traffic/websites/{id}", trafficHandler.Apply)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).Post("/security/traffic/websites/{id}/observe", trafficHandler.Reset)
			r.With(auth.RequirePermission(deps.RBAC, "security.manage")).Post("/security/traffic/cloudflare/refresh", trafficHandler.Refresh)
		})
	})

	// WebSocket (auth via session middleware, no CSRF needed)
	r.Group(func(r chi.Router) {
		r.Use(auth.SessionMiddleware(deps.AuthSvc))
		r.Use(deps.ScopeMiddleware)
		r.Get("/ws/metrics", systemHandler.WSMetrics)
		r.With(auth.RequirePermission(deps.RBAC, "logs.view")).
			Get("/ws/logs", systemHandler.StreamLog)
		r.With(auth.RequirePermission(deps.RBAC, "terminal.access")).
			Get("/ws/terminal", terminalHandler.HandleWS)
	})

	// Static files (SPA frontend)
	if deps.StaticHandler != nil {
		r.Handle("/*", deps.StaticHandler)
	}

	return r
}
