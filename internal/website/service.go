package website

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
	nginxconfig "github.com/mohammadirham37/jenderal_panel/internal/nginx"
	"github.com/mohammadirham37/jenderal_panel/internal/php"
	"github.com/mohammadirham37/jenderal_panel/internal/siteops"
	"github.com/mohammadirham37/jenderal_panel/internal/taskrunner"
)

// domainRegex validates domain names: alphanumeric, hyphens, dots.
var domainRegex = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9\-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9\-]*[a-zA-Z0-9])?)*$`)
var webUserRegex = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)
var phpVersionRegex = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)

// FlexInt decodes a JSON value that may arrive as a number, a numeric
// string, an empty string, or null — older clients send the proxy port as
// a string, and empty optionals must not fail body decoding.
type FlexInt int

// UnmarshalJSON implements json.Unmarshaler with the lenient rules above.
func (f *FlexInt) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*f = 0
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return fmt.Errorf("cannot parse %q as a port number", s)
		}
		*f = FlexInt(n)
		return nil
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return err
	}
	*f = FlexInt(n)
	return nil
}

// CreateRequest holds the data for creating a new website.
type CreateRequest struct {
	Domain           string  `json:"domain"`
	AppType          string  `json:"app_type,omitempty"`
	PHPVersion       string  `json:"php_version"`
	NodeVersion      string  `json:"node_version"`
	Template         string  `json:"template"`
	FrameworkVersion string  `json:"framework_version"`
	FrontendStack    string  `json:"frontend_stack"`
	InertiaAdapter   string  `json:"inertia_adapter"`
	ProjectVariant   string  `json:"project_variant"`
	SetupMode        string  `json:"setup_mode"`
	ProxyScheme      string  `json:"proxy_scheme,omitempty"`
	ProxyHost        string  `json:"proxy_host,omitempty"`
	ProxyPort        FlexInt `json:"proxy_port,omitempty"`
	// CreatedBy is stamped by the handler from the authenticated user; it is
	// never accepted from the request body.
	CreatedBy string `json:"-"`
}

// UpdateRequest holds the optional fields for updating a website.
type UpdateRequest struct {
	PHPVersion   *string `json:"php_version"`
	DocumentRoot *string `json:"document_root"`
}

// Service manages website CRUD operations and lifecycle.
type Service struct {
	db            *sql.DB
	exec          executor.CommandExecutor
	audit         *audit.Service
	prov          *Provisioner
	ipv6Available func() bool
	mutations     *siteops.Coordinator
	tasks         *taskrunner.Runner
	tlsRegen      tlsVhostRegenerator
	domainSSL     domainSSL
}

// NewService creates a new website management service.
func NewService(db *sql.DB, exec executor.CommandExecutor, auditSvc *audit.Service) *Service {
	return &Service{db: db, exec: exec, audit: auditSvc, ipv6Available: nginxconfig.IPv6Available, mutations: siteops.Default}
}

// SetProvisioner sets the provisioner after creation to break circular
// dependency between Service and Provisioner.
func (s *Service) SetProvisioner(p *Provisioner) {
	s.prov = p
}

type RuntimeOption struct {
	Version   string `json:"version"`
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
}

type DependencyOption struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Installed bool   `json:"installed"`
	ManageURL string `json:"manage_url"`
}

type ProfileOption struct {
	Template         string                `json:"template"`
	FrameworkVersion string                `json:"framework_version"`
	FrontendStack    string                `json:"frontend_stack"`
	InertiaAdapter   string                `json:"inertia_adapter"`
	ProjectVariant   string                `json:"project_variant"`
	SetupMode        string                `json:"setup_mode"`
	Enabled          bool                  `json:"enabled"`
	Reason           string                `json:"reason"`
	MinimumPHP       string                `json:"minimum_php"`
	DocumentRoot     string                `json:"document_root"`
	Prerequisites    []string              `json:"prerequisites"`
	PHPCompatibility []CompatibilityOption `json:"php_compatibility"`
	// UsesPHP is false for templates that run without PHP-FPM (static,
	// reverse proxy, Go, Python, Deno, Bun); the form hides PHP for them.
	UsesPHP bool `json:"uses_php"`
}

type CompatibilityOption struct {
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason"`
}

type WebsiteOptions struct {
	PHPVersions     []RuntimeOption    `json:"php_versions"`
	NodeVersions    []string           `json:"node_versions"`
	Dependencies    []DependencyOption `json:"dependencies"`
	Profiles        []ProfileOption    `json:"profiles"`
	InertiaAdapters []string           `json:"inertia_adapters"`
	Defaults        CreateRequest      `json:"defaults"`
}

// Options reports host runtimes separately from the fixed website profile catalog.
func (s *Service) Options(ctx context.Context) (WebsiteOptions, error) {
	options := WebsiteOptions{NodeVersions: []string{"20", "22", "24"}, InertiaAdapters: []string{"react", "vue", "svelte"}, Defaults: CreateRequest{
		Template: "php", FrameworkVersion: "12", FrontendStack: "blade", ProjectVariant: "empty", SetupMode: SetupConfigOnly,
	}}
	for _, version := range php.VersionsForCodename(php.Codename(ctx, s.exec)) {
		installed, err := s.phpRuntimeInstalled(ctx, version)
		if err != nil {
			return WebsiteOptions{}, fmt.Errorf("check PHP %s: %w", version, err)
		}
		runtime := RuntimeOption{Version: version, Installed: installed}
		if runtime.Installed {
			serviceStatus, statusErr := s.exec.Run(ctx, "systemctl", "is-active", "--quiet", "php"+version+"-fpm")
			if statusErr != nil {
				return WebsiteOptions{}, fmt.Errorf("check PHP %s FPM: %w", version, statusErr)
			}
			runtime.Running = serviceStatus.ExitCode == 0
		}
		options.PHPVersions = append(options.PHPVersions, runtime)
		if installed {
			options.Defaults.PHPVersion = version
		}
	}

	composer, err := s.commandDependency(ctx, "composer", "/services", "/usr/local/bin/composer", "--version", "--no-ansi")
	if err != nil {
		return WebsiteOptions{}, err
	}
	options.Dependencies = []DependencyOption{composer}
	options.Profiles = websiteProfileOptions()
	return options, nil
}

func (s *Service) phpRuntimeInstalled(ctx context.Context, version string) (bool, error) {
	for _, check := range [][]string{
		{"-d", "/etc/php/" + version},
		{"-x", "/usr/bin/php" + version},
		{"-f", "/lib/systemd/system/php" + version + "-fpm.service"},
	} {
		result, err := s.exec.Run(ctx, "test", check...)
		if err != nil {
			return false, err
		}
		if result.ExitCode != 0 {
			return false, nil
		}
	}
	return true, nil
}

func (s *Service) commandDependency(ctx context.Context, label, manageURL, command string, args ...string) (DependencyOption, error) {
	status := DependencyOption{Name: label, ManageURL: manageURL}
	result, err := s.exec.Run(ctx, command, args...)
	if commandNotFound(err) {
		return status, nil
	}
	if err != nil {
		return status, fmt.Errorf("check %s: %w", label, err)
	}
	if result.ExitCode == 0 {
		status.Installed = true
		status.Version = parseDependencyVersion(label, result.Stdout)
	}
	return status, nil
}

func commandNotFound(err error) bool {
	return errors.Is(err, osexec.ErrNotFound) || errors.Is(err, os.ErrNotExist)
}

func parseDependencyVersion(name, output string) string {
	fields := strings.Fields(strings.TrimSpace(output))
	if len(fields) == 0 {
		return ""
	}
	if name == "composer" && len(fields) >= 3 && fields[0] == "Composer" && fields[1] == "version" {
		return fields[2]
	}
	return strings.TrimPrefix(fields[0], "v")
}

func (s *Service) validateRuntimeRequirements(ctx context.Context, phpVersion string, profile Profile) error {
	if templateUsesPHP(profile.Template) && profile.AppType != "static" {
		installed, err := s.phpRuntimeInstalled(ctx, phpVersion)
		if err != nil {
			return fmt.Errorf("check PHP %s: %w", phpVersion, err)
		}
		if !installed {
			return model.NewValidationError("PHP " + phpVersion + " is not installed; install it from /php")
		}
	}
	if profile.RequiresComposer {
		status, err := s.commandDependency(ctx, "composer", "/services", "/usr/local/bin/composer", "--version", "--no-ansi")
		if err != nil {
			return err
		}
		if !status.Installed {
			return model.NewValidationError("Composer is not installed; install it from /services")
		}
	}
	return nil
}

