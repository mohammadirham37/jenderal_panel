// Package paneldomain serves the panel itself over HTTPS on a chosen domain:
// it writes an nginx vhost that reverse-proxies to the local panel port,
// obtains a Let's Encrypt certificate for the domain, rewrites the vhost to
// HTTPS (keeping websocket and ACME support), renews the certificate before
// expiry, and can remove everything again.
package paneldomain

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/model"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/ssl"
	"github.com/mohammadirham37/jenderal_panel/internal/taskrunner"
)

const (
	// Upstream is the local panel address the vhost proxies to. The installer
	// serves the panel with TLS on this port (self-signed certificate), so
	// the proxy scheme is chosen from the panel config at startup via
	// SetUpstreamScheme — defaulting to plain HTTP only when TLS is off.
	Upstream = "127.0.0.1:8443"

	// certDir holds the panel domain certificate and key.
	certDir  = "/var/lib/jenderal/panel-domain"
	certFile = certDir + "/panel.crt"
	keyFile  = certDir + "/panel.key"

	acmeWebroot = "/var/lib/jenderal/acme-challenges"

	settingDomain  = "panel_domain"
	settingEmail   = "panel_domain_email"
	settingEnabled = "panel_domain_enabled"

	// restoreMaxMBSetting is owned by the dbmanager module (restore upload
	// cap); the vhost's client_max_body_size must mirror it or nginx would
	// reject uploads the panel itself would accept.
	restoreMaxMBSetting = "databases.restore_max_mb"
	defaultBodySize     = "2g"

	renewBefore = 30 * 24 * time.Hour
	vhostSuffix = ".conf"
)

var domainRegex = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// Status is the API view of the panel domain configuration.
type Status struct {
	Domain       string `json:"domain"`
	Email        string `json:"email"`
	Enabled      bool   `json:"enabled"`
	VhostPresent bool   `json:"vhost_present"`
	CertExpiry   string `json:"cert_expiry,omitempty"`
}

// Service manages the panel domain vhost, certificate, and renewal.
type Service struct {
	db             *sql.DB
	exec           executor.CommandExecutor
	audit          *audit.Service
	tasks          *taskrunner.Runner
	upstreamScheme string

	// statFile and readFile access the certificate as the panel's own
	// (non-root) user; tests replace them to simulate permission errors.
	statFile func(string) (os.FileInfo, error)
	readFile func(string) ([]byte, error)
}

// NewService creates a new paneldomain Service.
func NewService(db *sql.DB, exec executor.CommandExecutor, auditSvc *audit.Service) *Service {
	return &Service{db: db, exec: exec, audit: auditSvc, statFile: os.Stat, readFile: os.ReadFile}
}

// SetTaskRunner wires the task runner so setup/renew run as visible tasks.
func (s *Service) SetTaskRunner(tr *taskrunner.Runner) { s.tasks = tr }

// SetUpstreamScheme sets how nginx reaches the panel upstream: "https" when
// the panel itself serves TLS on the upstream port (the installer's default,
// with a self-signed certificate), "http" otherwise.
func (s *Service) SetUpstreamScheme(scheme string) { s.upstreamScheme = scheme }

func (s *Service) upstreamURL() string {
	if s.upstreamScheme == "https" {
		return "https://" + Upstream
	}
	return "http://" + Upstream
}

func vhostAvailablePath(domain string) string {
	return "/etc/nginx/sites-available/jenderal-panel-" + domain + vhostSuffix
}

func vhostEnabledPath(domain string) string {
	return "/etc/nginx/sites-enabled/jenderal-panel-" + domain + vhostSuffix
}

