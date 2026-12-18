package website

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

func TestRetryHealsLegacyOverlongWebUser(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	svc := NewService(db, &executor.MockExecutor{}, nil)
	ctx := context.Background()

	domain := "backend.absen.jenderalcorp.com"
	legacyUser := LegacyDomainToUser(domain)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(
		`INSERT INTO websites (id, domain, app_type, document_root, web_user, status, ssl_enabled, created_at, updated_at)
		 VALUES (?, ?, 'php', '/home/x/public', ?, 'failed', 0, ?, ?)`,
		"site-legacy", domain, legacyUser, now, now,
	)
	if err != nil {
		t.Fatalf("insert failed website: %v", err)
	}

	if err := svc.Retry(ctx, "site-legacy"); err != nil {
		t.Fatalf("Retry() error = %v", err)
	}

	var status, webUser string
	if err := db.QueryRow(`SELECT status, web_user FROM websites WHERE id = ?`, "site-legacy").Scan(&status, &webUser); err != nil {
		t.Fatalf("reload website: %v", err)
	}
	if status != "pending" {
		t.Errorf("status = %q, want pending", status)
	}
	if webUser != DomainToUser(domain) {
		t.Errorf("web_user = %q, want healed %q", webUser, DomainToUser(domain))
	}
	if len(webUser) > 32 {
		t.Errorf("healed web_user %q is still longer than 32 characters", webUser)
	}
}

func TestOptionsReportsPHPComposerAndNodeChoicesWithoutGlobalNodeProbe(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		switch name {
		case "/bin/cat":
			// The Codename probe reads /etc/os-release; answer with a PPA
			// codename so the default version set applies.
			return &executor.Result{ExitCode: 0, Stdout: "ID=ubuntu\nVERSION_CODENAME=noble\n"}, nil
		case "test":
			path := args[len(args)-1]
			if path == "/etc/php/8.2" || path == "/usr/bin/php8.2" || path == "/lib/systemd/system/php8.2-fpm.service" ||
				path == "/etc/php/8.4" || path == "/usr/bin/php8.4" || path == "/lib/systemd/system/php8.4-fpm.service" {
				return &executor.Result{ExitCode: 0}, nil
			}
			return &executor.Result{ExitCode: 1}, nil
		case "/usr/local/bin/composer":
			return &executor.Result{ExitCode: 0, Stdout: "Composer version 2.10.3 2026-04-20"}, nil
		case "systemctl":
			return &executor.Result{ExitCode: 0}, nil
		default:
			t.Fatalf("unexpected command: %s %v", name, args)
			return nil, nil
		}
	}}

	options, err := NewService(db, mock, nil).Options(context.Background())
	if err != nil {
		t.Fatalf("Options() error = %v", err)
	}
	var installed []string
	for _, option := range options.PHPVersions {
		if option.Installed {
			installed = append(installed, option.Version)
		}
	}
	if strings.Join(installed, ",") != "8.2,8.4" {
		t.Fatalf("installed PHP versions = %v, want [8.2 8.4]", installed)
	}
	if len(options.Dependencies) != 1 || options.Dependencies[0].Version != "2.10.3" {
		t.Fatalf("dependencies = %#v", options.Dependencies)
	}
	if strings.Join(options.NodeVersions, ",") != "20,22,24" {
		t.Fatalf("node_versions = %v", options.NodeVersions)
	}
	if len(options.Profiles) == 0 {
		t.Fatal("profile catalog is empty")
	}
}

func TestOptionsLoadsWhenAbsoluteDependencyPathsDoNotExist(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		if name == "test" {
			path := args[len(args)-1]
			if path == "/etc/php/8.3" || path == "/usr/bin/php8.3" || path == "/lib/systemd/system/php8.3-fpm.service" {
				return &executor.Result{ExitCode: 0}, nil
			}
			return &executor.Result{ExitCode: 1}, nil
		}
		if name == "systemctl" {
			return &executor.Result{ExitCode: 0}, nil
		}
		return nil, &os.PathError{Op: "fork/exec", Path: name, Err: os.ErrNotExist}
	}}

	options, err := NewService(db, mock, nil).Options(context.Background())
	if err != nil {
		t.Fatalf("Options() error = %v, want form options available without Composer or Node.js", err)
	}
	if len(options.Dependencies) != 1 || options.Dependencies[0].Installed {
		t.Fatalf("dependencies = %#v, want Composer reported as not installed", options.Dependencies)
	}
	if !options.PHPVersions[2].Installed || options.PHPVersions[2].Version != "8.3" {
		t.Fatalf("PHP versions = %#v, want installed PHP 8.3 preserved", options.PHPVersions)
	}
}

func TestCreateRejectsPHPDirectoryWithoutVersionedBinary(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		if name == "test" && args[len(args)-1] == "/etc/php/8.2" {
			return &executor.Result{ExitCode: 0}, nil
		}
		return &executor.Result{ExitCode: 1}, nil
	}}
	_, err := NewService(db, mock, nil).Create(context.Background(), CreateRequest{
		Domain: "partial-php.example.com", Template: "php", PHPVersion: "8.2",
	})
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("Create() error = %v, want missing versioned PHP binary validation", err)
	}
}