// Create creates a new website record and queues it for provisioning.
func (s *Service) Create(ctx context.Context, req CreateRequest) (model.Website, error) {
	req.Domain = strings.TrimSpace(strings.ToLower(req.Domain))
	if req.Domain == "" {
		return model.Website{}, model.NewValidationError("domain is required")
	}
	if strings.Contains(req.Domain, " ") || !domainRegex.MatchString(req.Domain) {
		return model.Website{}, model.NewValidationError("invalid domain name")
	}

	if !templateUsesPHP(req.Template) {
		// Go/Python/Deno/Bun/static/proxy sites never get a PHP-FPM pool, so a
		// php_version left over from the form must not be stored.
		req.PHPVersion = ""
	} else if req.AppType != "static" && req.PHPVersion == "" {
		req.PHPVersion = "8.2"
	}
	profile, err := ResolveProfile(req)
	if err != nil {
		return model.Website{}, err
	}
	if profile.Template == "reverse-proxy" {
		if _, err := ValidateUpstream(req.ProxyScheme, req.ProxyHost, int(req.ProxyPort)); err != nil {
			return model.Website{}, err
		}
	}
	if err := s.validateRuntimeRequirements(ctx, req.PHPVersion, profile); err != nil {
		return model.Website{}, err
	}
	if profile.NginxProfile == "laravel-octane" && profile.SetupMode == SetupAutomatic {
		// The automatic install configures and starts Octane immediately;
		// without the server-wide binary the site would end up failed.
		if _, ok := frankenphpInstalled(ctx, s.exec); !ok {
			return model.Website{}, model.NewValidationError("FrankenPHP is not installed; an administrator must install it from the services page before creating an Octane site")
		}
	}

	webUser := DomainToUser(req.Domain)
	homeDir := "/home/" + webUser
	docRoot := homeDir + "/" + profile.RelativeDocumentRoot

	octanePort := 0
	if profile.NginxProfile == "laravel-octane" {
		port, err := s.allocateOctanePort(ctx)
		if err != nil {
			return model.Website{}, err
		}
		octanePort = port
	}

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	websiteID := ulid.Make().String()
	domainID := ulid.Make().String()

	w := model.Website{
		ID:               websiteID,
		Domain:           req.Domain,
		AppType:          profile.AppType,
		AppRuntime:       profile.AppRuntime,
		AppBuildCommand:  profile.AppBuildCommand,
		AppStartCommand:  profile.AppStartCommand,
		PHPVersion:       req.PHPVersion,
		NodeVersion:      profile.NodeVersion,
		DocumentRoot:     docRoot,
		WebUser:          webUser,
		Status:           "pending",
		SSLEnabled:       false,
		Framework:        profile.Framework,
		FrameworkVersion: profile.FrameworkVersion,
		FrontendStack:    profile.FrontendStack,
		InertiaAdapter:   profile.InertiaAdapter,
		ProjectVariant:   profile.ProjectVariant,
		SetupMode:        profile.SetupMode,
		NginxProfile:     profile.NginxProfile,
		OctanePort:       octanePort,
		OctaneWorkers:    4,
		ProxyScheme:      strings.ToLower(strings.TrimSpace(req.ProxyScheme)),
		ProxyHost:        strings.ToLower(strings.TrimSpace(req.ProxyHost)),
		ProxyPort:        int(req.ProxyPort),
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	// A site whose primary domain was changed keeps the system user derived
	// from its original domain; re-using that domain would collide with it.
	var userOwner string
	if err := s.db.QueryRowContext(ctx, `SELECT domain FROM websites WHERE web_user = ?`, w.WebUser).Scan(&userOwner); err == nil && userOwner != w.Domain {
		return model.Website{}, model.NewValidationError("the system user " + w.WebUser + " for " + w.Domain +
			" is still used by the website " + userOwner + " (its domain was changed from " + w.Domain + ")")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Website{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO websites (id, domain, app_type, app_runtime, app_start_command, app_build_command, php_version, node_version, document_root, web_user, status, ssl_enabled,
		 framework, framework_version, frontend_stack, inertia_adapter, project_variant, setup_mode, provision_stage, provision_log,
		 nginx_profile, git_repo, git_branch, deploy_webhook_secret, octane_port, octane_workers, proxy_scheme, proxy_host, proxy_port, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.ID, w.Domain, w.AppType, w.AppRuntime, w.AppStartCommand, w.AppBuildCommand, nullableString(w.PHPVersion),
		w.NodeVersion,
		w.DocumentRoot, w.WebUser, w.Status, boolToInt(w.SSLEnabled),
		w.Framework, w.FrameworkVersion, w.FrontendStack, w.InertiaAdapter, w.ProjectVariant, w.SetupMode,
		w.NginxProfile, w.GitRepo, w.GitBranch, w.DeployWebhookToken, w.OctanePort, w.OctaneWorkers,
		w.ProxyScheme, w.ProxyHost, w.ProxyPort,
		req.CreatedBy, nowStr, nowStr,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.Website{}, model.NewValidationError("domain already exists")
		}
		return model.Website{}, fmt.Errorf("insert website: %w", err)
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO domains (id, website_id, name, type, created_at)
		 VALUES (?, ?, ?, ?, ?)`,
		domainID, w.ID, w.Domain, "primary", nowStr,
	)
	if err != nil {
		return model.Website{}, fmt.Errorf("insert primary domain: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return model.Website{}, fmt.Errorf("commit: %w", err)
	}

	w.Domains = []model.Domain{
		{ID: domainID, WebsiteID: w.ID, Name: w.Domain, Type: "primary", CreatedAt: now},
	}

	// Queue provisioning in background.
	if s.prov != nil {
		if err := s.prov.Queue(ctx, w.ID); err != nil {
			s.markProvisioningQueueFailed(w.ID, err)
			return model.Website{}, fmt.Errorf("queue website provisioning: %w", err)
		}
	}

	return w, nil
}

// Get returns a website by ID, including its associated domains.
func (s *Service) Get(ctx context.Context, id string) (model.Website, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, domain, app_type, php_version, node_version, document_root, web_user,
		        status, error_message, ssl_enabled, force_https, framework, framework_version, frontend_stack,
		        inertia_adapter, project_variant, setup_mode, provision_stage, provision_log,
		        nginx_profile, git_repo, git_branch, deploy_webhook_secret, app_runtime, app_port, app_start_command, app_build_command, octane_enabled, octane_port, octane_workers, proxy_scheme, proxy_host, proxy_port, created_by, created_at, updated_at, user_domain
		 FROM websites WHERE id = ?`, id)

	w, err := scanWebsite(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return model.Website{}, model.ErrNotFound
		}
		return model.Website{}, fmt.Errorf("get website: %w", err)
	}

	if w.CreatedBy != "" {
		// Owner email is display-only; a missing user row is not an error.
		_ = s.db.QueryRowContext(ctx,
			`SELECT email FROM users WHERE id = ?`, w.CreatedBy).Scan(&w.OwnerEmail)
	}

	domains, err := s.getDomains(ctx, id)
	if err != nil {
		return model.Website{}, err
	}
	w.Domains = domains

	return w, nil
}

// BandwidthMonth is one month of accumulated traffic for a website, as
// collected from its nginx access log.
type BandwidthMonth struct {
	Month    string `json:"month"` // 'YYYY-MM' (UTC)
	Bytes    int64  `json:"bytes"`
	Requests int64  `json:"requests"`
}

// BandwidthMonthly returns the per-month bandwidth of a website, oldest
// first. Counting starts when the access-log collector began tracking the
// site; months before that have no row.
func (s *Service) BandwidthMonthly(ctx context.Context, websiteID string) ([]BandwidthMonth, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM websites WHERE id = ?)`, websiteID).Scan(&exists)
	if err != nil {
		return nil, fmt.Errorf("check website: %w", err)
	}
	if !exists {
		return nil, model.ErrNotFound
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT month, bytes, requests FROM website_bandwidth_monthly WHERE website_id = ? ORDER BY month`,
		websiteID)
	if err != nil {
		return nil, fmt.Errorf("query website bandwidth: %w", err)
	}
	defer rows.Close()

	months := []BandwidthMonth{}
	for rows.Next() {
		var m BandwidthMonth
		if err := rows.Scan(&m.Month, &m.Bytes, &m.Requests); err != nil {
			return nil, fmt.Errorf("scan website bandwidth: %w", err)
		}
		months = append(months, m)
	}
	return months, rows.Err()
}

// ConfigureDeployWebhook stores the repository, branch, and a freshly
// generated webhook secret; it returns the secret so the owner can configure
// the git host.
func (s *Service) ConfigureDeployWebhook(ctx context.Context, id, repo, branch string) (string, error) {
	repo = strings.TrimSpace(repo)
	branch = strings.TrimSpace(branch)
	if repo == "" {
		return "", model.NewValidationError("repository URL is required")
	}
	if branch == "" {
		return "", model.NewValidationError("branch is required")
	}
	if !validGitRef(branch) {
		return "", model.NewValidationError("branch contains unsupported characters")
	}

	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate webhook token: %w", err)
	}
	secret := hex.EncodeToString(buf)

	res, err := s.db.ExecContext(ctx,
		`UPDATE websites SET git_repo = ?, git_branch = ?, deploy_webhook_secret = ?, updated_at = ? WHERE id = ?`,
		repo, branch, secret, time.Now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return "", fmt.Errorf("configure deploy webhook: %w", err)
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return "", model.ErrNotFound
	}
	return secret, nil
}