func (s *Service) loadConfig(ctx context.Context) (domain, email string, enabled bool, err error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT key, value FROM settings WHERE key IN (?, ?, ?)`,
		settingDomain, settingEmail, settingEnabled)
	if err != nil {
		return "", "", false, fmt.Errorf("read panel domain config: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return "", "", false, err
		}
		switch key {
		case settingDomain:
			domain = value
		case settingEmail:
			email = value
		case settingEnabled:
			enabled = value == "1"
		}
	}
	return domain, email, enabled, rows.Err()
}

func (s *Service) saveSettings(ctx context.Context, pairs map[string]string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	for key, value := range pairs {
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
			key, value, now,
		); err != nil {
			return fmt.Errorf("save %s: %w", key, err)
		}
	}
	return nil
}

// Status reports the current panel domain configuration and certificate
// expiry (parsed from the installed certificate when present).
func (s *Service) Status(ctx context.Context) (Status, error) {
	domain, email, enabled, err := s.loadConfig(ctx)
	if err != nil {
		return Status{}, err
	}
	st := Status{Domain: domain, Email: email, Enabled: enabled}
	if domain != "" {
		if _, err := os.Stat(vhostAvailablePath(domain)); err == nil {
			st.VhostPresent = true
		}
	}
	if data, err := s.readCert(ctx); err == nil {
		if block, _ := pem.Decode(data); block != nil {
			if leaf, err := x509.ParseCertificate(block.Bytes); err == nil {
				st.CertExpiry = leaf.NotAfter.UTC().Format(time.RFC3339)
			}
		}
	}
	return st, nil
}

// ─── Vhost rendering ──────────────────────────────────────────────

var wsVarSanitizer = regexp.MustCompile(`[^a-zA-Z0-9_]`)

// wsMapVar names the panel vhost's WebSocket map variable. The domain part
// is capped (readable prefix + hash) so a long domain cannot overflow
// nginx's variables_hash_bucket_size.
func wsMapVar(domain string, tls bool) string {
	part := wsVarSanitizer.ReplaceAllString(domain, "_")
	if len(part) > 24 {
		sum := sha256.Sum256([]byte(domain))
		part = part[:13] + "_" + hex.EncodeToString(sum[:5])
	}
	if tls {
		return "$jenderal_ws_" + part + "_wss"
	}
	return "$jenderal_ws_" + part
}

const proxyLocation = `    location / {
        proxy_pass http://` + Upstream + `;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 300s;
        proxy_send_timeout 300s;
    }`

func acmeLocation(webroot string) string {
	return `    location ^~ /.well-known/acme-challenge/ {
        root ` + webroot + `;
        try_files $uri =404;
    }`
}

// proxyTLSVerifyOff disables upstream certificate verification when nginx
// proxies over HTTPS — the panel's certificate is self-signed, so verifying
// it would break every request.
func proxyTLSVerifyOff(upstream string) string {
	if strings.HasPrefix(upstream, "https://") {
		return "        proxy_ssl_verify off;\n"
	}
	return ""
}

// renderHTTPVhost renders the port-80 vhost: ACME challenges plus a plain
// proxy so the domain works even before the certificate exists.
func renderHTTPVhost(domain, webroot, upstream, bodySize string) string {
	mapVar := wsMapVar(domain, false)
	return `# Managed by Jenderal Panel (panel domain)
map $http_upgrade ` + mapVar + ` {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name ` + domain + `;

` + acmeLocation(webroot) + `

    location / {
        proxy_pass ` + upstream + `;
        proxy_http_version 1.1;
` + proxyTLSVerifyOff(upstream) + `        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection ` + mapVar + `;
        # must match the panel's own restore upload cap
        client_max_body_size ` + bodySize + `;
        proxy_read_timeout 7200s;
    }
}
`
}

// renderTLSVhost renders the final vhost: the port-80 server (ACME +
// plain proxy so renewals keep working) plus the HTTPS server. One file
// must carry both — a TLS-only vhost would strand HTTP-01 renewals on the
// default port-80 server of whichever site claims it.
func renderTLSVhost(domain, upstream, certPath, keyPath, webroot, bodySize string) string {
	mapVar := wsMapVar(domain, true)
	return `# Managed by Jenderal Panel (panel domain)
map $http_upgrade ` + mapVar + ` {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name ` + domain + `;

` + acmeLocation(webroot) + `

    location / {
        proxy_pass ` + upstream + `;
        proxy_http_version 1.1;
` + proxyTLSVerifyOff(upstream) + `        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection ` + mapVar + `;
        # must match the panel's own restore upload cap
        client_max_body_size ` + bodySize + `;
        proxy_read_timeout 7200s;
    }
}

server {
    listen 443 ssl;
    server_name ` + domain + `;

    ssl_certificate ` + certPath + `;
    ssl_certificate_key ` + keyPath + `;
    ssl_protocols TLSv1.2 TLSv1.3;

` + acmeLocation(webroot) + `

    location / {
        proxy_pass ` + upstream + `;
        proxy_http_version 1.1;
` + proxyTLSVerifyOff(upstream) + `        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection ` + mapVar + `;
        # must match the panel's own restore upload cap
        client_max_body_size ` + bodySize + `;
        proxy_read_timeout 7200s;
        proxy_send_timeout 300s;
    }
}
`
}

// ─── Nginx helpers ────────────────────────────────────────────────

// writeSudoFile creates the file's parent directory and writes content via
// tee as root, surfacing a non-zero exit code (the executor reports it in
// Result instead of returning an error, so tee failures are otherwise silent).
func (s *Service) writeSudoFile(ctx context.Context, path, content string) error {
	dir := filepath.Dir(path)
	if result, err := s.exec.RunSudo(ctx, "mkdir", "-p", dir); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	} else if result.ExitCode != 0 {
		return fmt.Errorf("create %s: %s", dir, strings.TrimSpace(result.Stderr))
	}
	result, err := s.exec.RunSudoWithInput(ctx, content, "tee", path)
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("write %s: %s", path, strings.TrimSpace(result.Stderr))
	}
	return nil
}

// writeVhostTested writes content to the vhost path, runs nginx -t, and
// restores the previous file when the test fails.
func (s *Service) writeVhostTested(ctx context.Context, path, content string) error {
	previous := ""
	if result, err := s.exec.RunSudo(ctx, "cat", path); err == nil && result.ExitCode == 0 {
		previous = result.Stdout
	}
	if err := s.writeSudoFile(ctx, path, content); err != nil {
		return fmt.Errorf("write vhost: %w", err)
	}
	if err := s.testAndRestoreNginx(ctx, path, previous); err != nil {
		return err
	}
	return nil
}

func (s *Service) removeVhostTested(ctx context.Context, path string) error {
	previous := ""
	if result, err := s.exec.RunSudo(ctx, "cat", path); err == nil && result.ExitCode == 0 {
		previous = result.Stdout
	}
	_, _ = s.exec.RunSudo(ctx, "rm", "-f", path)
	if err := s.testAndRestoreNginx(ctx, path, previous); err != nil {
		return err
	}
	return nil
}

// testAndRestoreNginx validates the nginx configuration, restoring fallback
// content (when non-empty) if the test fails.
func (s *Service) testAndRestoreNginx(ctx context.Context, restoredPath, fallbackContent string) error {
	result, err := s.exec.RunSudo(ctx, "nginx", "-t")
	if err != nil {
		return fmt.Errorf("run nginx -t: %w", err)
	}
	if result.ExitCode != 0 {
		if fallbackContent != "" {
			_ = s.writeSudoFile(ctx, restoredPath, fallbackContent)
		} else {
			_, _ = s.exec.RunSudo(ctx, "rm", "-f", restoredPath)
		}
		_, _ = s.exec.RunSudo(ctx, "nginx", "-t")
		return fmt.Errorf("nginx -t failed: %s", strings.TrimSpace(result.Stderr))
	}
	return nil
}

func (s *Service) reloadNginx(ctx context.Context) error {
	result, err := s.exec.RunSudo(ctx, "systemctl", "reload", "nginx")
	if err != nil {
		return fmt.Errorf("reload nginx: %w", err)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("reload nginx failed: %s", strings.TrimSpace(result.Stderr))
	}
	return nil
}

func (s *Service) enableVhost(ctx context.Context, domain string) error {
	if _, err := s.exec.RunSudo(ctx, "ln", "-sf",
		vhostAvailablePath(domain), vhostEnabledPath(domain)); err != nil {
		return fmt.Errorf("enable vhost: %w", err)
	}
	return nil
}

// ─── Setup / Disable / Renew ──────────────────────────────────────

var panelDomainRegex = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// Setup provisions the panel domain end to end as a background task: HTTP
// vhost, certificate, HTTPS vhost. The domain/email are persisted up front
// so status reflects the intent even before the task finishes.
func (s *Service) Setup(ctx context.Context, domain, email string) (string, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	email = strings.TrimSpace(email)
	if !panelDomainRegex.MatchString(domain) {
		return "", model.NewValidationError("invalid panel domain: " + domain)
	}
	if email == "" {
		return "", model.NewValidationError("email is required for the certificate")
	}
	if err := s.saveSettings(ctx, map[string]string{
		settingDomain:  domain,
		settingEmail:   email,
		settingEnabled: "1",
	}); err != nil {
		return "", err
	}

	if s.tasks == nil {
		return "", model.NewDomainError("TASK_RUNNER_UNAVAILABLE", "task runner is not available", nil)
	}
	return s.tasks.RunFuncWithOptions(
		taskrunner.Options{Name: "Set up panel domain " + domain, Module: "settings", Timeout: 30 * time.Minute},
		func(taskCtx context.Context, write func(string)) error {
			return s.setup(taskCtx, domain, email, write)
		}), nil
}

func (s *Service) setup(ctx context.Context, domain, email string, write func(string)) error {
	webroot := acmeWebroot
	vhostPath := vhostAvailablePath(domain)
	upstream := s.upstreamURL()

	// 1. HTTP vhost (ACME + proxy), tested and reloaded.
	write("Writing HTTP vhost…")
	if err := s.writeVhostTested(ctx, vhostPath, renderHTTPVhost(domain, webroot, upstream, s.bodySize(ctx))); err != nil {
		return err
	}
	if err := s.enableVhost(ctx, domain); err != nil {
		return err
	}
	if err := s.reloadNginx(ctx); err != nil {
		return err
	}

	// 2. Certificate via HTTP-01 webroot through the shared ACME account.
	write("Requesting Let's Encrypt certificate (make sure the DNS A record points here)…")
	if _, err := os.Stat(webroot); err != nil {
		if _, err := s.exec.RunSudo(ctx, "mkdir", "-p", webroot); err != nil {
			return fmt.Errorf("create acme webroot: %w", err)
		}
	}
	lego := ssl.NewLegoClient(email, "/var/lib/jenderal/acme")
	certPEM, keyPEM, err := lego.ObtainCertificate(domain, webroot)
	if err != nil && !s.existingCertValidFor(ctx, domain) {
		return fmt.Errorf("obtain certificate: %w", err)
	}
	keptExisting := err != nil

	if keptExisting {
		// A re-setup must not strip a working HTTPS vhost because a new
		// certificate could not be obtained: finish with the certificate
		// already on disk; the renewal sweep will retry later.
		write("Could not obtain a new certificate (" + strings.TrimSpace(err.Error()) + "); keeping the existing one…")
	} else {
		if err := s.installCertificate(ctx, certPEM, keyPEM); err != nil {
			return err
		}
	}

	// 3. HTTPS vhost.
	write("Writing HTTPS vhost…")
	if err := s.writeVhostTested(ctx, vhostPath, renderTLSVhost(domain, upstream, certFile, keyFile, webroot, s.bodySize(ctx))); err != nil {
		return err
	}
	if err := s.reloadNginx(ctx); err != nil {
		return err
	}

	write("Panel domain ready: https://" + domain)
	return nil
}

// installCertificate writes the certificate and key as root and applies the
// expected permissions: the certificate (public) must be readable by the
// panel's non-root user for status, renewal and vhost refresh; the key stays
// root-only (nginx reads it as root).
func (s *Service) installCertificate(ctx context.Context, certPEM, keyPEM []byte) error {
	if err := s.writeSudoFile(ctx, certFile, string(certPEM)); err != nil {
		return err
	}
	if err := s.writeSudoFile(ctx, keyFile, string(keyPEM)); err != nil {
		return err
	}
	return s.applyCertPermissions(ctx)
}

// applyCertPermissions sets 0755 on the certificate directory, 0644 on the
// certificate and 0600 on the key. Installs from before this fix created
// the directory 0700 and the certificate 0600 (root-only), which the panel
// user cannot read.
func (s *Service) applyCertPermissions(ctx context.Context) error {
	for _, step := range []struct{ mode, path string }{
		{"0755", certDir},
		{"0644", certFile},
		{"0600", keyFile},
	} {
		result, err := s.exec.RunSudo(ctx, "chmod", step.mode, step.path)
		if err != nil {
			return fmt.Errorf("chmod %s %s: %w", step.mode, step.path, err)
		}
		if result.ExitCode != 0 {
			return fmt.Errorf("chmod %s %s: %s", step.mode, step.path, strings.TrimSpace(result.Stderr))
		}
	}
	return nil
}

// certPresent reports whether the certificate exists. A permission error
// (an install from before the permission fix) is repaired once and the
// check retried; any error other than "does not exist" is returned so
// callers never mistake an unreadable certificate for a missing one.
func (s *Service) certPresent(ctx context.Context) (bool, error) {
	_, err := s.statFile(certFile)
	if errors.Is(err, os.ErrPermission) {
		if herr := s.applyCertPermissions(ctx); herr != nil {
			return false, fmt.Errorf("%w (repair failed: %v)", err, herr)
		}
		_, err = s.statFile(certFile)
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

// readCert reads the certificate, repairing its permissions once when the
// panel user is denied access.
func (s *Service) readCert(ctx context.Context) ([]byte, error) {
	data, err := s.readFile(certFile)
	if errors.Is(err, os.ErrPermission) {
		if herr := s.applyCertPermissions(ctx); herr != nil {
			return nil, fmt.Errorf("%w (repair failed: %v)", err, herr)
		}
		data, err = s.readFile(certFile)
	}
	return data, err
}

// existingCertValidFor reports whether a certificate already installed at
// certFile is still current and covers the domain (from an earlier setup).
func (s *Service) existingCertValidFor(ctx context.Context, domain string) bool {
	data, err := s.readCert(ctx)
	if err != nil {
		return false
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return false
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false
	}
	if time.Now().After(leaf.NotAfter) {
		return false
	}
	return leaf.VerifyHostname(domain) == nil
}

// Disable removes the panel domain vhost and marks the feature off. The
// certificate files are kept on disk (harmless, useful for re-setup).
func (s *Service) Disable(ctx context.Context, domain string) error {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		return model.NewValidationError("panel domain is not configured")
	}
	if err := s.removeVhostTested(ctx, vhostEnabledPath(domain)); err != nil {
		return err
	}
	if err := s.removeVhostTested(ctx, vhostAvailablePath(domain)); err != nil {
		return err
	}
	if err := s.reloadNginx(ctx); err != nil {
		return err
	}
	if err := s.saveSettings(ctx, map[string]string{settingEnabled: "0"}); err != nil {
		return err
	}
	_ = s.audit.Log(ctx, audit.LogEntry{Action: "panel_domain_disable", Module: "settings", Target: domain, Detail: "removed panel domain vhost"})
	return nil
}

// Renew re-obtains the certificate for the configured panel domain and
// reloads nginx. No vhost changes are needed.
func (s *Service) Renew(ctx context.Context) (string, error) {
	domain, email, enabled, err := s.loadConfig(ctx)
	if err != nil {
		return "", err
	}
	if !enabled || domain == "" {
		return "", model.NewValidationError("panel domain is not enabled")
	}
	if s.tasks == nil {
		return "", model.NewDomainError("TASK_RUNNER_UNAVAILABLE", "task runner is not available", nil)
	}
	return s.tasks.RunFuncWithOptions(
		taskrunner.Options{Name: "Renew panel domain certificate", Module: "settings", Timeout: 30 * time.Minute},
		func(taskCtx context.Context, write func(string)) error {
			webroot := acmeWebroot
			lego := ssl.NewLegoClient(email, "/var/lib/jenderal/acme")
			write("Requesting renewed certificate…")
			certPEM, keyPEM, err := lego.ObtainCertificate(domain, webroot)
			if err != nil {
				return fmt.Errorf("obtain certificate: %w", err)
			}
			if err := s.installCertificate(taskCtx, certPEM, keyPEM); err != nil {
				return err
			}
			if err := s.reloadNginx(taskCtx); err != nil {
				return err
			}
			write("Certificate renewed.")
			return nil
		}), nil
}

// Start launches the daily renewal sweep: when the installed certificate
// expires within 30 days, it is renewed automatically. On startup it also
// re-renders an existing vhost when it no longer matches the current
// template, so panel updates that change vhost directives take effect
// without a manual re-setup.
func (s *Service) Start(ctx context.Context) {
	go func() {
		s.refreshVhost(context.Background())
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.renewIfDue(context.Background())
			}
		}
	}()
}

// bodySize renders the nginx value matching the panel's restore upload cap:
// "<MB>m" when the setting holds a usable megabyte count, the historical 2g
// otherwise — the default must render exactly like the pre-setting vhosts so
// existing installs are not rewritten on upgrade.
func (s *Service) bodySize(ctx context.Context) string {
	rows, err := s.db.QueryContext(ctx,
		`SELECT value FROM settings WHERE key = ?`, restoreMaxMBSetting)
	if err != nil {
		return defaultBodySize
	}
	defer rows.Close()
	var raw string
	if !rows.Next() {
		return defaultBodySize
	}
	if err := rows.Scan(&raw); err != nil {
		return defaultBodySize
	}
	var mb int
	if _, err := fmt.Sscanf(raw, "%d", &mb); err != nil || mb < 1 || mb > 102400 {
		return defaultBodySize
	}
	return fmt.Sprintf("%dm", mb)
}

// RefreshVhost rewrites the panel domain vhost when the rendered template no
// longer matches the one on disk (e.g. after the restore upload limit
// changed). Best-effort: a missing or disabled vhost is a no-op.
func (s *Service) RefreshVhost(ctx context.Context) {
	s.refreshVhost(ctx)
}

// refreshVhost rewrites the panel domain vhost when it differs from the
// currently rendered template (HTTP-only while no certificate exists, TLS
// otherwise). A vhost that was never written by Setup is left alone.
func (s *Service) refreshVhost(ctx context.Context) {
	domain, _, enabled, err := s.loadConfig(ctx)
	if err != nil || !enabled || domain == "" {
		return
	}
	path := vhostAvailablePath(domain)
	result, err := s.exec.RunSudo(ctx, "cat", path)
	if err != nil || result.ExitCode != 0 || result.Stdout == "" {
		return
	}
	upstream := s.upstreamURL()
	bodySize := s.bodySize(ctx)
	// An unreadable certificate is not a missing one: never downgrade a
	// working HTTPS vhost to HTTP-only because the check itself failed.
	hasCert, err := s.certPresent(ctx)
	if err != nil {
		log.Printf("panel domain vhost refresh skipped: cannot check certificate: %v", err)
		return
	}
	desired := renderHTTPVhost(domain, acmeWebroot, upstream, bodySize)
	if hasCert {
		desired = renderTLSVhost(domain, upstream, certFile, keyFile, acmeWebroot, bodySize)
	}
	if strings.TrimSpace(result.Stdout) == strings.TrimSpace(desired) {
		return
	}
	if err := s.writeVhostTested(ctx, path, desired); err != nil {
		log.Printf("panel domain vhost refresh: %v", err)
		return
	}
	if err := s.enableVhost(ctx, domain); err != nil {
		log.Printf("panel domain vhost refresh: %v", err)
		return
	}
	if err := s.reloadNginx(ctx); err != nil {
		log.Printf("panel domain vhost refresh: %v", err)
		return
	}
	log.Printf("panel domain vhost refreshed for %s", domain)
}

func (s *Service) renewIfDue(ctx context.Context) {
	domain, _, enabled, err := s.loadConfig(ctx)
	if err != nil || !enabled || domain == "" {
		return
	}
	data, err := s.readCert(ctx)
	if err != nil {
		log.Printf("panel domain renewal check: %v", err)
		return
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return
	}
	if time.Until(leaf.NotAfter) > renewBefore {
		return
	}
	if _, err := s.Renew(ctx); err != nil {
		log.Printf("panel domain renewal: %v", err)
	}
}
