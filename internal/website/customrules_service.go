package website

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

// CustomRulesView is what the Config tab shows to the site owner.
type CustomRulesView struct {
	Content       string   `json:"content"`
	UpdatedAt     string   `json:"updated_at,omitempty"`
	Allowed       []string `json:"allowed_directives"`
	Home          string   `json:"home"`
	Upstreams     []string `json:"upstreams"`
	FastCGISocket string   `json:"fastcgi_socket,omitempty"`
}

// customRuleScopeFor derives what the site's rules may refer to.
func customRuleScopeFor(w model.Website) customRuleScope {
	scope := customRuleScope{Home: "/home/" + w.WebUser}
	add := func(u string) {
		for _, existing := range scope.Upstreams {
			if existing == u {
				return
			}
		}
		scope.Upstreams = append(scope.Upstreams, u)
	}
	if w.AppPort > 0 {
		add("http://127.0.0.1:" + strconv.Itoa(w.AppPort))
	}
	if w.OctanePort > 0 {
		add("http://127.0.0.1:" + strconv.Itoa(w.OctanePort))
	}
	if w.ProxyHost != "" && w.ProxyPort > 0 {
		if upstream, err := ValidateUpstream(w.ProxyScheme, w.ProxyHost, w.ProxyPort); err == nil {
			add(upstream.Target())
		}
	}
	if w.PHPVersion != "" {
		scope.FastCGISocket = "/run/php/php" + w.PHPVersion + "-fpm-" + w.Domain + ".sock"
	}
	return scope
}

// GetCustomRules returns the site's stored custom nginx rules.
func (s *Service) GetCustomRules(ctx context.Context, id string) (CustomRulesView, error) {
	w, err := s.Get(ctx, id)
	if err != nil {
		return CustomRulesView{}, err
	}
	scope := customRuleScopeFor(w)
	view := CustomRulesView{
		Allowed:       CustomRulesAllowedDirectives(),
		Home:          scope.Home,
		Upstreams:     scope.Upstreams,
		FastCGISocket: scope.FastCGISocket,
	}
	if view.Upstreams == nil {
		view.Upstreams = []string{}
	}
	err = s.db.QueryRowContext(ctx,
		`SELECT content, updated_at FROM website_nginx_custom WHERE website_id = ?`, id).Scan(&view.Content, &view.UpdatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return CustomRulesView{}, fmt.Errorf("read custom rules: %w", err)
	}
	return view, nil
}

// SaveCustomRules validates the owner's rules, installs them as the site's
// root-owned snippet and reloads nginx. A config nginx rejects is rolled
// back to the previous snippet, so a bad rule never takes any site down.
func (s *Service) SaveCustomRules(ctx context.Context, id, content string) (CustomRulesView, error) {
	unlock := s.mutations.Lock(id)
	w, err := s.Get(ctx, id)
	if err != nil {
		unlock()
		return CustomRulesView{}, err
	}
	if w.Status != "active" {
		unlock()
		return CustomRulesView{}, model.NewValidationError("custom rules can only be changed while the website is active")
	}
	canonical, err := NormalizeCustomRules(content, customRuleScopeFor(w))
	if err != nil {
		unlock()
		return CustomRulesView{}, err
	}
	if err := s.applyCustomRules(ctx, w, canonical); err != nil {
		unlock()
		return CustomRulesView{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO website_nginx_custom (website_id, content, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(website_id) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`,
		id, canonical, now); err != nil {
		unlock()
		return CustomRulesView{}, fmt.Errorf("save custom rules: %w", err)
	}
	unlock()
	return s.GetCustomRules(ctx, id)
}

// applyCustomRules installs canonical as the site's snippet, makes sure the
// vhosts include it, and validates with nginx -t; on rejection the previous
// snippet is restored. The caller holds the website lock.
func (s *Service) applyCustomRules(ctx context.Context, w model.Website, canonical string) error {
	path := CustomRulesPath(w.ID)
	backup := path + ".jenderal-previous"
	if err := s.runSudoOK(ctx, "/usr/bin/install", "-d", "-m", "0755", customRulesDir); err != nil {
		return fmt.Errorf("create custom rules directory: %w", err)
	}
	hadPrevious := false
	if probe, err := s.exec.RunSudo(ctx, "test", "-f", path); err == nil && probe != nil && probe.ExitCode == 0 {
		if err := s.runSudoOK(ctx, "cp", "-a", path, backup); err != nil {
			return fmt.Errorf("back up custom rules: %w", err)
		}
		hadPrevious = true
	}
	restore := func() {
		if hadPrevious {
			_, _ = s.exec.RunSudo(ctx, "cp", "-a", backup, path)
		} else {
			_, _ = s.exec.RunSudo(ctx, "rm", "-f", path)
		}
		_, _ = s.exec.RunSudo(ctx, "rm", "-f", backup)
	}

	if canonical == "" {
		if err := s.runSudoOK(ctx, "rm", "-f", path); err != nil {
			restore()
			return fmt.Errorf("remove custom rules: %w", err)
		}
	} else if err := s.installPoolFile(ctx, path, canonical); err != nil {
		restore()
		return fmt.Errorf("write custom rules: %w", err)
	}

	// Vhosts written before this feature lack the include; re-render them
	// from the site's settings once.
	if canonical != "" && !s.vhostIncludesCustomRules(ctx, w) {
		if err := s.regenerateConfig(ctx, w, ""); err != nil {
			restore()
			return fmt.Errorf("add the custom rules include to the vhost: %w", err)
		}
	}

	result, err := s.exec.RunSudo(ctx, "nginx", "-t")
	if err != nil || result == nil || result.ExitCode != 0 {
		restore()
		detail := "nginx config test failed"
		if result != nil && strings.TrimSpace(result.Stderr) != "" {
			detail = strings.TrimSpace(result.Stderr)
		} else if err != nil {
			detail = err.Error()
		}
		return model.NewDomainError("NGINX_CONFIG_INVALID", "nginx rejected the custom rules: "+detail, nil)
	}
	_, _ = s.exec.RunSudo(ctx, "rm", "-f", backup)
	return s.reloadNginx(ctx)
}

// vhostIncludesCustomRules reports whether the site's HTTP vhost already
// carries the custom rules include.
func (s *Service) vhostIncludesCustomRules(ctx context.Context, w model.Website) bool {
	result, err := s.exec.RunSudo(ctx, "grep", "-qF", CustomRulesInclude(w.ID),
		filepath.Join("/etc/nginx/sites-available", w.Domain))
	return err == nil && result != nil && result.ExitCode == 0
}
