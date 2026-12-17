package website

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

// domainSSL is the ssl capability a primary-domain change needs: the old
// domain's certificates are removed with it, and a new certificate is
// requested for the new domain when the site had HTTPS.
type domainSSL interface {
	RemoveDomainCertificates(ctx context.Context, websiteID, domain string) (bool, error)
	Issue(ctx context.Context, websiteID, domain string) (model.SSLCertificate, error)
}

// SetDomainSSL wires the SSL service used by ChangeDomain.
func (s *Service) SetDomainSSL(d domainSSL) {
	s.domainSSL = d
}

// renameIssueTimeout bounds the background Let's Encrypt request that
// follows a domain change.
const renameIssueTimeout = 10 * time.Minute

// ChangeDomainResult tells the caller what happened to HTTPS.
type ChangeDomainResult struct {
	Website model.Website `json:"website"`
	// SSLRequested is true when the site had HTTPS on the old domain and a
	// Let's Encrypt certificate is now being requested for the new one.
	SSLRequested bool `json:"ssl_requested"`
}

// ChangeDomain replaces a website's primary domain. The site's system user,
// home directory and files stay as they are (their names are internal); the
// nginx vhost, PHP-FPM pool and backup targets move to the new domain and the
// old domain is removed completely, certificates included. Only this site's
// files and pools are touched, and nginx/PHP-FPM are reloaded gracefully so
// other sites keep serving. Any failure before the switch is committed puts
// the old domain back.
func (s *Service) ChangeDomain(ctx context.Context, id, newDomain string) (ChangeDomainResult, error) {
	newDomain = strings.TrimSuffix(strings.TrimSpace(strings.ToLower(newDomain)), ".")
	if newDomain == "" {
		return ChangeDomainResult{}, model.NewValidationError("domain is required")
	}
	if !domainRegex.MatchString(newDomain) || !strings.Contains(newDomain, ".") || !safeDomainComponent(newDomain) {
		return ChangeDomainResult{}, model.NewValidationError("invalid domain name")
	}

	unlock := s.mutations.Lock(id)
	defer unlock()

	w, err := s.Get(ctx, id)
	if err != nil {
		return ChangeDomainResult{}, err
	}
	oldDomain := w.Domain
	if newDomain == oldDomain {
		return ChangeDomainResult{}, model.NewValidationError("the new domain is the same as the current domain")
	}
	if w.Status != "active" {
		return ChangeDomainResult{}, model.NewValidationError("the domain can only be changed while the website is active (status: " + w.Status + ")")
	}
	if !safeDomainComponent(oldDomain) {
		return ChangeDomainResult{}, fmt.Errorf("change domain: unsafe stored domain %q", oldDomain)
	}
	if w.PHPVersion != "" && !phpVersionRegex.MatchString(w.PHPVersion) {
		return ChangeDomainResult{}, fmt.Errorf("change domain: unsafe stored PHP version %q", w.PHPVersion)
	}

	// The new domain may already be an alias of this same site (it is then
	// promoted); it must not belong to any other site.
	aliasID, err := s.checkDomainAvailable(ctx, id, newDomain)
	if err != nil {
		return ChangeDomainResult{}, err
	}
	for _, path := range []string{
		filepath.Join("/etc/nginx/sites-available", newDomain),
		filepath.Join("/etc/nginx/sites-available", newDomain+".ssl"),
	} {
		if probe, err := s.exec.RunSudo(ctx, "test", "-e", path); err == nil && probe != nil && probe.ExitCode == 0 {
			return ChangeDomainResult{}, model.NewValidationError("an nginx configuration for " + newDomain + " already exists (" + path + ")")
		}
	}

	// 1. Certificates of the old domain go away with it; their removal
	//    re-renders the HTTP vhost without the HTTPS redirect.
	hadSSL := false
	if s.domainSSL != nil {
		hadSSL, err = s.domainSSL.RemoveDomainCertificates(ctx, id, oldDomain)
		if err != nil {
			return ChangeDomainResult{}, fmt.Errorf("remove the SSL certificate of %s: %w", oldDomain, err)
		}
	}

	// 2. Switch the domain in the database.
	if err := s.storeDomainChange(ctx, w, newDomain, aliasID); err != nil {
		return ChangeDomainResult{}, err
	}
	renamed, err := s.Get(ctx, id)
	if err != nil {
		_ = s.revertDomainChange(w, newDomain, aliasID)
		return ChangeDomainResult{}, err
	}

	// 3. Install the new-domain pool and vhost next to the old ones and let
	//    php-fpm/nginx validate them before anything old is removed.
	if err := s.installRenamedConfig(ctx, renamed, oldDomain); err != nil {
		s.rollbackDomainChange(w, renamed, aliasID)
		return ChangeDomainResult{}, err
	}

	// 4. Committed: remove every config file named after the old domain.
	//    Certificates of aliases stay; their HTTPS vhost is re-rendered under
	//    the new domain's name (it runs its own nginx -t and reload).
	s.removeOldDomainConfig(ctx, w)
	if s.tlsRegen != nil {
		if err := s.tlsRegen.RegenerateTLSVhost(ctx, id); err != nil {
			slog.Warn("re-render HTTPS vhost of the aliases after domain change", "website", id, "error", err)
		}
	}
	if w.PHPVersion != "" {
		if err := s.runSudoOK(ctx, "systemctl", "reload", "php"+w.PHPVersion+"-fpm"); err != nil {
			slog.Warn("reload PHP-FPM after domain change", "website", id, "error", err)
		}
	}
	if err := s.reloadNginx(ctx); err != nil {
		slog.Warn("reload nginx after domain change", "website", id, "error", err)
	}

	// Backups and schedules address websites by domain.
	for _, table := range []string{"backups", "backup_schedules"} {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE `+table+` SET target = ? WHERE type = 'website' AND target = ?`, newDomain, oldDomain); err != nil {
			slog.Warn("update backup targets after domain change", "table", table, "error", err)
		}
	}

	result := ChangeDomainResult{Website: renamed}
	if hadSSL && s.domainSSL != nil {
		result.SSLRequested = true
		ssl := s.domainSSL
		go func() {
			issueCtx, cancel := context.WithTimeout(context.Background(), renameIssueTimeout)
			defer cancel()
			cert, err := ssl.Issue(issueCtx, id, newDomain)
			if err != nil || cert.Status == "failed" {
				slog.Warn("certificate for the new domain could not be issued", "website", id, "domain", newDomain, "error", err)
			}
		}()
	}
	return result, nil
}

// checkDomainAvailable rejects a domain used by another website. When it is
// an alias of this website, the alias row ID is returned so the rename can
// promote it; an alias carrying a certificate must be cleaned up first.
func (s *Service) checkDomainAvailable(ctx context.Context, websiteID, domain string) (string, error) {
	var owner string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM websites WHERE domain = ?`, domain).Scan(&owner)
	if err == nil {
		return "", model.NewValidationError(domain + " is already used by another website")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("check domain: %w", err)
	}
	var aliasID, aliasSite string
	err = s.db.QueryRowContext(ctx, `SELECT id, website_id FROM domains WHERE name = ?`, domain).Scan(&aliasID, &aliasSite)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("check domain: %w", err)
	}
	if aliasSite != websiteID {
		return "", model.NewValidationError(domain + " is already used by another website")
	}
	var certs int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM ssl_certificates WHERE website_id = ? AND domain = ?`, websiteID, domain).Scan(&certs); err != nil {
		return "", fmt.Errorf("check domain certificate: %w", err)
	}
	if certs > 0 {
		return "", model.NewValidationError(domain + " is an alias of this website with its own SSL certificate; delete that certificate first")
	}
	return aliasID, nil
}

// storeDomainChange switches websites.domain and the primary domains row in
// one transaction. user_domain keeps the domain the system user was derived
// from, so the user-name safety checks still recognise the site's user.
func (s *Service) storeDomainChange(ctx context.Context, w model.Website, newDomain, aliasID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("change domain: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339)
	if aliasID != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM domains WHERE id = ? AND website_id = ?`, aliasID, w.ID); err != nil {
			return fmt.Errorf("promote alias: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE websites SET user_domain = COALESCE(NULLIF(user_domain, ''), domain), domain = ?, updated_at = ? WHERE id = ?`,
		newDomain, now, w.ID); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.NewValidationError(newDomain + " is already used by another website")
		}
		return fmt.Errorf("change domain: %w", err)
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE domains SET name = ? WHERE website_id = ? AND type = 'primary'`, newDomain, w.ID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.NewValidationError(newDomain + " is already used by another website")
		}
		return fmt.Errorf("change primary domain: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO domains (id, website_id, name, type, created_at) VALUES (?, ?, ?, 'primary', ?)`,
			"dom-"+w.ID, w.ID, newDomain, now); err != nil {
			return fmt.Errorf("record primary domain: %w", err)
		}
	}
	return tx.Commit()
}