// DisableDeployWebhook clears the webhook secret so the public webhook
// rejects every call. The stored repository and branch stay for manual
// deploys.
func (s *Service) DisableDeployWebhook(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE websites SET deploy_webhook_secret = '', updated_at = ? WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return fmt.Errorf("disable deploy webhook: %w", err)
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return model.ErrNotFound
	}
	return nil
}

// validGitRef accepts ordinary branch names (refs cannot contain spaces,
// ~, ^, :, \, .., or start with /).
func validGitRef(branch string) bool {
	if branch == "" || strings.ContainsAny(branch, " ~^:?*[\\") || strings.Contains(branch, "..") {
		return false
	}
	return !strings.HasPrefix(branch, "/") && !strings.HasSuffix(branch, "/") && !strings.HasSuffix(branch, ".")
}

// TransferOwnership assigns the website to another panel user. Admin action.
func (s *Service) TransferOwnership(ctx context.Context, websiteID, userID string) (model.Website, error) {
	var exists int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE id = ?`, userID).Scan(&exists); err != nil {
		return model.Website{}, fmt.Errorf("check target user: %w", err)
	}
	if exists == 0 {
		return model.Website{}, model.NewValidationError("target user not found")
	}

	current, err := s.Get(ctx, websiteID)
	if err != nil {
		return model.Website{}, err
	}

	// The site's backups and backup schedules are scoped by created_by; move
	// them with the site so the previous owner can no longer download its
	// data and the new owner sees its history.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Website{}, fmt.Errorf("transfer website ownership: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := tx.ExecContext(ctx,
		`UPDATE websites SET created_by = ?, updated_at = ? WHERE id = ?`,
		userID, now, websiteID)
	if err != nil {
		return model.Website{}, fmt.Errorf("transfer website ownership: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return model.Website{}, model.ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE backups SET created_by = ? WHERE type = 'website' AND target = ?`,
		userID, current.Domain); err != nil {
		return model.Website{}, fmt.Errorf("transfer website backups: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE backup_schedules SET created_by = ?, updated_at = ? WHERE type = 'website' AND target = ?`,
		userID, now, current.Domain); err != nil {
		return model.Website{}, fmt.Errorf("transfer website backup schedules: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.Website{}, fmt.Errorf("transfer website ownership: %w", err)
	}
	return s.Get(ctx, websiteID)
}

// OwnerUsername resolves a panel user's username for SSH ACL operations.
// Returns "" when the user does not exist.
func (s *Service) OwnerUsername(ctx context.Context, userID string) (string, error) {
	var username string
	err := s.db.QueryRowContext(ctx, `SELECT username FROM users WHERE id = ?`, userID).Scan(&username)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve owner username: %w", err)
	}
	return username, nil
}

// GetByWebUser returns the website operated by the given web system user,
// used by the website-scoped terminal guard. Domains are not loaded.
func (s *Service) GetByWebUser(ctx context.Context, webUser string) (model.Website, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, domain, app_type, php_version, node_version, document_root, web_user,
		        status, error_message, ssl_enabled, force_https, framework, framework_version, frontend_stack,
		        inertia_adapter, project_variant, setup_mode, provision_stage, provision_log,
		        nginx_profile, git_repo, git_branch, deploy_webhook_secret, app_runtime, app_port, app_start_command, app_build_command, octane_enabled, octane_port, octane_workers, proxy_scheme, proxy_host, proxy_port, created_by, created_at, updated_at, user_domain
		 FROM websites WHERE web_user = ?`, webUser)

	w, err := scanWebsite(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return model.Website{}, model.ErrNotFound
		}
		return model.Website{}, fmt.Errorf("get website by web user: %w", err)
	}
	return w, nil
}

// List returns all websites ordered by created_at DESC.
func (s *Service) List(ctx context.Context) ([]model.Website, error) {
	return s.listWhere(ctx, "", nil)
}

// ListByOwner returns the websites created by the given panel user.
func (s *Service) ListByOwner(ctx context.Context, userID string) ([]model.Website, error) {
	return s.listWhere(ctx, " WHERE created_by = ?", []any{userID})
}

func (s *Service) listWhere(ctx context.Context, where string, args []any) ([]model.Website, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, domain, app_type, php_version, node_version, document_root, web_user,
		        status, error_message, ssl_enabled, force_https, framework, framework_version, frontend_stack,
		        inertia_adapter, project_variant, setup_mode, provision_stage, provision_log,
		        nginx_profile, git_repo, git_branch, deploy_webhook_secret, app_runtime, app_port, app_start_command, app_build_command, octane_enabled, octane_port, octane_workers, proxy_scheme, proxy_host, proxy_port, created_by, created_at, updated_at, user_domain
		 FROM websites`+where+` ORDER BY created_at DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("list websites: %w", err)
	}
	defer rows.Close()

	var websites []model.Website
	for rows.Next() {
		w, err := scanWebsiteRows(rows)
		if err != nil {
			return nil, fmt.Errorf("scan website: %w", err)
		}
		websites = append(websites, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close website rows: %w", err)
	}

	// SQLite is configured with a single connection. Finish and close the
	// website query before loading related domains so the nested queries can
	// acquire that connection.
	for i := range websites {
		domains, err := s.getDomains(ctx, websites[i].ID)
		if err != nil {
			return nil, err
		}
		websites[i].Domains = domains
	}

	s.attachOwnerEmails(ctx, websites)
	s.attachMonthlyBandwidth(ctx, websites)

	return websites, nil
}

// attachMonthlyBandwidth fills the display-only bandwidth_bytes field with
// the traffic served in the current UTC month, accumulated from access logs
// by the traffic collector. One batched query; a missing row means no
// traffic was recorded yet.
func (s *Service) attachMonthlyBandwidth(ctx context.Context, websites []model.Website) {
	if len(websites) == 0 {
		return
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(websites)), ",")
	args := make([]any, 0, len(websites)+1)
	args = append(args, time.Now().UTC().Format("2006-01"))
	for _, w := range websites {
		args = append(args, w.ID)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT website_id, bytes FROM website_bandwidth_monthly WHERE month = ? AND website_id IN (`+placeholders+`)`,
		args...)
	if err != nil {
		return
	}
	defer rows.Close()
	used := map[string]int64{}
	for rows.Next() {
		var id string
		var bytes int64
		if err := rows.Scan(&id, &bytes); err != nil {
			return
		}
		used[id] = bytes
	}
	if err := rows.Err(); err != nil {
		return
	}
	for i := range websites {
		websites[i].BandwidthBytes = used[websites[i].ID]
	}
}

// attachOwnerEmails fills the display-only owner email for each website in
// one batched query. A missing user row leaves the field empty; that is not
// an error.
func (s *Service) attachOwnerEmails(ctx context.Context, websites []model.Website) {
	ids := make([]string, 0, len(websites))
	seen := make(map[string]bool, len(websites))
	for _, w := range websites {
		if w.CreatedBy != "" && !seen[w.CreatedBy] {
			seen[w.CreatedBy] = true
			ids = append(ids, w.CreatedBy)
		}
	}
	if len(ids) == 0 {
		return
	}

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email FROM users WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		return
	}
	defer rows.Close()

	emails := make(map[string]string, len(ids))
	for rows.Next() {
		var id, email string
		if err := rows.Scan(&id, &email); err != nil {
			return
		}
		emails[id] = email
	}
	for i := range websites {
		if email, ok := emails[websites[i].CreatedBy]; ok {
			websites[i].OwnerEmail = email
		}
	}
}