func TestCreateDefaultsRequiredRuntimeWithoutProbingGlobalNode(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		switch name {
		case "test", "/usr/local/bin/composer":
			return &executor.Result{ExitCode: 0, Stdout: "10.0.0"}, nil
		default:
			t.Fatalf("unexpected global runtime probe: %s %v", name, args)
			return nil, nil
		}
	}}
	created, err := NewService(db, mock, nil).Create(context.Background(), CreateRequest{
		Domain: "node22.example.com", Template: "laravel", FrameworkVersion: "13", PHPVersion: "8.3",
		FrontendStack: "inertia", InertiaAdapter: "svelte", ProjectVariant: "starter-kit", SetupMode: SetupAutomatic,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if created.NodeVersion != "24" {
		t.Fatalf("created node_version = %q, want 24", created.NodeVersion)
	}
}

func TestCreateRejectsUnsupportedSelectedNodeBeforeInsert(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		return &executor.Result{ExitCode: 0, Stdout: "2.10.3"}, nil
	}}
	_, err := NewService(db, mock, nil).Create(context.Background(), CreateRequest{
		Domain: "npm.example.com", Template: "laravel", FrameworkVersion: "13", PHPVersion: "8.3",
		FrontendStack: "inertia", InertiaAdapter: "svelte", ProjectVariant: "starter-kit", SetupMode: SetupAutomatic, NodeVersion: "21",
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported Node") {
		t.Fatalf("Create() error = %v, want unsupported Node validation", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM websites`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("website count = %d, error = %v", count, err)
	}
}

func TestCreateExplicitlyPersistsNoNodeRuntime(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		if name == "test" {
			return &executor.Result{ExitCode: 0}, nil
		}
		t.Fatalf("unexpected dependency probe: %s %v", name, args)
		return nil, nil
	}}
	created, err := NewService(db, mock, nil).Create(context.Background(), CreateRequest{
		Domain: "no-node.example.com", Template: "php", PHPVersion: "8.3", SetupMode: SetupConfigOnly, NodeVersion: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := db.QueryRow(`SELECT node_version FROM websites WHERE id = ?`, created.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "" || created.NodeVersion != "" {
		t.Fatalf("stored=%q response=%q, want explicit empty runtime", stored, created.NodeVersion)
	}
}

func TestCreateRejectsMissingPHPBeforeInsert(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		return &executor.Result{ExitCode: 1}, nil
	}}

	_, err := NewService(db, mock, nil).Create(context.Background(), CreateRequest{
		Domain: "missing-php.example.com", Template: "laravel", FrameworkVersion: "12", PHPVersion: "8.2",
	})
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("Create() error = %v, want missing PHP validation", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM websites`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("website rows = %d, want 0", count)
	}
}

func TestCreatePersistsDerivedProfileAndCanonicalRoot(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		return &executor.Result{ExitCode: 0}, nil
	}}
	svc := NewService(db, mock, nil)
	created, err := svc.Create(context.Background(), CreateRequest{
		Domain: "ci.example.com", Template: "codeigniter4", PHPVersion: "8.3", SetupMode: "config-only",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if created.Framework != "codeigniter" || created.FrameworkVersion != "4" || created.DocumentRoot != "/home/web_ci_example_com/app/public" {
		t.Fatalf("created website = %#v", created)
	}
	loaded, err := svc.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Framework != created.Framework || loaded.SetupMode != "config-only" {
		t.Fatalf("loaded profile = %#v", loaded)
	}
}

func TestSetNginxProfileValidatesAndPersistsOverride(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	var rendered string
	mockResult := func() (*executor.Result, error) { return &executor.Result{ExitCode: 0}, nil }
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) { return mockResult() },
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			// Capture the rendered vhost at the moment regeneration copies it
			// out; the temp file is removed as soon as the call returns.
			if name == "cp" && len(args) >= 2 && strings.Contains(args[0], "jenderal_website_regen_") {
				if raw, readErr := os.ReadFile(args[0]); readErr == nil {
					rendered = string(raw)
				}
			}
			return mockResult()
		},
	}
	svc := NewService(db, mock, nil)
	created, err := svc.Create(context.Background(), CreateRequest{
		Domain: "app.example.com", Template: "php", PHPVersion: "8.3", SetupMode: "config-only",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if _, err := svc.SetNginxProfile(context.Background(), created.ID, "wordpress"); err != nil {
		t.Fatalf("SetNginxProfile() with wordpress profile should succeed: %v", err)
	}

	if _, err := svc.SetNginxProfile(context.Background(), "missing", "laravel"); err == nil {
		t.Fatal("SetNginxProfile() for missing website should fail")
	}

	updated, err := svc.SetNginxProfile(context.Background(), created.ID, "laravel")
	if err != nil {
		t.Fatalf("SetNginxProfile() error = %v", err)
	}
	if updated.NginxProfile != "laravel" {
		t.Fatalf("NginxProfile = %q, want laravel", updated.NginxProfile)
	}
	if got := NginxProfileForWebsite(updated); got != "laravel" {
		t.Fatalf("effective profile = %q, want laravel", got)
	}

	if rendered == "" {
		t.Fatal("regeneration did not write a vhost config")
	}
	if !strings.Contains(rendered, "internal;") {
		t.Fatal("rendered vhost does not use the laravel hardened PHP block")
	}

	// Clearing the override returns to automatic selection.
	updated, err = svc.SetNginxProfile(context.Background(), created.ID, "")
	if err != nil {
		t.Fatalf("SetNginxProfile(clear) error = %v", err)
	}
	if updated.NginxProfile != "" {
		t.Fatalf("NginxProfile after clear = %q, want empty", updated.NginxProfile)
	}
	if got := NginxProfileForWebsite(updated); got != "php" {
		t.Fatalf("effective profile after clear = %q, want php", got)
	}
}

func TestSetForceHTTPSPersistsAndRegeneratesVhost(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	var rendered string
	mockResult := func() (*executor.Result, error) { return &executor.Result{ExitCode: 0}, nil }
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) { return mockResult() },
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "cp" && len(args) >= 2 && strings.Contains(args[0], "jenderal_website_regen_") {
				if raw, readErr := os.ReadFile(args[0]); readErr == nil {
					rendered = string(raw)
				}
			}
			return mockResult()
		},
	}
	svc := NewService(db, mock, nil)
	created, err := svc.Create(context.Background(), CreateRequest{
		Domain: "secure.example.com", Template: "php", PHPVersion: "8.3", SetupMode: "config-only",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := db.Exec(`INSERT INTO ssl_certificates (id, website_id, domain, status, created_at, updated_at)
		VALUES ('cert-1', ?, 'secure.example.com', 'active', '2026-01-01', '2026-01-01')`, created.ID); err != nil {
		t.Fatal(err)
	}

	updated, err := svc.SetForceHTTPS(context.Background(), created.ID, false)
	if err != nil {
		t.Fatalf("SetForceHTTPS(off) error = %v", err)
	}
	if updated.ForceHTTPS {
		t.Error("ForceHTTPS should be off after toggling off")
	}
	if rendered == "" {
		t.Fatal("regeneration did not write a vhost config")
	}
	if strings.Contains(rendered, "return 301 https://") {
		t.Errorf("vhost must not redirect with force https off:\n%s", rendered)
	}
	if !strings.Contains(rendered, "server_name secure.example.com;") {
		t.Errorf("certified domain must stay on the application vhost when force https is off:\n%s", rendered)
	}

	persisted, err := svc.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if persisted.ForceHTTPS {
		t.Error("ForceHTTPS must persist as off in the database")
	}

	if _, err := svc.SetForceHTTPS(context.Background(), created.ID, true); err != nil {
		t.Fatalf("SetForceHTTPS(on) error = %v", err)
	}
	if !strings.Contains(rendered, "return 301 https://$host$request_uri;") {
		t.Errorf("vhost must redirect certified domains with force https on:\n%s", rendered)
	}
}

func TestListCompletesWithSingleSQLiteConnection(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	insertTestWebsite(t, db, "ws-001", "example.com", "php", "8.3", "active")

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	websites, err := NewService(db, nil, nil).List(ctx)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(websites) != 1 {
		t.Fatalf("List() returned %d websites, want 1", len(websites))
	}
	if websites[0].Domain != "example.com" {
		t.Errorf("website domain = %q, want %q", websites[0].Domain, "example.com")
	}
	if len(websites[0].Domains) != 1 {
		t.Fatalf("website has %d domains, want 1", len(websites[0].Domains))
	}
	if websites[0].Domains[0].Name != "example.com" {
		t.Errorf("related domain = %q, want %q", websites[0].Domains[0].Name, "example.com")
	}
}

func TestAddDomainPreservesActiveSSLRedirects(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-ssl", "example.com", "static", "", "active")
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO ssl_certificates (id, website_id, domain, issuer, status, auto_renew, created_at, updated_at)
		 VALUES ('cert-primary', 'ws-ssl', 'example.com', 'letsencrypt', 'active', 1, ?, ?)`, now, now,
	); err != nil {
		t.Fatal(err)
	}

	var rendered string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "cp" && len(args) == 2 {
				content, err := os.ReadFile(args[0])
				if err != nil {
					t.Fatal(err)
				}
				rendered = string(content)
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	svc := NewService(db, mock, nil)
	svc.ipv6Available = func() bool { return false }
	if err := svc.AddDomain(context.Background(), "ws-ssl", "www.example.com", "alias"); err != nil {
		t.Fatalf("AddDomain() error = %v", err)
	}
	for _, expected := range []string{"server_name example.com;", "return 301 https://$host$request_uri;", "server_name www.example.com;"} {
		if !strings.Contains(rendered, expected) {
			t.Fatalf("regenerated config missing %q:\n%s", expected, rendered)
		}
	}
}

func TestRemoveDomainRejectsDomainWithCertificate(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-remove-ssl", "example.com", "static", "", "active")
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(`INSERT INTO domains (id, website_id, name, type, created_at) VALUES ('alias-ssl', 'ws-remove-ssl', 'www.example.com', 'alias', ?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO ssl_certificates (id, website_id, domain, issuer, status, auto_renew, created_at, updated_at)
		 VALUES ('cert-alias', 'ws-remove-ssl', 'www.example.com', 'custom', 'active', 0, ?, ?)`, now, now,
	); err != nil {
		t.Fatal(err)
	}

	svc := NewService(db, &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
	}, nil)
	if err := svc.RemoveDomain(context.Background(), "ws-remove-ssl", "alias-ssl"); err == nil {
		t.Fatal("RemoveDomain() removed a domain that still has an SSL certificate")
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM domains WHERE id = 'alias-ssl'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("domain count = %d, want 1", count)
	}
}

func TestDeleteRemovesPerDomainSSLArtifacts(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-delete-ssl", "example.com", "static", "", "active")
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(`INSERT INTO domains (id, website_id, name, type, created_at) VALUES ('alias-delete', 'ws-delete-ssl', 'www.example.com', 'alias', ?)`, now); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ id, domain string }{{"cert-primary-delete", "example.com"}, {"cert-alias-delete", "www.example.com"}} {
		if _, err := db.Exec(
			`INSERT INTO ssl_certificates (id, website_id, domain, issuer, status, auto_renew, created_at, updated_at)
			 VALUES (?, 'ws-delete-ssl', ?, 'custom', 'active', 0, ?, ?)`, item.id, item.domain, now, now,
		); err != nil {
			t.Fatal(err)
		}
	}

	removed := make(map[string]bool)
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "rm" && len(args) >= 2 {
				removed[args[len(args)-1]] = true
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	if err := NewService(db, mock, nil).Delete(context.Background(), "ws-delete-ssl"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	for _, domain := range []string{"example.com", "www.example.com"} {
		for _, path := range []string{
			"/etc/nginx/sites-available/" + domain + ".ssl",
			"/etc/nginx/sites-enabled/" + domain + ".ssl",
			"/etc/nginx/sites-enabled/" + domain + ".ssl.suspended",
			"/etc/jenderal/ssl/" + domain,
		} {
			if !removed[path] {
				t.Errorf("SSL artifact was not removed: %s", path)
			}
		}
	}
	if !removed["/etc/nginx/sites-enabled/example.com.suspended"] {
		t.Error("suspended primary HTTP symlink was not removed")
	}
}

func TestDeleteAlwaysRemovesWebsiteFilesAndSSLCertificateRecords(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-delete-all", "delete-all.example.com", "static", "", "active")
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO ssl_certificates (id, website_id, domain, issuer, status, auto_renew, created_at, updated_at)
		 VALUES ('cert-delete-all', 'ws-delete-all', 'delete-all.example.com', 'custom', 'active', 0, ?, ?)`, now, now,
	); err != nil {
		t.Fatal(err)
	}

	homeRemoved := false
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "rm" && len(args) == 2 && args[0] == "-rf" && args[1] == "/home/web_delete_all_example_com" {
				homeRemoved = true
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	if err := NewService(db, mock, nil).Delete(context.Background(), "ws-delete-all"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}

	if !homeRemoved {
		t.Fatal("website home directory was not removed recursively")
	}
	for table, want := range map[string]int{"websites": 0, "ssl_certificates": 0} {
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table + ` WHERE ` + map[string]string{
			"websites": "id = 'ws-delete-all'", "ssl_certificates": "website_id = 'ws-delete-all'",
		}[table]).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("%s rows = %d, want %d", table, count, want)
		}
	}
}

