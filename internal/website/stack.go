package website

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

// ChangeStackRequest selects the technology a website switches to. It uses
// the same template vocabulary as website creation; the switch is always
// config-only, so the site's files are never replaced or installed over.
type ChangeStackRequest struct {
	Template         string  `json:"template"`
	PHPVersion       string  `json:"php_version"`
	NodeVersion      string  `json:"node_version"`
	FrameworkVersion string  `json:"framework_version"`
	FrontendStack    string  `json:"frontend_stack"`
	InertiaAdapter   string  `json:"inertia_adapter"`
	ProxyScheme      string  `json:"proxy_scheme"`
	ProxyHost        string  `json:"proxy_host"`
	ProxyPort        FlexInt `json:"proxy_port"`
}

// appServiceTypes run behind the app-proxy profile with a jenderal-app unit.
var appServiceTypes = map[string]bool{"node": true, "go": true, "python": true, "deno": true, "bun": true}

// ChangeStack switches a website to another technology (for example Laravel
// to Go) while keeping its account, home directory, domains, certificates and
// files. The runtime belonging to the old technology (PHP-FPM pool, Octane
// unit, app service) is retired only after nginx serves the new one.
func (s *Service) ChangeStack(ctx context.Context, id string, req ChangeStackRequest) (model.Website, error) {
	unlock := s.mutations.Lock(id)
	defer unlock()

	old, err := s.Get(ctx, id)
	if err != nil {
		return model.Website{}, err
	}
	if old.Status != "active" && old.Status != "failed" {
		return model.Website{}, model.NewValidationError("cannot change the technology while the website is " + old.Status)
	}

	template := strings.TrimSpace(req.Template)
	if template == "laravel-octane" {
		return model.Website{}, model.NewValidationError("switch to Laravel first, then enable Octane from the Octane card")
	}
	phpVersion := strings.TrimSpace(req.PHPVersion)
	if !templateUsesPHP(template) {
		phpVersion = ""
	} else if template != "static" && phpVersion == "" {
		phpVersion = old.PHPVersion
		if phpVersion == "" {
			phpVersion = "8.2"
		}
	}
	profile, err := ResolveProfile(CreateRequest{
		Template:         template,
		PHPVersion:       phpVersion,
		NodeVersion:      req.NodeVersion,
		FrameworkVersion: req.FrameworkVersion,
		FrontendStack:    req.FrontendStack,
		InertiaAdapter:   req.InertiaAdapter,
		SetupMode:        SetupConfigOnly,
	})
	if err != nil {
		return model.Website{}, err
	}
	if err := s.validateRuntimeRequirements(ctx, phpVersion, profile); err != nil {
		return model.Website{}, err
	}

	next := old
	next.AppType = profile.AppType
	next.PHPVersion = phpVersion
	next.Framework = profile.Framework
	next.FrameworkVersion = profile.FrameworkVersion
	next.FrontendStack = profile.FrontendStack
	next.InertiaAdapter = profile.InertiaAdapter
	next.ProjectVariant = profile.ProjectVariant
	next.SetupMode = SetupConfigOnly
	next.NginxProfile = ""
	next.OctaneEnabled = false
	next.DocumentRoot = "/home/" + old.WebUser + "/" + profile.RelativeDocumentRoot
	if profile.NodeVersion != "" || appServiceTypes[profile.AppType] {
		next.NodeVersion = profile.NodeVersion
	}

	// App settings: keep the user's commands when the runtime stays the
	// same, otherwise start from the template defaults.
	sameRuntime := old.AppType == profile.AppType && effectiveRuntime(old) == effectiveRuntime(model.Website{AppType: profile.AppType, AppRuntime: profile.AppRuntime})
	if !sameRuntime {
		next.AppRuntime = profile.AppRuntime
		next.AppStartCommand = profile.AppStartCommand
		next.AppBuildCommand = profile.AppBuildCommand
	}
	if !appServiceTypes[next.AppType] {
		next.AppRuntime, next.AppStartCommand, next.AppBuildCommand = "", "", ""
	}

	if profile.AppType == "reverse-proxy" {
		upstream, err := ValidateUpstream(req.ProxyScheme, req.ProxyHost, int(req.ProxyPort))
		if err != nil {
			return model.Website{}, err
		}
		next.ProxyScheme, next.ProxyHost, next.ProxyPort = upstream.Scheme, upstream.Host, upstream.Port
	}

	if appServiceTypes[next.AppType] && next.AppPort <= 0 {
		port, err := s.allocateAppPort(ctx)
		if err != nil {
			return model.Website{}, err
		}
		next.AppPort = port
	}

	if next.AppType == old.AppType && next.PHPVersion == old.PHPVersion && next.DocumentRoot == old.DocumentRoot &&
		next.Framework == old.Framework && next.FrameworkVersion == old.FrameworkVersion &&
		next.AppRuntime == old.AppRuntime && next.ProxyHost == old.ProxyHost && next.ProxyPort == old.ProxyPort &&
		next.ProxyScheme == old.ProxyScheme && next.NodeVersion == old.NodeVersion && next.FrontendStack == old.FrontendStack && next.InertiaAdapter == old.InertiaAdapter &&
		NginxProfileForWebsite(next) == NginxProfileForWebsite(old) {
		return model.Website{}, model.NewValidationError("the website already uses this technology")
	}

	// The new document root must exist before nginx points at it. Created as
	// the site account so existing content and ownership are untouched.
	if err := s.ensureSiteDir(ctx, next); err != nil {
		return model.Website{}, stackError(err)
	}

	// Prepare the new runtime before the vhost references it.
	if appTypeUsesPHP(next.AppType) && next.PHPVersion != "" {
		if err := s.writeFPMPool(ctx, next); err != nil {
			return model.Website{}, stackError(fmt.Errorf("write PHP-FPM pool: %w", err))
		}
		if err := s.runSudoOK(ctx, "systemctl", "restart", "php"+next.PHPVersion+"-fpm"); err != nil {
			return model.Website{}, stackError(fmt.Errorf("restart PHP %s-FPM: %w", next.PHPVersion, err))
		}
	}
	oldHadApp := appServiceTypes[old.AppType]
	if oldHadApp {
		// The unit name is per website: stop the old process before the
		// new unit (or none) takes its place.
		removeAppUnit(ctx, s.exec, old.ID)
	}
	if appServiceTypes[next.AppType] && strings.TrimSpace(next.AppStartCommand) != "" {
		if err := writeAppUnitFiles(ctx, s.exec, next); err != nil {
			return model.Website{}, stackError(fmt.Errorf("write app service: %w", err))
		}
	}

	if err := s.persistStack(ctx, next); err != nil {
		return model.Website{}, stackError(err)
	}
	if err := s.regenerateConfig(ctx, next, ""); err != nil {
		s.restoreStack(ctx, old)
		return model.Website{}, stackError(fmt.Errorf("regenerate vhost: %w", err))
	}
	if err := s.runSudoOK(ctx, "nginx", "-t"); err != nil {
		s.restoreStack(ctx, old)
		return model.Website{}, stackError(fmt.Errorf("nginx rejected the new configuration: %w", err))
	}

	// nginx serves the new stack now: retire what only the old one used.
	if old.OctaneEnabled || NginxProfileForWebsite(old) == "laravel-octane" {
		_ = removeOctaneAssets(ctx, s.exec, old.ID)
		_, _ = s.exec.RunSudo(ctx, "rm", "-rf", filepath.Join("/etc/jenderal/octane", old.ID))
	}
	oldPHP := appTypeUsesPHP(old.AppType) && old.PHPVersion != ""
	newPHP := appTypeUsesPHP(next.AppType) && next.PHPVersion != ""
	if oldPHP && (!newPHP || old.PHPVersion != next.PHPVersion) && phpVersionRegex.MatchString(old.PHPVersion) {
		oldPool := filepath.Join("/etc/php", old.PHPVersion, "fpm/pool.d", old.Domain+".conf")
		_, _ = s.exec.RunSudo(ctx, "rm", "-f", oldPool)
		_, _ = s.exec.RunSudo(ctx, "systemctl", "reload", "php"+old.PHPVersion+"-fpm")
	}
	s.ensureSitePHPCLI(ctx, next)
	if s.prov != nil {
		_ = s.prov.RestoreServingAccess(ctx, next.ID)
	}

	return s.Get(ctx, id)
}