// Update updates a website's mutable fields.
func (s *Service) Update(ctx context.Context, id string, req UpdateRequest) error {
	unlock := s.mutations.Lock(id)
	defer unlock()
	w, err := s.Get(ctx, id)
	if err != nil {
		return err
	}

	// A PHP version change re-provisions the site runtime: the new version's
	// FPM pool must exist before the vhost points at its socket, and the old
	// pool is only removed afterwards. The site must not be mid-provisioning
	// or suspended — the pool/vhost surgery would fight those flows.
	oldPHPVersion := w.PHPVersion
	oldDocumentRoot := w.DocumentRoot
	phpChanged := false
	if req.PHPVersion != nil {
		newVersion := strings.TrimSpace(*req.PHPVersion)
		if !appTypeUsesPHP(w.AppType) {
			// Static, proxy, and Go/Python/Deno/Bun/Node sites run without
			// PHP-FPM; an empty value is accepted as a no-op.
			if newVersion != "" {
				return model.NewValidationError(w.AppType + " websites do not use PHP")
			}
		} else if !phpVersionRegex.MatchString(newVersion) || !supportedPHP(newVersion) {
			return model.NewValidationError("unsupported PHP version: " + newVersion)
		} else if newVersion != w.PHPVersion {
			if w.Status != "active" && w.Status != "failed" {
				return model.NewValidationError("cannot change the PHP version while the website is " + w.Status)
			}
			installed, err := s.phpRuntimeInstalled(ctx, newVersion)
			if err != nil {
				return fmt.Errorf("check PHP %s: %w", newVersion, err)
			}
			if !installed {
				return model.NewValidationError("PHP " + newVersion + " is not installed on this server")
			}
			w.PHPVersion = newVersion
			phpChanged = true
		}
	}

	// Document root changes are validated against the site's own home
	// directory: absolute, cleaned, existing on disk, and never the bare
	// home directory. Octane sites must keep the Laravel app/public layout
	// — the Octane runtime depends on it.
	rootChanged := false
	if req.DocumentRoot != nil {
		if w.OctaneEnabled || NginxProfileForWebsite(w) == "laravel-octane" {
			return model.NewValidationError("Octane sites must keep the app/public document root")
		}
		newRoot := filepath.Clean(strings.TrimSpace(*req.DocumentRoot))
		home := "/home/" + w.WebUser
		if newRoot == home || !strings.HasPrefix(newRoot, home+"/") {
			return model.NewValidationError("document root must be a directory inside " + home)
		}
		if strings.Contains(newRoot, "..") {
			return model.NewValidationError("document root must not contain '..'")
		}
		// Probe as root: the site home is 0710 owned by the site account, so
		// the panel account cannot stat inside it and a plain probe would
		// reject directories that actually exist.
		if result, err := s.exec.RunSudo(ctx, "test", "-d", newRoot); err != nil || result == nil || result.ExitCode != 0 {
			return model.NewValidationError("directory does not exist yet: " + newRoot)
		}
		if newRoot != w.DocumentRoot {
			w.DocumentRoot = newRoot
			rootChanged = true
		}
	}

	// Regenerate the vhost from the updated state before committing, so a
	// failed regeneration leaves the stored values untouched.
	if phpChanged && w.AppType != "static" && w.PHPVersion != "" {
		if err := s.writeFPMPool(ctx, w); err != nil {
			return fmt.Errorf("write PHP-FPM pool: %w", err)
		}
		if err := s.runSudoOK(ctx, "systemctl", "restart", "php"+w.PHPVersion+"-fpm"); err != nil {
			return fmt.Errorf("restart PHP %s-FPM: %w", w.PHPVersion, err)
		}
	}

	// Persist the new values before rendering: the HTTPS vhost is rebuilt by
	// the ssl service from the database row, so rendering first would keep
	// HTTPS on the old PHP socket (502 once the old pool is removed) and on
	// the old document root. A failed render restores the previous row.
	persist := func(phpVersion, root string) error {
		_, err := s.db.ExecContext(ctx,
			`UPDATE websites SET php_version = ?, document_root = ?, updated_at = ? WHERE id = ?`,
			nullableString(phpVersion), root, time.Now().UTC().Format(time.RFC3339), id,
		)
		return err
	}
	if err := persist(w.PHPVersion, w.DocumentRoot); err != nil {
		return fmt.Errorf("update website: %w", err)
	}

	if phpChanged || rootChanged {
		if err := s.regenerateConfig(ctx, w, ""); err != nil {
			previous := w
			previous.PHPVersion = oldPHPVersion
			previous.DocumentRoot = oldDocumentRoot
			if restoreErr := persist(oldPHPVersion, oldDocumentRoot); restoreErr != nil {
				return fmt.Errorf("regenerate vhost: %w (restoring settings failed: %v)", err, restoreErr)
			}
			// Best effort: point both vhosts back at the old, still running pool.
			_ = s.regenerateConfig(ctx, previous, "")
			return fmt.Errorf("regenerate vhost: %w", err)
		}
	}

	// The site's command-line PHP follows its new version.
	if phpChanged {
		s.ensureSitePHPCLI(ctx, w)
	}

	// Retire the previous version's pool only after the vhost stopped
	// referencing its socket.
	if phpChanged && oldPHPVersion != "" && oldPHPVersion != w.PHPVersion {
		oldPool := filepath.Join("/etc/php", oldPHPVersion, "fpm/pool.d", w.Domain+".conf")
		if err := s.runSudoOK(ctx, "rm", "-f", oldPool); err != nil {
			return fmt.Errorf("remove old PHP-FPM pool: %w", err)
		}
		if err := s.runSudoOK(ctx, "systemctl", "restart", "php"+oldPHPVersion+"-fpm"); err != nil {
			return fmt.Errorf("restart PHP %s-FPM: %w", oldPHPVersion, err)
		}
	}

	return nil
}