// revertDomainChange restores the old domain in the database. It uses a
// fresh context: the request may already be cancelled.
func (s *Service) revertDomainChange(w model.Website, newDomain, aliasID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE websites SET domain = ? WHERE id = ?`, w.Domain, w.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE domains SET name = ? WHERE website_id = ? AND type = 'primary'`, w.Domain, w.ID); err != nil {
		return err
	}
	if aliasID != "" {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO domains (id, website_id, name, type, created_at) VALUES (?, ?, ?, 'alias', ?)`,
			aliasID, w.ID, newDomain, time.Now().UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// installRenamedConfig writes the new-domain PHP-FPM pool and HTTP vhost
// and validates both. The old files stay in place until this succeeds.
func (s *Service) installRenamedConfig(ctx context.Context, w model.Website, oldDomain string) error {
	if w.PHPVersion != "" {
		pool, err := loadFPMPool(ctx, s.db, w.ID)
		if err != nil {
			return err
		}
		if err := s.installFPMPool(ctx, w, pool); err != nil {
			return err
		}
		if err := s.runSudoOK(ctx, "php-fpm"+w.PHPVersion, "-t"); err != nil {
			return model.NewValidationError("php-fpm rejected the pool for the new domain: " + err.Error())
		}
		// Graceful: the other pools keep their workers; the new socket appears.
		if err := s.runSudoOK(ctx, "systemctl", "reload", "php"+w.PHPVersion+"-fpm"); err != nil {
			return fmt.Errorf("reload PHP %s-FPM: %w", w.PHPVersion, err)
		}
	}

	// The WordPress hardening include is named after the domain: copy it
	// to the new name so the new vhost keeps the same rules.
	oldHardening := wpHardeningPath(oldDomain)
	if probe, err := s.exec.RunSudo(ctx, "test", "-f", oldHardening); err == nil && probe != nil && probe.ExitCode == 0 {
		if err := s.runSudoOK(ctx, "cp", "-a", oldHardening, wpHardeningPath(w.Domain)); err != nil {
			return fmt.Errorf("copy WordPress hardening rules: %w", err)
		}
	}

	// Custom rules may point fastcgi_pass at the pool socket, which is
	// named after the domain.
	if err := s.renameCustomRulesSocket(ctx, w, oldDomain); err != nil {
		return err
	}

	content, err := s.renderVhostFor(ctx, w)
	if err != nil {
		return err
	}
	confPath := filepath.Join("/etc/nginx/sites-available", w.Domain)
	if err := s.installPoolFile(ctx, confPath, content); err != nil {
		return fmt.Errorf("write vhost for %s: %w", w.Domain, err)
	}
	if err := s.runSudoOK(ctx, "ln", "-sfn", confPath, filepath.Join("/etc/nginx/sites-enabled", w.Domain)); err != nil {
		return fmt.Errorf("enable vhost for %s: %w", w.Domain, err)
	}
	result, err := s.exec.RunSudo(ctx, "nginx", "-t")
	if err != nil {
		return fmt.Errorf("nginx config test: %w", err)
	}
	if result.ExitCode != 0 {
		return model.NewValidationError("nginx rejected the configuration for " + w.Domain + ": " + strings.TrimSpace(result.Stderr))
	}
	return nil
}

// rollbackDomainChange removes the new-domain files and restores the old
// domain in the database; the old files were never touched.
func (s *Service) rollbackDomainChange(old, renamed model.Website, aliasID string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, _ = s.exec.RunSudo(ctx, "rm", "-f",
		filepath.Join("/etc/nginx/sites-enabled", renamed.Domain),
		filepath.Join("/etc/nginx/sites-available", renamed.Domain),
		wpHardeningPath(renamed.Domain))
	if renamed.PHPVersion != "" {
		_, _ = s.exec.RunSudo(ctx, "rm", "-f", fpmPoolPath(renamed))
		_, _ = s.exec.RunSudo(ctx, "systemctl", "reload", "php"+renamed.PHPVersion+"-fpm")
	}
	if err := s.revertDomainChange(old, renamed.Domain, aliasID); err != nil {
		slog.Error("restore the old domain after a failed domain change", "website", old.ID, "error", err)
	}
	_, _ = s.exec.RunSudo(ctx, "systemctl", "reload", "nginx")
}

// removeOldDomainConfig deletes every config file named after the old
// domain. Paths are built from the validated old domain only.
func (s *Service) removeOldDomainConfig(ctx context.Context, old model.Website) {
	paths := []string{
		filepath.Join("/etc/nginx/sites-enabled", old.Domain),
		filepath.Join("/etc/nginx/sites-available", old.Domain),
		filepath.Join("/etc/nginx/sites-enabled", old.Domain+".ssl"),
		filepath.Join("/etc/nginx/sites-available", old.Domain+".ssl"),
	}
	if old.PHPVersion != "" {
		paths = append(paths, fpmPoolPath(old))
	}
	paths = append(paths, wpHardeningPath(old.Domain))
	for _, path := range paths {
		if err := s.runSudoOK(ctx, "rm", "-f", path); err != nil {
			slog.Warn("remove old domain config", "path", path, "error", err)
		}
	}
}

// websiteUserKnown reports whether the site's stored user is one the panel
// derived for it: from the current domain, or from the domain the user was
// created with before the primary domain was changed.
func websiteUserKnown(webUser, domain, userDomain string) bool {
	if knownWebUser(webUser, domain) {
		return true
	}
	return userDomain != "" && knownWebUser(webUser, userDomain)
}

// renameCustomRulesSocket rewrites the old pool socket in the site's custom
// rules to the new domain's socket.
func (s *Service) renameCustomRulesSocket(ctx context.Context, w model.Website, oldDomain string) error {
	if w.PHPVersion == "" {
		return nil
	}
	var content string
	err := s.db.QueryRowContext(ctx, `SELECT content FROM website_nginx_custom WHERE website_id = ?`, w.ID).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read custom rules: %w", err)
	}
	oldSock := "unix:/run/php/php" + w.PHPVersion + "-fpm-" + oldDomain + ".sock"
	if !strings.Contains(content, oldSock) {
		return nil
	}
	updated, err := NormalizeCustomRules(strings.ReplaceAll(content, oldSock, "unix:"+customRuleScopeFor(w).FastCGISocket), customRuleScopeFor(w))
	if err != nil {
		return err
	}
	if err := s.installPoolFile(ctx, CustomRulesPath(w.ID), updated); err != nil {
		return fmt.Errorf("update custom rules: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE website_nginx_custom SET content = ? WHERE website_id = ?`, updated, w.ID); err != nil {
		return fmt.Errorf("update custom rules: %w", err)
	}
	return nil
}