// effectiveRuntime resolves the legacy empty app_runtime of app sites.
func effectiveRuntime(w model.Website) string {
	if w.AppRuntime != "" {
		return w.AppRuntime
	}
	if w.AppType == "go" {
		return "go"
	}
	if w.AppType == "node" {
		return "node"
	}
	return w.AppRuntime
}

// ensureSiteDir creates the document root (and its parents inside the home)
// as the site account; existing directories are left as they are.
func (s *Service) ensureSiteDir(ctx context.Context, w model.Website) error {
	home := "/home/" + w.WebUser
	root := filepath.Clean(w.DocumentRoot)
	if !strings.HasPrefix(root, home+"/") || strings.Contains(root, "..") {
		return fmt.Errorf("document root %s is outside %s", root, home)
	}
	if err := s.runSudoOK(ctx, "-u", w.WebUser, "--", "mkdir", "-p", "--", root); err != nil {
		return fmt.Errorf("create document root %s: %w", root, err)
	}
	return nil
}

func (s *Service) persistStack(ctx context.Context, w model.Website) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE websites SET app_type = ?, php_version = ?, node_version = ?, document_root = ?,
		 framework = ?, framework_version = ?, frontend_stack = ?, inertia_adapter = ?, project_variant = ?,
		 setup_mode = ?, nginx_profile = ?, octane_enabled = ?, app_runtime = ?, app_port = ?,
		 app_start_command = ?, app_build_command = ?, proxy_scheme = ?, proxy_host = ?, proxy_port = ?,
		 updated_at = ? WHERE id = ?`,
		w.AppType, nullableString(w.PHPVersion), w.NodeVersion, w.DocumentRoot,
		w.Framework, w.FrameworkVersion, w.FrontendStack, w.InertiaAdapter, w.ProjectVariant,
		w.SetupMode, w.NginxProfile, boolToInt(w.OctaneEnabled), w.AppRuntime, w.AppPort,
		w.AppStartCommand, w.AppBuildCommand, w.ProxyScheme, w.ProxyHost, w.ProxyPort,
		time.Now().UTC().Format(time.RFC3339), w.ID,
	)
	if err != nil {
		return fmt.Errorf("save technology: %w", err)
	}
	return nil
}

// restoreStack puts the previous row and vhost back after a failed switch.
// The old PHP-FPM pool and Octane unit are still in place at this point; an
// old app service is re-created stopped so it can be started again.
func (s *Service) restoreStack(ctx context.Context, old model.Website) {
	ctx = context.WithoutCancel(ctx)
	_ = s.persistStack(ctx, old)
	removeAppUnit(ctx, s.exec, old.ID)
	if appServiceTypes[old.AppType] && strings.TrimSpace(old.AppStartCommand) != "" {
		_ = writeAppUnitFiles(ctx, s.exec, old)
	}
	_ = s.regenerateConfig(ctx, old, "")
}

func stackError(err error) error {
	return model.NewDomainError("SERVICE_ERROR", "could not change the technology: "+err.Error(), err)
}