// Delete removes a website record and all of its managed files.
func (s *Service) Delete(ctx context.Context, id string) error {
	unlock := s.mutations.Lock(id)
	defer unlock()
	w, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if !safeDomainComponent(w.Domain) {
		return fmt.Errorf("delete website: unsafe stored domain %q", w.Domain)
	}
	if !webUserRegex.MatchString(w.WebUser) || filepath.Base(w.WebUser) != w.WebUser || !websiteUserKnown(w.WebUser, w.Domain, w.UserDomain) {
		return fmt.Errorf("delete website: unsafe stored web user %q", w.WebUser)
	}
	if w.PHPVersion != "" && !phpVersionRegex.MatchString(w.PHPVersion) {
		return fmt.Errorf("delete website: unsafe stored PHP version %q", w.PHPVersion)
	}
	sslDomains, err := s.sslDomains(ctx, id)
	if err != nil {
		return err
	}
	for _, domain := range sslDomains {
		if !safeDomainComponent(domain) {
			return fmt.Errorf("delete website: unsafe stored certificate domain %q", domain)
		}
	}
	for _, domain := range sslDomains {
		for _, path := range []string{
			filepath.Join("/etc/nginx/sites-enabled", domain+".ssl"),
			filepath.Join("/etc/nginx/sites-enabled", domain+".ssl.suspended"),
			filepath.Join("/etc/nginx/sites-available", domain+".ssl"),
		} {
			if err := s.runSudoOK(ctx, "rm", "-f", path); err != nil {
				return fmt.Errorf("delete website SSL config: %w", err)
			}
		}
		if err := s.runSudoOK(ctx, "rm", "-rf", filepath.Join("/etc/jenderal/ssl", domain)); err != nil {
			return fmt.Errorf("delete website certificate: %w", err)
		}
	}

	// Remove nginx config.
	confPath := filepath.Join("/etc/nginx/sites-available", w.Domain)
	for _, path := range []string{
		confPath,
		filepath.Join("/etc/nginx/sites-enabled", w.Domain),
		filepath.Join("/etc/nginx/sites-enabled", w.Domain+".suspended"),
		confPath + ".suspended",
		wpHardeningPath(w.Domain),
		CustomRulesPath(w.ID),
	} {
		if err := s.runSudoOK(ctx, "rm", "-f", path); err != nil {
			return fmt.Errorf("delete website nginx config: %w", err)
		}
	}

	// Remove FPM pool config and reload FPM so the pool's workers exit
	// before the user is deleted (userdel refuses while the user still owns
	// processes). A reload is graceful: the other sites on the same PHP
	// version finish their requests instead of being cut off by a restart.
	// Workers that linger are killed by the per-user pkill below.
	if w.PHPVersion != "" {
		poolPath := filepath.Join("/etc/php", w.PHPVersion, "fpm/pool.d", w.Domain+".conf")
		if err := s.runSudoOK(ctx, "rm", "-f", poolPath); err != nil {
			return fmt.Errorf("delete website PHP-FPM config: %w", err)
		}
		if err := s.runSudoOK(ctx, "systemctl", "reload", "php"+w.PHPVersion+"-fpm"); err != nil {
			return fmt.Errorf("reload PHP-FPM after removing pool: %w", err)
		}
	}

	// Remove Octane unit and config when the site ran on FrankenPHP.
	if w.OctaneEnabled || NginxProfileForWebsite(w) == "laravel-octane" {
		if err := removeOctaneAssets(ctx, s.exec, w.ID); err != nil {
			return fmt.Errorf("delete website Octane unit: %w", err)
		}
		if err := s.runSudoOK(ctx, "rm", "-rf", filepath.Join("/etc/jenderal/octane", w.ID)); err != nil {
			return fmt.Errorf("delete website Octane config: %w", err)
		}
	}

	// App sites (Go/Node/Python/...) run as a systemd unit with automatic
	// restarts: remove it first, or systemd restarts the process right after
	// the pkill below and userdel fails. Harmless for sites without a unit.
	removeAppUnit(ctx, s.exec, w.ID)

	// The user's crontab lives in /var/spool/cron, which userdel keeps: a
	// re-created domain (same user name) would otherwise inherit old jobs.
	_, _ = s.exec.RunSudo(ctx, "crontab", "-r", "-u", w.WebUser)
	_, _ = s.exec.RunSudo(ctx, "rm", "-f", filepath.Join("/var/mail", w.WebUser))

	// userdel refuses while the user still owns processes (lingering FPM
	// workers, cron jobs, terminal or SSH sessions): terminate them
	// explicitly — politely first, then hard-kill whatever survived.
	_, _ = s.exec.RunSudo(ctx, "pkill", "-TERM", "-u", w.WebUser)
	time.Sleep(time.Second)
	_, _ = s.exec.RunSudo(ctx, "pkill", "-KILL", "-u", w.WebUser)

	// Remove the website user home, including all application files.
	homeDir := filepath.Join("/home", w.WebUser)
	if err := s.runSudoOK(ctx, "rm", "-rf", homeDir); err != nil {
		return fmt.Errorf("delete website files: %w", err)
	}

	// Remove the system user if it still exists, keeping retries idempotent.
	userResult, err := s.exec.RunSudo(ctx, "id", "-u", w.WebUser)
	if err != nil {
		return fmt.Errorf("check website user: %w", err)
	}
	if userResult.ExitCode == 0 {
		if err := s.runSudoOK(ctx, "userdel", w.WebUser); err != nil {
			return fmt.Errorf("delete website user: %w", err)
		}
	} else if userResult.ExitCode != 1 {
		return fmt.Errorf("check website user: %s", strings.TrimSpace(userResult.Stderr))
	}

	// userdel normally removes the matching group too, but a survivor (user
	// already gone, group left behind) blocks re-creating the same domain
	// later: useradd then exits 9 while the user is missing. Clear it.
	groupResult, err := s.exec.RunSudo(ctx, "getent", "group", w.WebUser)
	if err != nil {
		return fmt.Errorf("check website group: %w", err)
	}
	if groupResult.ExitCode == 0 {
		if err := s.runSudoOK(ctx, "groupdel", w.WebUser); err != nil {
			return fmt.Errorf("delete website group: %w", err)
		}
	}

	// Reload nginx.
	if err := s.reloadNginx(ctx); err != nil {
		return fmt.Errorf("delete website: %w", err)
	}

	// Delete DB records (domains cascade).
	_, err = s.db.ExecContext(ctx, `DELETE FROM websites WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete website: %w", err)
	}

	return nil
}

// suspendPageDir holds the page suspended sites serve; the suspended vhost
// template uses it as its root.
const (
	suspendPageDir  = "/var/www/jenderal-suspend"
	suspendPagePath = suspendPageDir + "/suspended.html"
)

// suspendError surfaces why a suspend or enable failed instead of the
// generic "check the panel log" message.
func suspendError(action string, err error) error {
	if err == nil {
		return nil
	}
	var domainErr *model.DomainError
	if errors.As(err, &domainErr) {
		return err
	}
	message := strings.TrimPrefix(err.Error(), action+": ")
	return model.NewDomainError("SERVICE_ERROR", action+" failed: "+message, err)
}

// writeSuspendedConfig replaces the site's enabled vhost with a placeholder
// that serves 503 + the suspension page, keeping each certified domain on
// its own certificate. The original symlink was moved aside by
// moveWebsiteConfigs; Enable deletes this file and moves the symlink back.
func (s *Service) writeSuspendedConfig(ctx context.Context, w model.Website) error {
	// /var/www is world-traversable, so the Nginx worker (www-data) can
	// always read the page; /etc/jenderal may not be.
	if err := s.runSudoOK(ctx, "mkdir", "-p", suspendPageDir); err != nil {
		return fmt.Errorf("create suspend page directory: %w", err)
	}
	pageTmp, err := os.CreateTemp("", "jenderal_suspend_page_*.html")
	if err != nil {
		return fmt.Errorf("create temp suspend page: %w", err)
	}
	pagePath := pageTmp.Name()
	defer os.Remove(pagePath)
	if _, err := pageTmp.WriteString(SuspendPageHTML); err != nil {
		pageTmp.Close()
		return fmt.Errorf("write temp suspend page: %w", err)
	}
	if err := pageTmp.Close(); err != nil {
		return fmt.Errorf("close temp suspend page: %w", err)
	}
	if err := s.runSudoOK(ctx, "cp", pagePath, suspendPagePath); err != nil {
		return fmt.Errorf("write suspend page: %w", err)
	}
	if err := s.runSudoOK(ctx, "chmod", "0644", suspendPagePath); err != nil {
		return fmt.Errorf("chmod suspend page: %w", err)
	}

	var aliases []string
	domains, err := s.getDomains(ctx, w.ID)
	if err != nil {
		return err
	}
	for _, d := range domains {
		if d.Type != "primary" {
			aliases = append(aliases, d.Name)
		}
	}
	certDomains, err := s.activeSSLDomains(ctx, w.ID)
	if err != nil {
		return err
	}

	content, err := RenderSuspendedVhost(SuspendedVhostData{
		Domain:      w.Domain,
		Aliases:     strings.Join(aliases, " "),
		CertDomains: certDomains,
		IPv6:        s.ipv6Available(),
	})
	if err != nil {
		return fmt.Errorf("render suspended vhost: %w", err)
	}

	tmpFile, err := os.CreateTemp("", "jenderal_suspend_*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	if _, err := tmpFile.WriteString(content); err != nil {
		tmpFile.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}

	result, err := s.exec.RunSudo(ctx, "cp", tmpPath, "/etc/nginx/sites-enabled/"+w.Domain)
	if err != nil {
		return fmt.Errorf("write suspended vhost: %w", err)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("write suspended vhost: %s", strings.TrimSpace(result.Stderr))
	}
	return nil
}

// Suspend suspends a website by renaming its nginx config.
func (s *Service) Suspend(ctx context.Context, id string) error {
	return suspendError("suspend website", s.suspend(ctx, id))
}

func (s *Service) suspend(ctx context.Context, id string) error {
	unlock := s.mutations.Lock(id)
	defer unlock()
	w, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if w.Status == "suspended" {
		return model.NewValidationError("website is already suspended")
	}

	if err := s.moveWebsiteConfigs(ctx, w, true); err != nil {
		return fmt.Errorf("suspend website: %w", err)
	}
	// Serve a "suspended" page instead of leaving the domain to fall back
	// to the default vhost (which leaks another site or the Ubuntu page).
	if err := s.writeSuspendedConfig(ctx, w); err != nil {
		s.restoreWebsiteConfigs(w, true)
		return fmt.Errorf("suspend website: %w", err)
	}
	if err := s.reloadNginx(ctx); err != nil {
		s.restoreWebsiteConfigs(w, true)
		return fmt.Errorf("suspend website: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.ExecContext(ctx,
		`UPDATE websites SET status = ?, updated_at = ? WHERE id = ?`,
		"suspended", now, id,
	)
	if err != nil {
		s.restoreWebsiteConfigs(w, true)
		return fmt.Errorf("update status: %w", err)
	}

	return nil
}

// Enable re-enables a suspended website.
func (s *Service) Enable(ctx context.Context, id string) error {
	return suspendError("enable website", s.enable(ctx, id))
}

func (s *Service) enable(ctx context.Context, id string) error {
	unlock := s.mutations.Lock(id)
	defer unlock()
	w, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if w.Status != "suspended" {
		return model.NewValidationError("website is not suspended")
	}

	// The suspend placeholder is a real file sitting where the symlink
	// belongs; remove it so the original symlink can move back.
	if err := s.runSudoOK(ctx, "rm", "-f", "/etc/nginx/sites-enabled/"+w.Domain); err != nil {
		return fmt.Errorf("enable website: %w", err)
	}
	if err := s.moveWebsiteConfigs(ctx, w, false); err != nil {
		return fmt.Errorf("enable website: %w", err)
	}
	if err := s.reloadNginx(ctx); err != nil {
		s.restoreWebsiteConfigs(w, false)
		return fmt.Errorf("enable website: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.ExecContext(ctx,
		`UPDATE websites SET status = ?, updated_at = ? WHERE id = ?`,
		"active", now, id,
	)
	if err != nil {
		s.restoreWebsiteConfigs(w, false)
		return fmt.Errorf("update status: %w", err)
	}

	return nil
}

// Retry resets a failed website to pending and re-queues provisioning.
func (s *Service) Retry(ctx context.Context, id string) error {
	unlock := s.mutations.Lock(id)
	defer unlock()
	w, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if w.Status != "failed" {
		return model.NewValidationError("only failed websites can be retried")
	}

	now := time.Now().UTC().Format(time.RFC3339)

	// Provisions that failed before long user names were capped may store
	// the legacy derivation, which useradd rejects; heal it so the retry
	// provisions with the capped name. useradd never created such a user,
	// so nothing on the system references the old name.
	if w.WebUser != DomainToUser(w.Domain) && w.WebUser == LegacyDomainToUser(w.Domain) {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE websites SET web_user = ?, updated_at = ? WHERE id = ?`,
			DomainToUser(w.Domain), now, id,
		); err != nil {
			return fmt.Errorf("heal web user: %w", err)
		}
		w.WebUser = DomainToUser(w.Domain)
	}

	_, err = s.db.ExecContext(ctx,
		`UPDATE websites SET status = ?, error_message = NULL, provision_stage = ?, updated_at = ? WHERE id = ?`,
		"pending", "queued", now, id,
	)
	if err != nil {
		return fmt.Errorf("update status: %w", err)
	}

	if s.prov != nil {
		if err := s.prov.Queue(ctx, id); err != nil {
			s.markProvisioningQueueFailed(id, err)
			return fmt.Errorf("queue website provisioning: %w", err)
		}
	}

	return nil
}