func TestDeleteIgnoresUnregisteredHistoricalCertificateDomain(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-delete-unsafe", "example.com", "static", "", "active")
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO ssl_certificates (id, website_id, domain, issuer, status, auto_renew, created_at, updated_at)
		 VALUES ('cert-unsafe', 'ws-delete-unsafe', '../../tmp/owned', 'custom', 'active', 0, ?, ?)`, now, now,
	); err != nil {
		t.Fatal(err)
	}

	var removed []string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "rm" {
				removed = append(removed, args[len(args)-1])
			}
			if name == "id" {
				return &executor.Result{ExitCode: 1}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	if err := NewService(db, mock, nil).Delete(context.Background(), "ws-delete-unsafe"); err == nil {
		t.Fatal("Delete() error = nil, want unregistered certificate rejection")
	}
	for _, path := range removed {
		if strings.Contains(path, "tmp/owned") {
			t.Fatalf("Delete() used unsafe historical certificate path %q", path)
		}
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM websites WHERE id = 'ws-delete-unsafe'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("website rows = %d, want retained recovery metadata", count)
	}
}

func TestDeleteRetainsDatabaseStateWhenSystemCleanupFails(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-delete-fail", "example.com", "static", "", "active")
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "rm" && args[len(args)-1] == "/etc/nginx/sites-available/example.com" {
				return &executor.Result{ExitCode: 1, Stderr: "permission denied"}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	if err := NewService(db, mock, nil).Delete(context.Background(), "ws-delete-fail"); err == nil {
		t.Fatal("Delete() error = nil, want cleanup failure")
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM websites WHERE id = 'ws-delete-fail'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("website rows = %d, want retained metadata", count)
	}
}

func TestDeleteRejectsStoredSystemUserOutsideWebsiteOwnership(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-delete-root", "example.com", "static", "", "active")
	if _, err := db.Exec(`UPDATE websites SET web_user = 'root' WHERE id = 'ws-delete-root'`); err != nil {
		t.Fatal(err)
	}
	var sudoCalls int
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			sudoCalls++
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	if err := NewService(db, mock, nil).Delete(context.Background(), "ws-delete-root"); err == nil {
		t.Fatal("Delete() error = nil, want foreign system user rejection")
	}
	if sudoCalls != 0 {
		t.Fatalf("system calls = %d, want 0", sudoCalls)
	}
}

func TestSuspendAndEnableTogglePerDomainTLSVhosts(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-suspend-ssl", "example.com", "static", "", "active")
	now := time.Now().UTC().Format(time.RFC3339)
	for _, item := range []struct{ id, domain string }{{"cert-suspend-primary", "example.com"}, {"cert-suspend-alias", "www.example.com"}} {
		if _, err := db.Exec(
			`INSERT INTO ssl_certificates (id, website_id, domain, issuer, status, auto_renew, created_at, updated_at)
			 VALUES (?, 'ws-suspend-ssl', ?, 'custom', 'active', 0, ?, ?)`, item.id, item.domain, now, now,
		); err != nil {
			t.Fatal(err)
		}
	}

	var moves [][2]string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "mv" && len(args) == 2 {
				moves = append(moves, [2]string{args[0], args[1]})
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	svc := NewService(db, mock, nil)
	if err := svc.Suspend(context.Background(), "ws-suspend-ssl"); err != nil {
		t.Fatalf("Suspend() error = %v", err)
	}
	if err := svc.Enable(context.Background(), "ws-suspend-ssl"); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}

	want := map[[2]string]bool{}
	for _, path := range []string{
		"/etc/nginx/sites-enabled/example.com",
		"/etc/nginx/sites-enabled/example.com.ssl",
		"/etc/nginx/sites-enabled/www.example.com.ssl",
	} {
		want[[2]string{path, path + ".suspended"}] = true
		want[[2]string{path + ".suspended", path}] = true
	}
	for move := range want {
		if !containsMove(moves, move) {
			t.Errorf("missing move %q -> %q; moves = %v", move[0], move[1], moves)
		}
	}
}

func TestSuspendMovesDuplicateCertificateDomainOnce(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-suspend-duplicate", "example.com", "static", "", "active")
	now := time.Now().UTC().Format(time.RFC3339)
	for _, id := range []string{"cert-duplicate-a", "cert-duplicate-b"} {
		if _, err := db.Exec(
			`INSERT INTO ssl_certificates (id, website_id, domain, issuer, status, auto_renew, created_at, updated_at)
			 VALUES (?, 'ws-suspend-duplicate', 'example.com', 'custom', 'active', 0, ?, ?)`, id, now, now,
		); err != nil {
			t.Fatal(err)
		}
	}

	var tlsMoves int
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "mv" && len(args) == 2 && args[0] == "/etc/nginx/sites-enabled/example.com.ssl" {
				tlsMoves++
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	if err := NewService(db, mock, nil).Suspend(context.Background(), "ws-suspend-duplicate"); err != nil {
		t.Fatalf("Suspend() error = %v", err)
	}
	if tlsMoves != 1 {
		t.Fatalf("TLS config moves = %d, want 1", tlsMoves)
	}
}

func containsMove(moves [][2]string, want [2]string) bool {
	for _, move := range moves {
		if move == want {
			return true
		}
	}
	return false
}

func TestUpdateDocumentRoot(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	var written []string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			// "test -d <dir>" probes as root and succeeds only for the
			// existing directory.
			if name == "test" && args[0] == "-d" {
				if args[1] == "/home/web_roots_example_com/missing" {
					return &executor.Result{ExitCode: 1}, nil
				}
				return &executor.Result{ExitCode: 0}, nil
			}
			if name == "cp" && len(args) == 2 && strings.Contains(args[0], "jenderal_website_regen_") {
				written = append(written, args[1])
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	svc := NewService(db, mock, nil)

	created, err := svc.Create(context.Background(), CreateRequest{
		Domain: "roots.example.com", Template: "php", PHPVersion: "8.3", SetupMode: "config-only",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	// Pointing at a directory that does not exist is rejected before the DB
	// or the vhost are touched.
	err = svc.Update(context.Background(), created.ID, UpdateRequest{
		DocumentRoot: strPtr("/home/web_roots_example_com/missing"),
	})
	if err == nil || !strings.Contains(err.Error(), "directory does not exist") {
		t.Fatalf("missing dir error = %v, want 'directory does not exist'", err)
	}
	if len(written) != 0 {
		t.Fatal("vhost regenerated for a rejected update")
	}

	// A valid directory inside the site home updates the row and regenerates
	// the vhost.
	if err := svc.Update(context.Background(), created.ID, UpdateRequest{
		DocumentRoot: strPtr("/home/web_roots_example_com/site"),
	}); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	loaded, err := svc.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DocumentRoot != "/home/web_roots_example_com/site" {
		t.Fatalf("document root = %q", loaded.DocumentRoot)
	}
	if len(written) == 0 {
		t.Fatal("vhost was not regenerated after the document root change")
	}

	// Paths outside the site home are rejected.
	if err := svc.Update(context.Background(), created.ID, UpdateRequest{
		DocumentRoot: strPtr("/var/www/elsewhere"),
	}); err == nil || !strings.Contains(err.Error(), "inside /home/") {
		t.Fatalf("outside-home error = %v, want home-prefix validation", err)
	}
}

func strPtr(v string) *string { return &v }

type fakeTLSRegen struct{ ids []string }

func (f *fakeTLSRegen) RegenerateTLSVhost(_ context.Context, id string) error {
	f.ids = append(f.ids, id)
	return nil
}

func TestUpdateDocumentRootRegeneratesTLSVhost(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "test" && args[0] == "-d" && args[1] == "/home/web_tls_example_com/missing" {
				return &executor.Result{ExitCode: 1}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	svc := NewService(db, mock, nil)
	tlsRegen := &fakeTLSRegen{}
	svc.SetTLSVhostRegenerator(tlsRegen)

	created, err := svc.Create(context.Background(), CreateRequest{
		Domain: "tls.example.com", Template: "php", PHPVersion: "8.3", SetupMode: "config-only",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if err := svc.Update(context.Background(), created.ID, UpdateRequest{
		DocumentRoot: strPtr("/home/web_tls_example_com/site"),
	}); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if len(tlsRegen.ids) != 1 || tlsRegen.ids[0] != created.ID {
		t.Fatalf("TLS vhost regen calls = %v, want one for %s", tlsRegen.ids, created.ID)
	}

	// A rejected update must not touch the TLS vhost either.
	before := len(tlsRegen.ids)
	if err := svc.Update(context.Background(), created.ID, UpdateRequest{
		DocumentRoot: strPtr("/home/web_tls_example_com/missing"),
	}); err == nil {
		t.Fatal("expected rejection of a missing document root")
	}
	if len(tlsRegen.ids) != before {
		t.Error("TLS vhost must not be regenerated for a rejected update")
	}
}

// Changing a site's PHP version must re-provision the runtime: write the new
// version's FPM pool, restart its FPM, regenerate the vhost to point at the
// new socket, then retire the old pool — in that order.
func TestUpdatePHPVersion(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	var ops []string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			// phpRuntimeInstalled probes; PHP 8.1 is not on this host.
			if name == "test" && len(args) == 2 && args[1] == "/etc/php/8.1" {
				return &executor.Result{ExitCode: 1}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			switch {
			case name == "cp" && len(args) == 2 && strings.Contains(args[0], "jenderal_pool_"):
				ops = append(ops, "pool:"+args[1])
			case name == "cp" && len(args) == 2 && strings.Contains(args[0], "jenderal_website_regen_"):
				ops = append(ops, "vhost:"+args[1])
			case name == "rm":
				ops = append(ops, "rm:"+args[1])
			case name == "systemctl" && args[0] == "restart":
				ops = append(ops, "restart:"+args[1])
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	svc := NewService(db, mock, nil)

	created, err := svc.Create(context.Background(), CreateRequest{
		Domain: "phpver.example.com", Template: "php", PHPVersion: "8.3", SetupMode: "config-only",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := db.Exec(`UPDATE websites SET status = 'active' WHERE id = ?`, created.ID); err != nil {
		t.Fatal(err)
	}

	if err := svc.Update(context.Background(), created.ID, UpdateRequest{PHPVersion: strPtr("8.2")}); err != nil {
		t.Fatalf("Update() error = %v", err)
	}

	loaded, err := svc.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.PHPVersion != "8.2" {
		t.Fatalf("php version = %q, want 8.2", loaded.PHPVersion)
	}

	newPool := "pool:/etc/php/8.2/fpm/pool.d/phpver.example.com.conf"
	oldPool := "rm:/etc/php/8.3/fpm/pool.d/phpver.example.com.conf"
	indexOf := func(op string) int {
		for i, o := range ops {
			if o == op {
				return i
			}
		}
		return -1
	}
	if indexOf(newPool) == -1 {
		t.Fatalf("new pool was not written, ops = %v", ops)
	}
	if indexOf("restart:php8.2-fpm") == -1 {
		t.Errorf("new FPM was not restarted, ops = %v", ops)
	}
	if indexOf(oldPool) == -1 {
		t.Errorf("old pool was not removed, ops = %v", ops)
	}
	if indexOf("restart:php8.3-fpm") == -1 {
		t.Errorf("old FPM was not restarted, ops = %v", ops)
	}
	// The new socket must exist before the vhost references it, and the old
	// pool must outlive the vhost that still points at it.
	vhostIdx := -1
	for i, o := range ops {
		if strings.HasPrefix(o, "vhost:") {
			vhostIdx = i
			break
		}
	}
	if vhostIdx == -1 {
		t.Fatal("vhost was not regenerated")
	}
	if indexOf(newPool) > vhostIdx {
		t.Errorf("vhost regenerated before the new pool existed, ops = %v", ops)
	}
	if indexOf(oldPool) < vhostIdx {
		t.Errorf("old pool removed before the vhost stopped referencing it, ops = %v", ops)
	}

	// An uninstalled version is rejected before anything is touched.
	before := len(ops)
	if err := svc.Update(context.Background(), created.ID, UpdateRequest{PHPVersion: strPtr("8.1")}); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("uninstalled version error = %v, want 'not installed'", err)
	}
	if len(ops) != before {
		t.Errorf("system was touched for a rejected update, ops = %v", ops)
	}

	// Same-version updates are a no-op: no pool surgery, no restarts.
	if err := svc.Update(context.Background(), created.ID, UpdateRequest{PHPVersion: strPtr("8.2")}); err != nil {
		t.Fatalf("same-version Update() error = %v", err)
	}
	if len(ops) != before {
		t.Errorf("same-version update touched the system, ops = %v", ops[before:])
	}

	// Mid-provisioning or suspended sites are refused.
	if _, err := db.Exec(`UPDATE websites SET status = 'suspended' WHERE id = ?`, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Update(context.Background(), created.ID, UpdateRequest{PHPVersion: strPtr("8.4")}); err == nil || !strings.Contains(err.Error(), "while the website is suspended") {
		t.Fatalf("suspended site error = %v, want status gate rejection", err)
	}
}

// The config editor serves two vhost files: the plain HTTP vhost and the
// TLS (HTTPS) vhost next to it. The ssl variant only exists once a
// certificate was issued, and only then may it be edited.
func TestConfigVariants(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	httpPath := "/etc/nginx/sites-available/phpcfg.example.com"
	sslPath := httpPath + ".ssl"
	files := map[string]string{httpPath: "# original http vhost\n"}
	savedMarker := "# saved via config editor\n"
	var nginxTestFails bool
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			switch name {
			case "test":
				if args[0] == "-f" {
					if _, ok := files[args[1]]; ok {
						return &executor.Result{ExitCode: 0}, nil
					}
					return &executor.Result{ExitCode: 1}, nil
				}
			case "cat":
				if content, ok := files[args[0]]; ok {
					return &executor.Result{ExitCode: 0, Stdout: content}, nil
				}
				return &executor.Result{ExitCode: 1, Stderr: "No such file or directory"}, nil
			case "cp":
				if len(args) == 2 {
					if strings.Contains(args[0], "jenderal_website_vhost_") {
						files[args[1]] = savedMarker
					} else if content, ok := files[args[0]]; ok {
						files[args[1]] = content
					}
				}
			case "nginx":
				if nginxTestFails {
					return &executor.Result{ExitCode: 1, Stderr: "nginx: configuration file test failed"}, nil
				}
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	svc := NewService(db, mock, nil)

	created, err := svc.Create(context.Background(), CreateRequest{
		Domain: "phpcfg.example.com", Template: "php", PHPVersion: "8.3", SetupMode: "config-only",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	// Without a certificate there is no TLS vhost: reading reports
	// exists=false and saving is refused before anything is touched.
	content, exists, err := svc.GetConfig(context.Background(), created.ID, ConfigVariantSSL)
	if err != nil || exists || content != "" {
		t.Fatalf("missing ssl GetConfig = (%q, %v, %v), want empty and not exists", content, exists, err)
	}
	if err := svc.SaveConfig(context.Background(), created.ID, "# new\n", ConfigVariantSSL); err == nil || !strings.Contains(err.Error(), "HTTPS is not configured") {
		t.Fatalf("missing ssl SaveConfig error = %v, want 'HTTPS is not configured'", err)
	}
	if _, ok := files[sslPath]; ok {
		t.Fatal("ssl vhost was created by a rejected save")
	}

	// Once the ssl module wrote the vhost, both variants read and save
	// independently.
	files[sslPath] = "# original tls vhost\n"
	content, exists, err = svc.GetConfig(context.Background(), created.ID, ConfigVariantSSL)
	if err != nil || !exists || content != "# original tls vhost\n" {
		t.Fatalf("ssl GetConfig = (%q, %v, %v)", content, exists, err)
	}
	if err := svc.SaveConfig(context.Background(), created.ID, "# edited tls\n", ConfigVariantSSL); err != nil {
		t.Fatalf("ssl SaveConfig error = %v", err)
	}
	if files[sslPath] != savedMarker {
		t.Fatalf("ssl vhost on disk = %q, want the saved content", files[sslPath])
	}
	if files[sslPath+".bak"] != "# original tls vhost\n" {
		t.Fatalf("ssl backup = %q, want the pre-save content", files[sslPath+".bak"])
	}
	content, _, err = svc.GetConfig(context.Background(), created.ID, ConfigVariantHTTP)
	if err != nil || content != "# original http vhost\n" {
		t.Fatalf("http vhost changed by an ssl save: (%q, %v)", content, err)
	}

	// An invalid nginx config is rolled back from the backup.
	nginxTestFails = true
	err = svc.SaveConfig(context.Background(), created.ID, "# broken\n", ConfigVariantSSL)
	if err == nil || !strings.Contains(err.Error(), "nginx configuration is invalid") {
		t.Fatalf("invalid config error = %v, want invalid-config rejection", err)
	}
	if files[sslPath] != savedMarker {
		t.Fatalf("ssl vhost not rolled back, on disk = %q", files[sslPath])
	}
	nginxTestFails = false

	// Unknown variants are rejected; the empty variant stays an alias for
	// the HTTP vhost.
	if _, _, err := svc.GetConfig(context.Background(), created.ID, "ftp"); err == nil || !strings.Contains(err.Error(), "unsupported config variant") {
		t.Fatalf("variant GetConfig error = %v, want unsupported", err)
	}
	if err := svc.SaveConfig(context.Background(), created.ID, "# x\n", "ftp"); err == nil || !strings.Contains(err.Error(), "unsupported config variant") {
		t.Fatalf("variant SaveConfig error = %v, want unsupported", err)
	}
	if err := svc.SaveConfig(context.Background(), created.ID, "# plain\n", ""); err != nil {
		t.Fatalf("empty-variant SaveConfig error = %v", err)
	}
	if files[httpPath] != savedMarker {
		t.Fatalf("http vhost on disk = %q, want the saved content", files[httpPath])
	}
}

// The create form sends proxy fields as strings (and leaves proxy_port
// empty for non-reverse-proxy templates); decoding must not fail on them.
func TestCreateRequestAcceptsStringProxyPort(t *testing.T) {
	cases := []struct {
		name string
		body string
		want FlexInt
	}{
		{"empty string", `{"domain":"a.example.com","proxy_port":""}`, 0},
		{"numeric string", `{"domain":"a.example.com","proxy_port":"8080"}`, 8080},
		{"number", `{"domain":"a.example.com","proxy_port":3000}`, 3000},
		{"null", `{"domain":"a.example.com","proxy_port":null}`, 0},
		{"absent", `{"domain":"a.example.com"}`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req CreateRequest
			if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}
			if req.ProxyPort != tc.want {
				t.Fatalf("ProxyPort = %d, want %d", req.ProxyPort, tc.want)
			}
		})
	}
}

// A partial delete can leave the group behind while the user is already
// gone; the survivor blocks re-creating the same domain later (useradd exits
// 9 while the user is missing), so Delete must clear it too.
func TestDeleteRemovesLeftoverGroup(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-delete-group", "group-delete.example.com", "static", "", "active")

	var groupDeleted bool
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			switch {
			case name == "getent":
				// The group still exists even though the user is gone.
				return &executor.Result{ExitCode: 0}, nil
			case name == "groupdel" && args[len(args)-1] == "web_group_delete_example_com":
				groupDeleted = true
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	if err := NewService(db, mock, nil).Delete(context.Background(), "ws-delete-group"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if !groupDeleted {
		t.Error("leftover website group was not removed")
	}

	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM websites WHERE id = 'ws-delete-group'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Error("website row survived Delete")
	}
}

func TestCreateGoSitePersistsDefaults(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		return &executor.Result{ExitCode: 0}, nil
	}}
	svc := NewService(db, mock, nil)
	created, err := svc.Create(context.Background(), CreateRequest{
		Domain: "api.example.com", Template: "go-build", SetupMode: "config-only",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if created.DocumentRoot != "/home/web_api_example_com/app/public" {
		t.Fatalf("document root = %q", created.DocumentRoot)
	}
	var runtime, start, build, docRoot string
	err = db.QueryRow(`SELECT app_runtime, app_start_command, app_build_command, document_root FROM websites WHERE id = ?`, created.ID).
		Scan(&runtime, &start, &build, &docRoot)
	if err != nil {
		t.Fatal(err)
	}
	if runtime != "go" || start != "./app" || build != "go build -o app ." || docRoot != "/home/web_api_example_com/app/public" {
		t.Fatalf("persisted row = runtime %q start %q build %q docroot %q", runtime, start, build, docRoot)
	}
}

func TestCreateNonPHPAppsNeedNoPHP(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	// A server with no PHP at all: every `test -d/-x/-f` probe fails.
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		if name == "test" {
			return &executor.Result{ExitCode: 1}, nil
		}
		return &executor.Result{ExitCode: 0}, nil
	}}
	svc := NewService(db, mock, nil)

	for i, template := range []string{"go-build", "go-binary", "python", "deno", "bun"} {
		domain := fmt.Sprintf("app%d.example.com", i)
		// A stale php_version from the form must be dropped, not stored.
		created, err := svc.Create(context.Background(), CreateRequest{
			Domain: domain, Template: template, SetupMode: "config-only", PHPVersion: "8.3",
		})
		if err != nil {
			t.Fatalf("Create(%s) without PHP installed: %v", template, err)
		}
		var php sql.NullString
		if err := db.QueryRow(`SELECT php_version FROM websites WHERE id = ?`, created.ID).Scan(&php); err != nil {
			t.Fatal(err)
		}
		if php.String != "" {
			t.Errorf("%s stored php_version %q, want empty", template, php.String)
		}
	}

	if _, err := svc.Create(context.Background(), CreateRequest{Domain: "shop.example.com", Template: "php", SetupMode: "config-only"}); err == nil {
		t.Error("a PHP site must still require an installed PHP version")
	}
}

func TestProfileOptionsReportUsesPHP(t *testing.T) {
	want := map[string]bool{"go-build": false, "go-binary": false, "python": false, "deno": false, "bun": false,
		"static": false, "reverse-proxy": false, "php": true, "wordpress": true, "laravel": true}
	seen := map[string]bool{}
	for _, option := range websiteProfileOptions() {
		expected, tracked := want[option.Template]
		if !tracked {
			continue
		}
		seen[option.Template] = true
		if option.UsesPHP != expected {
			t.Errorf("%s uses_php = %v, want %v", option.Template, option.UsesPHP, expected)
		}
		if !option.UsesPHP && len(option.PHPCompatibility) > 0 {
			t.Errorf("%s must not list PHP compatibility", option.Template)
		}
	}
	for template := range want {
		if !seen[template] {
			t.Errorf("template %s missing from ProfileOptions", template)
		}
	}
}

func TestNonPHPWebsitesRejectPHPVersionAndNginxTemplates(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		return &executor.Result{ExitCode: 0}, nil
	}}
	svc := NewService(db, mock, nil)
	ctx := context.Background()
	created, err := svc.Create(ctx, CreateRequest{Domain: "go.example.com", Template: "go-build", SetupMode: "config-only"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := db.Exec(`UPDATE websites SET status = 'active' WHERE id = ?`, created.ID); err != nil {
		t.Fatal(err)
	}

	version := "8.3"
	err = svc.Update(ctx, created.ID, UpdateRequest{PHPVersion: &version})
	var domainErr *model.DomainError
	if !errors.As(err, &domainErr) {
		t.Fatalf("setting PHP on a Go site: err = %v, want validation error", err)
	}
	empty := ""
	if err := svc.Update(ctx, created.ID, UpdateRequest{PHPVersion: &empty}); err != nil {
		t.Fatalf("an empty php_version on a Go site is a no-op, got %v", err)
	}

	for _, profile := range []string{"php", "laravel", "static"} {
		if _, err := svc.SetNginxProfile(ctx, created.ID, profile); !errors.As(err, &domainErr) {
			t.Errorf("SetNginxProfile(%q) on a Go site: err = %v, want validation error", profile, err)
		}
	}
	var stored string
	if err := db.QueryRow(`SELECT COALESCE(nginx_profile, '') FROM websites WHERE id = ?`, created.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "app-proxy" {
		t.Errorf("nginx_profile changed to %q on a Go site, want app-proxy", stored)
	}
}

// dbReadingTLSRegen mimics internal/ssl: it reads the website row from the
// database when asked to re-render the HTTPS vhost.
type dbReadingTLSRegen struct {
	db   *sql.DB
	seen []string
}

func (r *dbReadingTLSRegen) RegenerateTLSVhost(ctx context.Context, websiteID string) error {
	var php, root string
	if err := r.db.QueryRowContext(ctx, `SELECT COALESCE(php_version, ''), document_root FROM websites WHERE id = ?`, websiteID).Scan(&php, &root); err != nil {
		return err
	}
	r.seen = append(r.seen, php+"|"+root)
	return nil
}

func TestUpdatePHPVersionRegeneratesHTTPSWithNewVersion(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	mock := &executor.MockExecutor{
		RunFunc:     func(ctx context.Context, name string, args ...string) (*executor.Result, error) { return &executor.Result{}, nil },
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) { return &executor.Result{}, nil },
	}
	svc := NewService(db, mock, nil)
	regen := &dbReadingTLSRegen{db: db}
	svc.SetTLSVhostRegenerator(regen)
	ctx := context.Background()
	created, err := svc.Create(ctx, CreateRequest{Domain: "shop.example.com", Template: "php", PHPVersion: "8.1", SetupMode: "config-only"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := db.Exec(`UPDATE websites SET status = 'active' WHERE id = ?`, created.ID); err != nil {
		t.Fatal(err)
	}

	version := "8.2"
	if err := svc.Update(ctx, created.ID, UpdateRequest{PHPVersion: &version}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if len(regen.seen) == 0 || !strings.HasPrefix(regen.seen[len(regen.seen)-1], "8.2|") {
		t.Fatalf("HTTPS vhost was rendered with %v, want PHP 8.2 — the old socket is removed right after, causing 502", regen.seen)
	}
}

type failingTLSRegen struct{}

func (failingTLSRegen) RegenerateTLSVhost(context.Context, string) error {
	return errors.New("nginx -t failed")
}

func TestUpdatePHPVersionRestoresRowWhenVhostFails(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	var removed []string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) { return &executor.Result{}, nil },
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "rm" {
				removed = append(removed, strings.Join(args, " "))
			}
			return &executor.Result{}, nil
		},
	}
	svc := NewService(db, mock, nil)
	ctx := context.Background()
	created, err := svc.Create(ctx, CreateRequest{Domain: "shop.example.com", Template: "php", PHPVersion: "8.1", SetupMode: "config-only"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := db.Exec(`UPDATE websites SET status = 'active' WHERE id = ?`, created.ID); err != nil {
		t.Fatal(err)
	}
	svc.SetTLSVhostRegenerator(failingTLSRegen{})

	version := "8.2"
	if err := svc.Update(ctx, created.ID, UpdateRequest{PHPVersion: &version}); err == nil {
		t.Fatal("Update must fail when the vhost cannot be regenerated")
	}
	var php string
	if err := db.QueryRow(`SELECT php_version FROM websites WHERE id = ?`, created.ID).Scan(&php); err != nil {
		t.Fatal(err)
	}
	if php != "8.1" {
		t.Errorf("php_version = %q after a failed switch, want the old 8.1", php)
	}
	for _, r := range removed {
		if strings.Contains(r, "/etc/php/8.1/") {
			t.Errorf("the old pool must stay when the switch fails: rm %s", r)
		}
	}
}

// An app site (Go/Node/Python) runs as a systemd unit that restarts its
// process: Delete must stop and remove the unit before killing the user's
// processes, and drop the user's crontab so a re-created domain does not
// inherit old jobs.
func TestDeleteRemovesAppUnitAndCrontab(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-delete-go", "delete-go.example.com", "go", "", "active")

	var calls []string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			calls = append(calls, strings.Join(append([]string{name}, args...), " "))
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	if err := NewService(db, mock, nil).Delete(context.Background(), "ws-delete-go"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}

	unit := appUnitName("ws-delete-go")
	index := func(want string) int {
		for i, c := range calls {
			if c == want {
				return i
			}
		}
		return -1
	}
	stop := index("systemctl stop " + unit)
	removed := index("rm -f /etc/systemd/system/" + unit)
	kill := index("pkill -TERM -u web_delete_go_example_com")
	crontab := index("crontab -r -u web_delete_go_example_com")
	if stop < 0 || removed < 0 || crontab < 0 {
		t.Fatalf("app unit / crontab not removed; calls:\n%s", strings.Join(calls, "\n"))
	}
	if kill < 0 || stop > kill {
		t.Errorf("the unit must be stopped before the user's processes are killed")
	}
}

// Deleting one PHP site must not restart PHP-FPM for every other site on
// the same version; a graceful reload drops only the removed pool.
func TestDeleteReloadsPHPFPMInsteadOfRestarting(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-delete-php", "delete-php.example.com", "php", "8.3", "active")

	var calls []string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			calls = append(calls, strings.Join(append([]string{name}, args...), " "))
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	if err := NewService(db, mock, nil).Delete(context.Background(), "ws-delete-php"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	joined := strings.Join(calls, "\n")
	if strings.Contains(joined, "systemctl restart php8.3-fpm") {
		t.Error("Delete restarted PHP-FPM for all sites")
	}
	if !strings.Contains(joined, "systemctl reload php8.3-fpm") {
		t.Errorf("Delete must reload PHP-FPM; calls:\n%s", joined)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "pkill") && !strings.HasSuffix(c, "-u web_delete_php_example_com") {
			t.Errorf("pkill must target only the site's user, got %q", c)
		}
		if strings.HasPrefix(c, "rm -rf /home") && c != "rm -rf /home/web_delete_php_example_com" {
			t.Errorf("unexpected home removal %q", c)
		}
	}
}

func TestSuspendWritesThePageWhereNginxServesIt(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-suspend-page", "example.com", "static", "", "active")

	var copiedTo string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "cp" && len(args) == 2 && strings.HasSuffix(args[1], ".html") {
				copiedTo = args[1]
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	svc := NewService(db, mock, nil)
	if err := svc.Suspend(context.Background(), "ws-suspend-page"); err != nil {
		t.Fatalf("Suspend() error = %v", err)
	}
	if copiedTo != "/var/www/jenderal-suspend/suspended.html" {
		t.Fatalf("suspend page copied to %q, want the directory the suspended vhost serves", copiedTo)
	}
	vhost, err := RenderSuspendedVhost(SuspendedVhostData{Domain: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(vhost, "root "+suspendPageDir+";") {
		t.Fatalf("suspended vhost does not serve %s:\n%s", suspendPageDir, vhost)
	}
}

func TestSuspendSurfacesTheFailureReason(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-suspend-fail", "example.com", "static", "", "active")

	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "systemctl" && len(args) > 0 && args[0] == "reload" {
				return &executor.Result{ExitCode: 1, Stderr: "Job for nginx.service failed"}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	svc := NewService(db, mock, nil)
	err := svc.Suspend(context.Background(), "ws-suspend-fail")
	var domainErr *model.DomainError
	if !errors.As(err, &domainErr) {
		t.Fatalf("Suspend() error = %v, want a domain error the UI can show", err)
	}
	if !strings.Contains(domainErr.Message, "Job for nginx.service failed") {
		t.Fatalf("message = %q, want the nginx reason", domainErr.Message)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM websites WHERE id = 'ws-suspend-fail'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "active" {
		t.Fatalf("status = %q, want the site left active", status)
	}
}