func (s *Service) markProvisioningQueueFailed(websiteID string, queueErr error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.db.ExecContext(ctx,
		`UPDATE websites SET status = 'failed', error_message = ?, provision_stage = 'queue failed', updated_at = ? WHERE id = ?`,
		limitProvisionError("queue provisioning failed: "+queueErr.Error()), time.Now().UTC().Format(time.RFC3339), websiteID)
}

// Config variants for GetConfig/SaveConfig: the plain HTTP vhost, or the
// TLS (HTTPS) vhost the ssl module writes next to it.
const (
	ConfigVariantHTTP = "http"
	ConfigVariantSSL  = "ssl"
)

// vhostConfigPath returns the nginx vhost file for the variant.
func vhostConfigPath(domain, variant string) string {
	if variant == ConfigVariantSSL {
		return "/etc/nginx/sites-available/" + domain + ".ssl"
	}
	return "/etc/nginx/sites-available/" + domain
}

// validConfigVariant accepts the two variants plus "" for backward
// compatibility with callers that predate the split.
func validConfigVariant(variant string) bool {
	return variant == "" || variant == ConfigVariantHTTP || variant == ConfigVariantSSL
}

// GetConfig returns the Nginx vhost configuration for a website. The ssl
// variant returns the HTTPS vhost; exists is false when the site has no TLS
// vhost yet because no certificate was issued.
func (s *Service) GetConfig(ctx context.Context, id, variant string) (string, bool, error) {
	if !validConfigVariant(variant) {
		return "", false, model.NewValidationError("unsupported config variant: " + variant)
	}
	w, err := s.Get(ctx, id)
	if err != nil {
		return "", false, err
	}

	confPath := vhostConfigPath(w.Domain, variant)
	probe, err := s.exec.RunSudo(ctx, "test", "-f", confPath)
	if err != nil {
		return "", false, fmt.Errorf("read vhost config: %w", err)
	}
	if probe == nil || probe.ExitCode != 0 {
		return "", false, nil
	}
	result, err := s.exec.RunSudo(ctx, "cat", confPath)
	if err != nil {
		return "", false, fmt.Errorf("read vhost config: %w", err)
	}
	if result.ExitCode != 0 {
		return "", false, fmt.Errorf("read vhost config: %s", strings.TrimSpace(result.Stderr))
	}
	return result.Stdout, true, nil
}

// SaveConfig saves an Nginx vhost configuration with validation and rollback.
// The ssl variant only accepts edits to an existing TLS vhost: that file is
// created together with the certificate, and saving one without it would
// break nginx on the missing key paths.
func (s *Service) SaveConfig(ctx context.Context, id, content, variant string) error {
	if !validConfigVariant(variant) {
		return model.NewValidationError("unsupported config variant: " + variant)
	}
	unlock := s.mutations.Lock(id)
	defer unlock()
	w, err := s.Get(ctx, id)
	if err != nil {
		return err
	}

	confPath := vhostConfigPath(w.Domain, variant)
	if variant == ConfigVariantSSL {
		probe, err := s.exec.RunSudo(ctx, "test", "-f", confPath)
		if err != nil {
			return fmt.Errorf("read vhost config: %w", err)
		}
		if probe == nil || probe.ExitCode != 0 {
			return model.NewValidationError("HTTPS is not configured for this website yet — issue a certificate first")
		}
	}
	bakPath := confPath + ".bak"
	tmpFile, err := os.CreateTemp("", "jenderal_website_vhost_*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	if _, err := tmpFile.WriteString(content); err != nil {
		tmpFile.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}

	// Backup current config.
	_, _ = s.exec.RunSudo(ctx, "cp", confPath, bakPath)

	// Copy temp to live.
	result, err := s.exec.RunSudo(ctx, "cp", tmpPath, confPath)
	if err != nil {
		return fmt.Errorf("write vhost config: %w", err)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("write vhost config: %s", strings.TrimSpace(result.Stderr))
	}

	// Validate.
	testResult, err := s.exec.RunSudo(ctx, "nginx", "-t")
	if err != nil {
		return fmt.Errorf("test nginx config: %w", err)
	}
	if testResult.ExitCode != 0 {
		// Restore from backup.
		_, _ = s.exec.RunSudo(ctx, "cp", bakPath, confPath)
		return model.NewDomainError("NGINX_CONFIG_INVALID",
			"nginx configuration is invalid: "+strings.TrimSpace(testResult.Stderr), nil)
	}

	// Reload nginx.
	_, _ = s.exec.RunSudo(ctx, "systemctl", "reload", "nginx")

	return nil
}

// SetNginxProfile sets the per-website nginx template override and regenerates
// the vhost config from the selected template. An empty profile returns to
// automatic selection based on the app type.
func (s *Service) SetNginxProfile(ctx context.Context, id, profile string) (model.Website, error) {
	if !IsValidNginxProfile(profile) {
		return model.Website{}, model.NewValidationError("unsupported nginx profile: " + profile)
	}
	if profile == "laravel-octane" {
		// The Octane profile needs a runtime (port, Caddyfile, systemd unit);
		// it is managed exclusively by EnableOctane.
		return model.Website{}, model.NewValidationError("enable Laravel Octane from the Octane card instead of switching the template")
	}

	unlock := s.mutations.Lock(id)
	defer unlock()

	current, err := s.Get(ctx, id)
	if err != nil {
		return model.Website{}, err
	}
	if !appTypeUsesPHP(current.AppType) && current.AppType != "static" {
		// App-proxy and reverse-proxy vhosts are generated from the app/upstream
		// settings; a PHP or static template would cut the site off.
		return model.Website{}, model.NewValidationError("nginx templates do not apply to " + current.AppType + " websites")
	}

	result, err := s.db.ExecContext(ctx,
		`UPDATE websites SET nginx_profile = ?, updated_at = ? WHERE id = ?`,
		profile, time.Now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return model.Website{}, fmt.Errorf("update nginx profile: %w", err)
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return model.Website{}, model.ErrNotFound
	}

	w, err := s.Get(ctx, id)
	if err != nil {
		return model.Website{}, err
	}

	if err := s.regenerateConfig(ctx, w, ""); err != nil {
		return model.Website{}, fmt.Errorf("regenerate vhost from template: %w", err)
	}

	return w, nil
}

// SetProxy updates the reverse-proxy upstream of a site and regenerates its
// vhost so the new target goes live immediately.
func (s *Service) SetProxy(ctx context.Context, id, scheme, host string, port int) (model.Website, error) {
	upstream, err := ValidateUpstream(scheme, host, port)
	if err != nil {
		return model.Website{}, err
	}

	unlock := s.mutations.Lock(id)
	defer unlock()

	result, err := s.db.ExecContext(ctx,
		`UPDATE websites SET proxy_scheme = ?, proxy_host = ?, proxy_port = ?, updated_at = ? WHERE id = ?`,
		upstream.Scheme, upstream.Host, upstream.Port, time.Now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return model.Website{}, fmt.Errorf("update proxy upstream: %w", err)
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return model.Website{}, model.ErrNotFound
	}

	w, err := s.Get(ctx, id)
	if err != nil {
		return model.Website{}, err
	}
	if err := s.regenerateConfig(ctx, w, ""); err != nil {
		return model.Website{}, fmt.Errorf("regenerate vhost for proxy upstream: %w", err)
	}

	return s.Get(ctx, id)
}

// AddDomain adds an alias or subdomain to a website and regenerates the nginx config.
func (s *Service) AddDomain(ctx context.Context, websiteID, name, domainType string) error {
	unlock := s.mutations.Lock(websiteID)
	defer unlock()
	name = strings.TrimSpace(strings.ToLower(name))
	if name == "" {
		return model.NewValidationError("domain name is required")
	}
	if !domainRegex.MatchString(name) {
		return model.NewValidationError("invalid domain name")
	}

	w, err := s.Get(ctx, websiteID)
	if err != nil {
		return err
	}

	if domainType == "" {
		domainType = "alias"
	}

	domainID := ulid.Make().String()
	now := time.Now().UTC().Format(time.RFC3339)

	_, err = s.db.ExecContext(ctx,
		`INSERT INTO domains (id, website_id, name, type, created_at)
		 VALUES (?, ?, ?, ?, ?)`,
		domainID, websiteID, name, domainType, now,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.NewValidationError("domain already exists")
		}
		return fmt.Errorf("insert domain: %w", err)
	}

	// Regenerate nginx config.
	if err := s.regenerateConfig(ctx, w, name); err != nil {
		return err
	}

	return nil
}

// RemoveDomain removes a domain from a website. Primary domains cannot be removed.
func (s *Service) RemoveDomain(ctx context.Context, websiteID, domainID string) error {
	unlock := s.mutations.Lock(websiteID)
	defer unlock()
	// Check domain type.
	var domainName, domainType string
	err := s.db.QueryRowContext(ctx,
		`SELECT name, type FROM domains WHERE id = ? AND website_id = ?`,
		domainID, websiteID,
	).Scan(&domainName, &domainType)
	if err != nil {
		if err == sql.ErrNoRows {
			return model.ErrNotFound
		}
		return fmt.Errorf("get domain: %w", err)
	}

	if domainType == "primary" {
		return model.NewValidationError("cannot remove primary domain")
	}
	var certificateCount int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ssl_certificates WHERE website_id = ? AND domain = ?`,
		websiteID, domainName,
	).Scan(&certificateCount); err != nil {
		return fmt.Errorf("check domain SSL certificate: %w", err)
	}
	if certificateCount > 0 {
		return model.NewValidationError("delete the domain's SSL certificate before removing the domain")
	}

	_, err = s.db.ExecContext(ctx,
		`DELETE FROM domains WHERE id = ? AND website_id = ?`,
		domainID, websiteID,
	)
	if err != nil {
		return fmt.Errorf("delete domain: %w", err)
	}

	// Regenerate nginx config.
	w, err := s.Get(ctx, websiteID)
	if err != nil {
		return err
	}
	if err := s.regenerateConfig(ctx, w, ""); err != nil {
		return err
	}

	return nil
}

// Count returns the total number of websites for dashboard use.
func (s *Service) Count(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM websites`).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count websites: %w", err)
	}
	return count, nil
}

// GetLogs returns the last N lines of a website-specific log file.
// logType can be "access", "error", or "octane". The Octane log prefers the
// app's octane-server log files and falls back to the systemd journal of the
// site's Octane unit.
func (s *Service) GetLogs(ctx context.Context, id, logType string, lines int) (string, error) {
	w, err := s.Get(ctx, id)
	if err != nil {
		return "", err
	}

	if logType != "access" && logType != "error" && logType != "octane" {
		return "", model.NewValidationError("log_type must be access, error, or octane")
	}

	if logType == "octane" {
		return s.getOctaneLogs(ctx, w, lines)
	}

	logDir := "/home/" + w.WebUser + "/logs"
	logPath := logDir + "/" + logType + ".log"

	result, err := s.exec.RunSudo(ctx, "tail", "-n", strconv.Itoa(lines), logPath)
	if err != nil {
		return "", fmt.Errorf("read %s log: %w", logType, err)
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("read %s log: %s", logType, strings.TrimSpace(result.Stderr))
	}
	return result.Stdout, nil
}

// getOctaneLogs tails the newest octane-server log file, or the unit journal
// when no file log exists yet.
func (s *Service) getOctaneLogs(ctx context.Context, w model.Website, lines int) (string, error) {
	projectRoot, _, _, err := octanePaths(w)
	if err != nil {
		return "", err
	}
	latest := fmt.Sprintf("ls -1t %s/storage/logs/octane-server-*.log 2>/dev/null | head -n 1", projectRoot)
	result, err := s.exec.RunSudo(ctx, "bash", "-c", latest)
	if err != nil {
		return "", fmt.Errorf("find octane log: %w", err)
	}
	if result.ExitCode == 0 {
		if path := strings.TrimSpace(result.Stdout); path != "" {
			content, err := s.exec.RunSudo(ctx, "tail", "-n", strconv.Itoa(lines), path)
			if err != nil {
				return "", fmt.Errorf("read octane log: %w", err)
			}
			if content.ExitCode == 0 {
				return content.Stdout, nil
			}
		}
	}
	// Fall back to the journal of the Octane unit.
	journal, err := s.exec.RunSudo(ctx, "journalctl", "-u", octaneUnitName(w.ID),
		"-n", strconv.Itoa(lines), "--no-pager")
	if err != nil {
		return "", fmt.Errorf("read octane journal: %w", err)
	}
	if journal.ExitCode != 0 {
		return "", fmt.Errorf("read octane journal: %s", strings.TrimSpace(journal.Stderr))
	}
	return journal.Stdout, nil
}

// regenerateConfig rebuilds the nginx vhost config and reloads nginx.
// renderVhostFor renders the site's HTTP vhost from its current settings
// and domains.
func (s *Service) renderVhostFor(ctx context.Context, w model.Website) (string, error) {
	domains, err := s.getDomains(ctx, w.ID)
	if err != nil {
		return "", err
	}
	var aliases []string
	for _, d := range domains {
		if d.Type != "primary" {
			aliases = append(aliases, d.Name)
		}
	}

	logDir := "/home/" + w.WebUser + "/logs"
	redirectDomains, err := s.activeSSLDomains(ctx, w.ID)
	if err != nil {
		return "", err
	}

	vhostData := VhostData{
		Domain:            w.Domain,
		Aliases:           strings.Join(aliases, " "),
		DocumentRoot:      w.DocumentRoot,
		ACMEChallengeRoot: DefaultACMEChallengeRoot,
		LogDir:            logDir,
		PHPVersion:        w.PHPVersion,
		AppType:           w.AppType,
		Profile:           NginxProfileForWebsite(w),
		IPv6:              s.ipv6Available(),
		RedirectDomains:   redirectDomains,
		ForceHTTPS:        w.ForceHTTPS,
		SecurityInclude:   "/etc/nginx/jenderal/security/sites/" + w.ID + ".conf",
		CustomInclude:     CustomRulesInclude(w.ID),
		OctanePort:        w.OctanePort,
		AppPort:           w.AppPort,
		ProxyScheme:       w.ProxyScheme,
		ProxyHost:         w.ProxyHost,
		ProxyPort:         w.ProxyPort,
	}

	content, err := RenderVhost(vhostData)
	if err != nil {
		return "", fmt.Errorf("render vhost: %w", err)
	}
	return content, nil
}

func (s *Service) regenerateConfig(ctx context.Context, w model.Website, _ string) error {
	content, err := s.renderVhostFor(ctx, w)
	if err != nil {
		return err
	}

	confPath := "/etc/nginx/sites-available/" + w.Domain
	tmpFile, err := os.CreateTemp("", "jenderal_website_regen_*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	if _, err := tmpFile.WriteString(content); err != nil {
		tmpFile.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}

	result, err := s.exec.RunSudo(ctx, "cp", tmpPath, confPath)
	if err != nil {
		return fmt.Errorf("write vhost config: %w", err)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("write vhost config: %s", strings.TrimSpace(result.Stderr))
	}

	// The TLS vhost embeds the document root too; re-render it so HTTPS
	// follows the HTTP vhost to the new root. A regeneration failure
	// surfaces to the caller so the admin knows HTTPS is still on the old
	// root.
	if s.tlsRegen != nil {
		if err := s.tlsRegen.RegenerateTLSVhost(ctx, w.ID); err != nil {
			return fmt.Errorf("regenerate TLS vhost: %w", err)
		}
	}

	_, _ = s.exec.RunSudo(ctx, "systemctl", "reload", "nginx")

	return nil
}

// writeFPMPool renders and installs the site's PHP-FPM pool for its current
// PHP version, mirroring what provisioning writes. Callers restart the
// matching php-fpm service afterwards so the pool's socket appears.
func (s *Service) writeFPMPool(ctx context.Context, w model.Website) error {
	pool, err := loadFPMPool(ctx, s.db, w.ID)
	if err != nil {
		return err
	}
	return s.installFPMPool(ctx, w, pool)
}

// tlsVhostRegenerator is the ssl capability the website service needs when
// the vhost is regenerated: the TLS vhost embeds the document root, so it
// must be re-rendered alongside the HTTP vhost.
type tlsVhostRegenerator interface {
	RegenerateTLSVhost(ctx context.Context, websiteID string) error
}

// SetTLSVhostRegenerator wires the SSL service so document-root changes also
// regenerate the HTTPS vhost.
func (s *Service) SetTLSVhostRegenerator(regen tlsVhostRegenerator) {
	s.tlsRegen = regen
}

// SetForceHTTPS toggles the HTTP→HTTPS redirect for certified domains and
// regenerates the HTTP vhost accordingly. With the flag off, certified
// domains keep serving plain HTTP; visitors opt into HTTPS themselves.
func (s *Service) SetForceHTTPS(ctx context.Context, websiteID string, enabled bool) (model.Website, error) {
	w, err := s.Get(ctx, websiteID)
	if err != nil {
		return model.Website{}, err
	}

	if _, err := s.db.ExecContext(ctx,
		`UPDATE websites SET force_https = ?, updated_at = ? WHERE id = ?`,
		boolToInt(enabled), time.Now().UTC().Format(time.RFC3339), websiteID,
	); err != nil {
		return model.Website{}, fmt.Errorf("set force https: %w", err)
	}

	w.ForceHTTPS = enabled
	if err := s.regenerateConfig(ctx, w, ""); err != nil {
		return model.Website{}, fmt.Errorf("regenerate vhost: %w", err)
	}
	return w, nil
}

func (s *Service) activeSSLDomains(ctx context.Context, websiteID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT domain FROM ssl_certificates WHERE website_id = ? AND status = 'active' ORDER BY domain`,
		websiteID,
	)
	if err != nil {
		return nil, fmt.Errorf("get active SSL domains: %w", err)
	}
	defer rows.Close()

	var domains []string
	for rows.Next() {
		var domain string
		if err := rows.Scan(&domain); err != nil {
			return nil, fmt.Errorf("scan active SSL domain: %w", err)
		}
		domains = append(domains, domain)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("get active SSL domains: %w", err)
	}
	return domains, nil
}

func (s *Service) sslDomains(ctx context.Context, websiteID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT sc.domain, CASE WHEN d.id IS NULL THEN 0 ELSE 1 END
		 FROM ssl_certificates AS sc
		 LEFT JOIN domains AS d ON d.website_id = sc.website_id AND d.name = sc.domain
		 WHERE sc.website_id = ? ORDER BY sc.domain`,
		websiteID,
	)
	if err != nil {
		return nil, fmt.Errorf("get website SSL domains: %w", err)
	}
	defer rows.Close()

	var domains []string
	for rows.Next() {
		var domain string
		var registered int
		if err := rows.Scan(&domain, &registered); err != nil {
			return nil, fmt.Errorf("scan website SSL domain: %w", err)
		}
		if registered == 0 {
			return nil, fmt.Errorf("delete website: certificate domain %q is not registered to the website", domain)
		}
		domains = append(domains, domain)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("get website SSL domains: %w", err)
	}
	return domains, nil
}

func (s *Service) moveWebsiteConfigs(ctx context.Context, w model.Website, suspend bool) error {
	sslDomains, err := s.activeSSLDomains(ctx, w.ID)
	if err != nil {
		return err
	}
	paths := []string{"/etc/nginx/sites-enabled/" + w.Domain}
	for _, domain := range sslDomains {
		paths = append(paths, "/etc/nginx/sites-enabled/"+domain+".ssl")
	}

	moved := make([][2]string, 0, len(paths))
	for _, path := range paths {
		from, to := path, path+".suspended"
		if !suspend {
			from, to = to, from
		}
		result, moveErr := s.exec.RunSudo(ctx, "mv", from, to)
		if moveErr != nil || result.ExitCode != 0 {
			for i := len(moved) - 1; i >= 0; i-- {
				_, _ = s.exec.RunSudo(ctx, "mv", moved[i][1], moved[i][0])
			}
			if moveErr != nil {
				return moveErr
			}
			return fmt.Errorf("move %s: %s", from, strings.TrimSpace(result.Stderr))
		}
		moved = append(moved, [2]string{from, to})
	}
	return nil
}

func (s *Service) reloadNginx(ctx context.Context) error {
	result, err := s.exec.RunSudo(ctx, "systemctl", "reload", "nginx")
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("reload nginx: %s", strings.TrimSpace(result.Stderr))
	}
	return nil
}

func (s *Service) runSudoOK(ctx context.Context, name string, args ...string) error {
	result, err := s.exec.RunSudo(ctx, name, args...)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		message := strings.TrimSpace(result.Stderr)
		if message == "" {
			message = fmt.Sprintf("exit status %d", result.ExitCode)
		}
		return fmt.Errorf("%s: %s", name, message)
	}
	return nil
}

func safeDomainComponent(domain string) bool {
	return domainRegex.MatchString(domain) && filepath.Base(domain) == domain && domain != "." && domain != ".."
}

func (s *Service) restoreWebsiteConfigs(w model.Website, previousSuspend bool) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_ = s.moveWebsiteConfigs(cleanupCtx, w, !previousSuspend)
	_ = s.reloadNginx(cleanupCtx)
}

// getDomains returns all domains for a website.
func (s *Service) getDomains(ctx context.Context, websiteID string) ([]model.Domain, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, website_id, name, type, created_at FROM domains WHERE website_id = ? ORDER BY created_at`,
		websiteID,
	)
	if err != nil {
		return nil, fmt.Errorf("get domains: %w", err)
	}
	defer rows.Close()

	var domains []model.Domain
	for rows.Next() {
		d, err := scanDomain(rows)
		if err != nil {
			return nil, fmt.Errorf("scan domain: %w", err)
		}
		domains = append(domains, d)
	}

	return domains, rows.Err()
}

// scanner is an interface satisfied by both *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// scanWebsite scans a single website row from *sql.Row.
func scanWebsite(row *sql.Row) (model.Website, error) {
	var w model.Website
	var phpVersion, errorMessage, framework, frameworkVersion, frontendStack, inertiaAdapter, projectVariant, setupMode, provisionStage, provisionLog sql.NullString
	var sslEnabled, forceHTTPS, octaneEnabled int
	var createdStr, updatedStr string

	err := row.Scan(
		&w.ID, &w.Domain, &w.AppType, &phpVersion,
		&w.NodeVersion, &w.DocumentRoot, &w.WebUser, &w.Status, &errorMessage,
		&sslEnabled, &forceHTTPS, &framework, &frameworkVersion, &frontendStack, &inertiaAdapter,
		&projectVariant, &setupMode, &provisionStage, &provisionLog,
		&w.NginxProfile, &w.GitRepo, &w.GitBranch, &w.DeployWebhookToken, &w.AppRuntime, &w.AppPort, &w.AppStartCommand, &w.AppBuildCommand, &octaneEnabled, &w.OctanePort, &w.OctaneWorkers, &w.ProxyScheme, &w.ProxyHost, &w.ProxyPort, &w.CreatedBy, &createdStr, &updatedStr, &w.UserDomain,
	)
	if err != nil {
		return w, err
	}

	w.PHPVersion = phpVersion.String
	w.ErrorMessage = errorMessage.String
	assignProfileFields(&w, framework, frameworkVersion, frontendStack, inertiaAdapter, projectVariant, setupMode, provisionStage, provisionLog)
	w.SSLEnabled = sslEnabled == 1
	w.ForceHTTPS = forceHTTPS == 1
	w.OctaneEnabled = octaneEnabled == 1
	w.DeployWebhookEnabled = w.DeployWebhookToken != ""
	w.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
	w.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)

	return w, nil
}

// scanWebsiteRows scans a single website row from *sql.Rows.
func scanWebsiteRows(rows *sql.Rows) (model.Website, error) {
	var w model.Website
	var phpVersion, errorMessage, framework, frameworkVersion, frontendStack, inertiaAdapter, projectVariant, setupMode, provisionStage, provisionLog sql.NullString
	var sslEnabled, forceHTTPS, octaneEnabled int
	var createdStr, updatedStr string

	err := rows.Scan(
		&w.ID, &w.Domain, &w.AppType, &phpVersion,
		&w.NodeVersion, &w.DocumentRoot, &w.WebUser, &w.Status, &errorMessage,
		&sslEnabled, &forceHTTPS, &framework, &frameworkVersion, &frontendStack, &inertiaAdapter,
		&projectVariant, &setupMode, &provisionStage, &provisionLog,
		&w.NginxProfile, &w.GitRepo, &w.GitBranch, &w.DeployWebhookToken, &w.AppRuntime, &w.AppPort, &w.AppStartCommand, &w.AppBuildCommand, &octaneEnabled, &w.OctanePort, &w.OctaneWorkers, &w.ProxyScheme, &w.ProxyHost, &w.ProxyPort, &w.CreatedBy, &createdStr, &updatedStr, &w.UserDomain,
	)
	if err != nil {
		return w, err
	}

	w.PHPVersion = phpVersion.String
	w.ErrorMessage = errorMessage.String
	assignProfileFields(&w, framework, frameworkVersion, frontendStack, inertiaAdapter, projectVariant, setupMode, provisionStage, provisionLog)
	w.SSLEnabled = sslEnabled == 1
	w.ForceHTTPS = forceHTTPS == 1
	w.OctaneEnabled = octaneEnabled == 1
	w.DeployWebhookEnabled = w.DeployWebhookToken != ""
	w.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
	w.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)

	return w, nil
}

func assignProfileFields(w *model.Website, framework, frameworkVersion, frontendStack, inertiaAdapter, projectVariant, setupMode, provisionStage, provisionLog sql.NullString) {
	w.Framework = valueOr(framework.String, "none")
	w.FrameworkVersion = frameworkVersion.String
	w.FrontendStack = frontendStack.String
	w.InertiaAdapter = inertiaAdapter.String
	w.ProjectVariant = valueOr(projectVariant.String, "empty")
	w.SetupMode = valueOr(setupMode.String, SetupConfigOnly)
	w.ProvisionStage = provisionStage.String
	w.ProvisionLog = provisionLog.String
}

// scanDomain scans a single domain row from *sql.Rows.
func scanDomain(rows *sql.Rows) (model.Domain, error) {
	var d model.Domain
	var createdStr string

	err := rows.Scan(&d.ID, &d.WebsiteID, &d.Name, &d.Type, &createdStr)
	if err != nil {
		return d, err
	}

	d.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)

	return d, nil
}

// boolToInt converts a bool to 0 or 1 for SQLite storage.
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// nullableString returns nil if s is empty, otherwise returns s.
func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
