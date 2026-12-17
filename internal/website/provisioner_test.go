package website

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
)

// setupTestDB creates an in-memory SQLite database with the websites and domains tables.
func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}

	// Enable foreign keys.
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	if err != nil {
		t.Fatalf("enable foreign keys: %v", err)
	}

	schema := `
	CREATE TABLE IF NOT EXISTS websites (
		id            TEXT PRIMARY KEY,
		domain        TEXT NOT NULL UNIQUE,
		app_type      TEXT NOT NULL DEFAULT 'php',
		php_version   TEXT,
		document_root TEXT NOT NULL,
		web_user      TEXT NOT NULL UNIQUE,
		status        TEXT NOT NULL DEFAULT 'pending',
		error_message TEXT,
		ssl_enabled   INTEGER NOT NULL DEFAULT 0,
		force_https   INTEGER NOT NULL DEFAULT 1,
		created_at    TEXT NOT NULL,
		updated_at    TEXT NOT NULL
		,framework TEXT NOT NULL DEFAULT 'none'
		,framework_version TEXT NOT NULL DEFAULT ''
		,frontend_stack TEXT NOT NULL DEFAULT ''
		,inertia_adapter TEXT NOT NULL DEFAULT ''
		,project_variant TEXT NOT NULL DEFAULT 'empty'
		,setup_mode TEXT NOT NULL DEFAULT 'config-only'
		,provision_stage TEXT NOT NULL DEFAULT ''
		,provision_log TEXT NOT NULL DEFAULT ''
		,node_version TEXT NOT NULL DEFAULT '24'
		,nginx_profile TEXT NOT NULL DEFAULT ''
		,created_by TEXT NOT NULL DEFAULT ''
		,git_repo TEXT NOT NULL DEFAULT ''
		,git_branch TEXT NOT NULL DEFAULT 'main'
		,git_provider TEXT NOT NULL DEFAULT ''
		,deploy_webhook_secret TEXT NOT NULL DEFAULT ''
		,app_runtime TEXT NOT NULL DEFAULT ''
		,app_port INTEGER NOT NULL DEFAULT 0
		,app_start_command TEXT NOT NULL DEFAULT ''
		,app_build_command TEXT NOT NULL DEFAULT ''
		,octane_enabled INTEGER NOT NULL DEFAULT 0
		,octane_port INTEGER NOT NULL DEFAULT 0
		,octane_workers INTEGER NOT NULL DEFAULT 4
		,proxy_scheme TEXT NOT NULL DEFAULT ''
		,proxy_host TEXT NOT NULL DEFAULT ''
		,proxy_port INTEGER NOT NULL DEFAULT 0
		,app_auto_build INTEGER NOT NULL DEFAULT 1
		,user_domain TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE IF NOT EXISTS domains (
		id         TEXT PRIMARY KEY,
		website_id TEXT NOT NULL REFERENCES websites(id) ON DELETE CASCADE,
		name       TEXT NOT NULL UNIQUE,
		type       TEXT NOT NULL DEFAULT 'alias',
		created_at TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS website_nginx_custom (
		website_id TEXT PRIMARY KEY REFERENCES websites(id) ON DELETE CASCADE,
		content    TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS website_fpm_pools (
		website_id           TEXT PRIMARY KEY REFERENCES websites(id) ON DELETE CASCADE,
		pm                   TEXT NOT NULL DEFAULT 'dynamic',
		max_children         INTEGER NOT NULL DEFAULT 5,
		start_servers        INTEGER NOT NULL DEFAULT 2,
		min_spare_servers    INTEGER NOT NULL DEFAULT 1,
		max_spare_servers    INTEGER NOT NULL DEFAULT 3,
		max_requests         INTEGER NOT NULL DEFAULT 0,
		process_idle_timeout INTEGER NOT NULL DEFAULT 10,
		updated_at           TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS audit_logs (
		id         TEXT PRIMARY KEY,
		user_id    TEXT,
		action     TEXT NOT NULL,
		module     TEXT NOT NULL,
		target     TEXT,
		detail     TEXT,
		ip_address TEXT,
		created_at TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS ssl_certificates (
		id            TEXT PRIMARY KEY,
		website_id    TEXT NOT NULL REFERENCES websites(id) ON DELETE CASCADE,
		domain        TEXT NOT NULL,
		issuer        TEXT NOT NULL DEFAULT 'letsencrypt',
		status        TEXT NOT NULL DEFAULT 'pending',
		expires_at    TEXT,
		auto_renew    INTEGER NOT NULL DEFAULT 1,
		error_message TEXT,
		created_at    TEXT NOT NULL,
		updated_at    TEXT NOT NULL
	);
	`
	_, err = db.Exec(schema)
	if err != nil {
		t.Fatalf("create tables: %v", err)
	}

	return db
}

// insertTestWebsite inserts a website and its primary domain into the test database.
func insertTestWebsite(t *testing.T, db *sql.DB, id, domain, appType, phpVersion, status string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	webUser := DomainToUser(domain)
	docRoot := "/home/" + webUser + "/public"

	_, err := db.Exec(
		`INSERT INTO websites (id, domain, app_type, php_version, document_root, web_user, status, ssl_enabled, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		id, domain, appType, phpVersion, docRoot, webUser, status, now, now,
	)
	if err != nil {
		t.Fatalf("insert website: %v", err)
	}

	_, err = db.Exec(
		`INSERT INTO domains (id, website_id, name, type, created_at) VALUES (?, ?, ?, 'primary', ?)`,
		"dom-"+id, id, domain, now,
	)
	if err != nil {
		t.Fatalf("insert domain: %v", err)
	}
}

// getWebsiteStatus reads the current status and error_message from the DB.
func getWebsiteStatus(t *testing.T, db *sql.DB, id string) (string, string) {
	t.Helper()
	var status string
	var errMsg sql.NullString
	err := db.QueryRow(`SELECT status, error_message FROM websites WHERE id = ?`, id).Scan(&status, &errMsg)
	if err != nil {
		t.Fatalf("get website status: %v", err)
	}
	return status, errMsg.String
}

func TestProvision_Success(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	insertTestWebsite(t, db, "ws-001", "example.com", "php", "8.2", "pending")

	// Track status transitions.
	var mu sync.Mutex
	var statuses []string

	origUpdateStatus := func(ctx context.Context, websiteID, status, errorMessage string) {
		mu.Lock()
		statuses = append(statuses, status)
		mu.Unlock()
	}

	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0, Duration: time.Millisecond}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0, Duration: time.Millisecond}, nil
		},
	}

	prov := NewProvisioner(db, mock, nil)

	// Wrap provision to track status transitions.
	// We call provision directly (synchronous) for testing.
	origProvision := prov.provision

	// Override updateStatus to track transitions.
	_ = origUpdateStatus
	_ = origProvision

	// Just call provision directly.
	prov.provision(context.Background(), "ws-001")

	// Verify final status is active.
	status, errMsg := getWebsiteStatus(t, db, "ws-001")
	if status != "active" {
		t.Errorf("expected status 'active', got %q (error_message: %q)", status, errMsg)
	}
	if errMsg != "" {
		t.Errorf("expected empty error_message, got %q", errMsg)
	}
}

func TestProvisionFrameworkFailurePersistsStageAndLog(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-auto-fail", "auto.example.com", "laravel", "8.3", "pending")
	if _, err := db.Exec(`UPDATE websites SET framework = 'laravel', framework_version = '12', frontend_stack = 'blade', project_variant = 'empty', setup_mode = 'automatic', document_root = '/home/web_auto_example_com/app/public' WHERE id = 'ws-auto-fail'`); err != nil {
		t.Fatal(err)
	}
	var promoted bool
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			joined := strings.Join(append([]string{name}, args...), " ")
			if strings.Contains(joined, "/usr/bin/test") {
				return &executor.Result{ExitCode: 1}, nil
			}
			if strings.Contains(joined, "create-project") {
				return &executor.Result{ExitCode: 1, Stderr: "composer download failed"}, nil
			}
			if strings.Contains(joined, "/usr/bin/mv") {
				promoted = true
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	NewProvisioner(db, mock, nil).provision(context.Background(), "ws-auto-fail")
	var status, stage, log, errorMessage string
	if err := db.QueryRow(`SELECT status, provision_stage, provision_log, error_message FROM websites WHERE id = 'ws-auto-fail'`).Scan(&status, &stage, &log, &errorMessage); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || stage != "installing framework" || !strings.Contains(log, "composer download failed") {
		t.Fatalf("status=%q stage=%q log=%q", status, stage, log)
	}
	if promoted {
		t.Fatal("failed framework staging was promoted")
	}
	if strings.Contains(errorMessage, "composer download failed") || !strings.Contains(errorMessage, "see provisioning log") {
		t.Fatalf("error_message = %q, want concise reference to provisioning log", errorMessage)
	}
}

func TestProvisionLaravelConfigOnlyPublishesPHPCompatibleLanding(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-laravel-config", "config.example.com", "laravel", "8.3", "pending")
	if _, err := db.Exec(`UPDATE websites SET framework = 'laravel', framework_version = '13', setup_mode = 'config-only', document_root = '/home/web_config_example_com/app/public' WHERE id = 'ws-laravel-config'`); err != nil {
		t.Fatal(err)
	}
	var publishedPHP bool
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "-u" && len(args) > 4 && args[2] == "test" {
				return &executor.Result{ExitCode: 1}, nil
			}
			if name == "-u" && len(args) > 4 && args[2] == "ln" && strings.HasSuffix(args[len(args)-1], "/index.php") {
				publishedPHP = true
			}
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoWithInputFunc: func(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	p := NewProvisioner(db, mock, nil)
	p.ipv6Available = func() bool { return false }
	p.provision(context.Background(), "ws-laravel-config")
	status, message := getWebsiteStatus(t, db, "ws-laravel-config")
	if status != "active" {
		t.Fatalf("status = %q, error = %q", status, message)
	}
	if !publishedPHP {
		t.Fatal("Laravel config-only landing was not published as index.php")
	}
}

func TestFailPersistsTerminalStateAfterWorkerContextCanceled(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-canceled", "canceled.example.com", "static", "", "installing")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	NewProvisioner(db, nil, nil).fail(ctx, "ws-canceled", "interrupted by restart")
	status, message := getWebsiteStatus(t, db, "ws-canceled")
	if status != "failed" || !strings.Contains(message, "interrupted") {
		t.Fatalf("status=%q message=%q", status, message)
	}
}

func TestRecoverQueuesInterruptedProvisioningFromDatabase(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	for index, status := range []string{"pending", "installing", "configuring", "validating"} {
		insertTestWebsite(t, db, fmt.Sprintf("ws-recover-%d", index), fmt.Sprintf("recover-%d.example.com", index), "static", "", status)
	}
	p := NewProvisioner(db, nil, nil)
	if err := p.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(p.queue) != 4 {
		t.Fatalf("queued websites = %d, want 4", len(p.queue))
	}
	var recovered int
	if err := db.QueryRow(`SELECT COUNT(*) FROM websites WHERE status = 'pending' AND provision_stage = 'queued'`).Scan(&recovered); err != nil {
		t.Fatal(err)
	}
	if recovered != 4 {
		t.Fatalf("recovered rows = %d, want 4", recovered)
	}
}

func TestQueueReportsCanceledWaitWhenCapacityIsFull(t *testing.T) {
	p := NewProvisioner(nil, nil, nil)
	for index := 0; index < cap(p.queue); index++ {
		if err := p.Queue(context.Background(), fmt.Sprintf("ws-%d", index)); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Queue(ctx, "overflow"); err == nil {
		t.Fatal("Queue() error = nil for canceled full queue")
	}
}

func TestProvisionCreatesDefaultWebsiteFiles(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-defaults", "coming-soon.example.com", "php", "8.2", "pending")

	written := make(map[string]string)
	mock := &executor.MockExecutor{
		RunFunc: func(context.Context, string, ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "-u" && len(args) >= 5 && args[2] == "test" {
				return &executor.Result{ExitCode: 1}, nil
			}
			if name == "-u" && len(args) >= 6 && args[2] == "ln" {
				written[args[len(args)-1]] = written[args[len(args)-2]]
			}
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoWithInputFunc: func(_ context.Context, input, name string, args ...string) (*executor.Result, error) {
			if name != "-u" || len(args) < 5 || args[1] != "--" || args[2] != "tee" {
				t.Fatalf("unexpected default-file command %q %q", name, args)
			}
			written[args[len(args)-1]] = input
			return &executor.Result{ExitCode: 0}, nil
		},
	}

	NewProvisioner(db, mock, nil).provision(context.Background(), "ws-defaults")
	docRoot := "/home/web_coming_soon_example_com/public"
	index := written[docRoot+"/index.html"]
	if !strings.Contains(index, "coming-soon.example.com") || !strings.Contains(index, "Website sedang dikembangkan") {
		t.Fatalf("default index.html does not contain the domain and development message:\n%s", index)
	}
	if !strings.Contains(index, "Jenderal-Panel") {
		t.Fatalf("default index.html is missing Jenderal-Panel branding:\n%s", index)
	}
	if got := written[docRoot+"/robots.txt"]; got != "User-agent: *\nDisallow: /\n" {
		t.Fatalf("robots.txt = %q, want crawler blocking defaults", got)
	}
	if strings.Contains(index, "cdn.tailwindcss.com") || !strings.Contains(index, "jenderal-landing.css") {
		t.Fatalf("default index.html must use the local compiled Tailwind stylesheet:\n%s", index)
	}
	if css := written[docRoot+"/jenderal-landing.css"]; !strings.Contains(css, "tailwindcss") {
		t.Fatalf("compiled Tailwind stylesheet was not provisioned: %q", css)
	}
}

func TestEnsureServingPermissionsGrantsOnlyNginxGroupAccessWithoutPrivilegedChmod(t *testing.T) {
	var commands [][]string
	mock := &executor.MockExecutor{
		RunFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			commands = append(commands, append([]string{name}, args...))
			// setfacl --version probe: ACL tooling is available.
			return &executor.Result{ExitCode: 0, Stdout: "setfacl 2.3.2\n"}, nil
		},
		RunSudoFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			commands = append(commands, append([]string{name}, args...))
			if name == "cat" {
				return &executor.Result{ExitCode: 0, Stdout: "user www-data;\n"}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	w := websiteRow{
		Domain:       "example.com",
		WebUser:      "web_example_com",
		DocumentRoot: "/home/web_example_com/public/.",
	}

	if err := NewProvisioner(nil, mock, nil).ensureServingPermissions(context.Background(), w); err != nil {
		t.Fatal(err)
	}

	joined := make([]string, 0, len(commands))
	for _, command := range commands {
		joined = append(joined, strings.Join(command, "\x00"))
	}
	all := strings.Join(joined, "\n")

	for _, want := range []string{
		// Boundaries stay owned by the site account and the nginx group.
		"chown\x00-h\x00web_example_com:www-data",
		// The site account applies its own boundary modes.
		"-u\x00web_example_com\x00--\x00chmod\x000710",
		// Nginx (www-data) gets traverse/read ACLs, not blanket modes.
		"setfacl\x00-m\x00u:www-data:x\x00--\x00/home/web_example_com",
		"setfacl\x00-R\x00-m\x00u:www-data:rX\x00--\x00/home/web_example_com/public",
		// The document root tree stays world-readable for the nginx worker.
		"chmod\x00-R\x00o+rX",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("expected serving permissions to include %q, got:\n%s", want, all)
		}
	}
	for _, banned := range []string{"0777", "o+rw", "chown -R"} {
		if strings.Contains(all, banned) {
			t.Errorf("serving permissions must not use %q:\n%s", banned, all)
		}
	}
}

func TestEnsureServingPermissionsSupportsCanonicalAppPublicRoot(t *testing.T) {
	var commands [][]string
	mock := &executor.MockExecutor{
		RunFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			commands = append(commands, append([]string{name}, args...))
			return &executor.Result{ExitCode: 0, Stdout: "setfacl 2.3.2\n"}, nil
		},
		RunSudoFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			commands = append(commands, append([]string{name}, args...))
			if name == "cat" {
				return &executor.Result{ExitCode: 0, Stdout: "user www-data;\n"}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	w := websiteRow{Domain: "example.com", WebUser: "web_example_com", DocumentRoot: "/home/web_example_com/app/public/."}
	if err := NewProvisioner(nil, mock, nil).ensureServingPermissions(context.Background(), w); err != nil {
		t.Fatal(err)
	}

	joined := make([]string, 0, len(commands))
	for _, command := range commands {
		joined = append(joined, strings.Join(command, "\x00"))
	}
	all := strings.Join(joined, "\n")

	for _, want := range []string{
		"chown\x00-h\x00web_example_com:www-data\x00--\x00/home/web_example_com\x00/home/web_example_com/app\x00/home/web_example_com/app/public",
		"-u\x00web_example_com\x00--\x00chmod\x000710\x00--\x00/home/web_example_com/app",
		"chmod\x00-R\x00o+rX\x00--\x00/home/web_example_com/app/public",
		"setfacl\x00-R\x00-m\x00u:www-data:rX\x00--\x00/home/web_example_com/app/public",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("expected serving permissions to include %q, got:\n%s", want, all)
		}
	}
}

func TestEnsureWebsiteFileAtomicallyPreservesConcurrentDestination(t *testing.T) {
	var temporaryPath string
	linked := false
	existenceChecks := 0
	mock := &executor.MockExecutor{
		RunSudoWithInputFunc: func(_ context.Context, _ string, name string, args ...string) (*executor.Result, error) {
			if name != "-u" || args[2] != "tee" {
				t.Fatalf("unexpected write command %q %q", name, args)
			}
			temporaryPath = args[len(args)-1]
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "-u" && args[2] == "ln" {
				linked = true
				if len(args) < 7 || args[3] != "-T" || args[4] != "--" {
					t.Fatalf("atomic publish must use ln -T --, got %q", args)
				}
				return &executor.Result{ExitCode: 1, Stderr: "File exists"}, nil
			}
			if name == "-u" && args[2] == "test" && args[3] == "-e" {
				existenceChecks++
				if existenceChecks > 1 {
					return &executor.Result{ExitCode: 0}, nil
				}
				return &executor.Result{ExitCode: 1}, nil
			}
			if name == "-u" && args[2] == "test" {
				return &executor.Result{ExitCode: 1}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}

	w := websiteRow{DocumentRoot: "/home/web_example/public", WebUser: "web_example"}
	if err := NewProvisioner(nil, mock, nil).ensureWebsiteFile(context.Background(), w, "index.html", "default"); err != nil {
		t.Fatalf("ensureWebsiteFile() error = %v", err)
	}
	if !linked {
		t.Fatal("default file was not published with an atomic hard link")
	}
	if temporaryPath == w.DocumentRoot+"/index.html" || !strings.HasPrefix(temporaryPath, w.DocumentRoot+"/.jenderal-") {
		t.Fatalf("temporary write path = %q", temporaryPath)
	}
}

func TestEnsureWebsiteFilePreservesDanglingSymlink(t *testing.T) {
	var testedSymlink bool
	mock := &executor.MockExecutor{
		RunSudoWithInputFunc: func(_ context.Context, _ string, _ string, args ...string) (*executor.Result, error) {
			if args[len(args)-1] == "/home/web_example/public/index.html" {
				t.Fatal("must not write through the final destination")
			}
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "-u" && args[2] == "ln" {
				if len(args) < 7 || args[3] != "-T" || args[4] != "--" {
					t.Fatalf("symlink-safe publish must use ln -T --, got %q", args)
				}
				return &executor.Result{ExitCode: 1, Stderr: "File exists"}, nil
			}
			if name == "-u" && args[2] == "test" {
				if args[3] == "-L" {
					testedSymlink = true
					return &executor.Result{ExitCode: 0}, nil
				}
				return &executor.Result{ExitCode: 1}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}

	w := websiteRow{DocumentRoot: "/home/web_example/public", WebUser: "web_example"}
	if err := NewProvisioner(nil, mock, nil).ensureWebsiteFile(context.Background(), w, "index.html", "default"); err != nil {
		t.Fatalf("ensureWebsiteFile() error = %v", err)
	}
	if !testedSymlink {
		t.Fatal("dangling symlink was not recognized as an existing destination")
	}
}

func TestProvisionDoesNotOverwriteExistingDefaultWebsiteFiles(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-existing", "existing.example.com", "static", "", "pending")

	mock := &executor.MockExecutor{
		RunFunc: func(context.Context, string, ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "-u" && len(args) >= 5 && args[2] == "test" {
				return &executor.Result{ExitCode: 0}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoWithInputFunc: func(context.Context, string, string, ...string) (*executor.Result, error) {
			t.Fatal("existing website files must not be overwritten")
			return nil, nil
		},
	}

	NewProvisioner(db, mock, nil).provision(context.Background(), "ws-existing")
	status, errMsg := getWebsiteStatus(t, db, "ws-existing")
	if status != "active" {
		t.Fatalf("website status = %q, want active; error = %q", status, errMsg)
	}
}

func TestProvisionUsesDetectedIPv6Capability(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	insertTestWebsite(t, db, "ws-ipv6", "ipv6.example.com", "static", "", "pending")

	var vhost string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0, Duration: time.Millisecond}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "cp" && len(args) == 2 && args[1] == "/etc/nginx/sites-available/ipv6.example.com" {
				content, err := os.ReadFile(args[0])
				if err != nil {
					t.Fatalf("read rendered vhost: %v", err)
				}
				vhost = string(content)
			}
			return &executor.Result{ExitCode: 0, Duration: time.Millisecond}, nil
		},
	}

	prov := NewProvisioner(db, mock, nil)
	prov.ipv6Available = func() bool { return true }
	prov.provision(context.Background(), "ws-ipv6")

	if !strings.Contains(vhost, "listen [::]:80;") {
		t.Fatalf("provisioned vhost did not use detected IPv6 support:\n%s", vhost)
	}
}

func TestProvision_NginxFail(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	insertTestWebsite(t, db, "ws-002", "fail.example.com", "php", "8.2", "pending")

	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0, Duration: time.Millisecond}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			// Make nginx -t fail.
			if name == "nginx" && len(args) > 0 && args[0] == "-t" {
				return &executor.Result{
					ExitCode: 1,
					Stderr:   "nginx: configuration file test failed",
					Duration: time.Millisecond,
				}, nil
			}
			return &executor.Result{ExitCode: 0, Duration: time.Millisecond}, nil
		},
	}

	prov := NewProvisioner(db, mock, nil)
	prov.provision(context.Background(), "ws-002")

	status, errMsg := getWebsiteStatus(t, db, "ws-002")
	if status != "failed" {
		t.Errorf("expected status 'failed', got %q", status)
	}
	if !strings.Contains(errMsg, "nginx config test failed") {
		t.Errorf("expected error_message to contain 'nginx config test failed', got %q", errMsg)
	}
}

type fakeSSHAccountGranter struct {
	calls []string
}

func (f *fakeSSHAccountGranter) SyncOwnedWebsites(_ context.Context, userID string) error {
	f.calls = append(f.calls, userID)
	return nil
}

func TestGrantOwnerSSHAccessOnlyForOwnedSites(t *testing.T) {
	fake := &fakeSSHAccountGranter{}
	p := NewProvisioner(nil, nil, nil)
	p.SetSSHAccounts(fake)

	p.grantOwnerSSHAccess(context.Background(), websiteRow{ID: "w-1", CreatedBy: "user-1"})
	if len(fake.calls) != 1 || fake.calls[0] != "user-1" {
		t.Fatalf("calls = %v, want one sync for user-1", fake.calls)
	}

	fake.calls = nil
	p.grantOwnerSSHAccess(context.Background(), websiteRow{ID: "w-2", CreatedBy: ""})
	if len(fake.calls) != 0 {
		t.Errorf("legacy sites without an owner must not sync, calls = %v", fake.calls)
	}

	p.sshAccounts = nil
	p.grantOwnerSSHAccess(context.Background(), websiteRow{ID: "w-3", CreatedBy: "user-1"})
	if len(fake.calls) != 0 {
		t.Errorf("nil SSH wiring must not sync, calls = %v", fake.calls)
	}
}

func TestEnsureWebUserHealsStaleGroup(t *testing.T) {
	// A partial delete can leave the group behind while the user is gone.
	// useradd then exits 9 ("group exists") and the account is never
	// created; the recreate must drop the stale group and retry.
	var calls []string
	mock := &executor.MockExecutor{
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			calls = append(calls, name)
			switch {
			case name == "useradd" && len(calls) == 1:
				return &executor.Result{ExitCode: 9, Stderr: "useradd: group web_stale_example_com exists"}, nil
			case name == "id":
				return &executor.Result{ExitCode: 1}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	p := &Provisioner{exec: mock}

	if err := p.ensureWebUser(context.Background(), "ws-heal", "web_stale_example_com", "/home/web_stale_example_com"); err != nil {
		t.Fatalf("ensureWebUser() error = %v", err)
	}

	sawGroupdel := false
	for _, c := range calls {
		if c == "groupdel" {
			sawGroupdel = true
		}
	}
	if !sawGroupdel {
		t.Errorf("stale group was not removed, calls = %v", calls)
	}
	if calls[len(calls)-1] != "useradd" {
		t.Errorf("useradd was not retried after clearing the group, calls = %v", calls)
	}
}

func TestEnsureWebUserAcceptsExistingUser(t *testing.T) {
	// Exit 9 with the user present is the recreate-reuse path: the account
	// must be kept and no group cleanup may run.
	var calls []string
	mock := &executor.MockExecutor{
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			calls = append(calls, name)
			switch {
			case name == "useradd":
				return &executor.Result{ExitCode: 9, Stderr: "useradd: user 'web_reuse_example_com' already exists"}, nil
			case name == "id":
				return &executor.Result{ExitCode: 0}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	p := &Provisioner{exec: mock}

	if err := p.ensureWebUser(context.Background(), "ws-reuse", "web_reuse_example_com", "/home/web_reuse_example_com"); err != nil {
		t.Fatalf("ensureWebUser() error = %v", err)
	}
	for _, c := range calls {
		if c == "groupdel" {
			t.Error("groupdel must not run when the user still exists")
		}
	}
}

func TestEnsureWebUserFailsOnUseraddError(t *testing.T) {
	mock := &executor.MockExecutor{
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 3, Stderr: "useradd: invalid argument to option"}, nil
		},
	}
	p := &Provisioner{exec: mock}

	err := p.ensureWebUser(context.Background(), "ws-fail", "web_fail_example_com", "/home/web_fail_example_com")
	if err == nil || !strings.Contains(err.Error(), "create user failed") {
		t.Fatalf("expected a create user failure, got %v", err)
	}
}

func insertGoTestWebsite(t *testing.T, db *sql.DB, id, domain string) {
	t.Helper()
	insertTestWebsite(t, db, id, domain, "go", "", "pending")
	webUser := DomainToUser(domain)
	if _, err := db.Exec(`UPDATE websites SET app_runtime = '', app_port = 0, app_start_command = './app',
		app_build_command = 'go build -o app .', document_root = ?, nginx_profile = 'app-proxy', framework = 'go' WHERE id = ?`,
		"/home/"+webUser+"/app/public", id); err != nil {
		t.Fatal(err)
	}
}

func TestProvision_GoSite_AllocatesPortWritesUnitWithoutStart(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertGoTestWebsite(t, db, "ws-go", "go.example.com")

	var teeFiles []struct{ path, content string }
	var sudoCommands [][]string
	var vhostContent string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "test" {
				return &executor.Result{ExitCode: 1}, nil
			}
			return &executor.Result{ExitCode: 0, Stdout: "go version go1.27.1 linux/amd64"}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			sudoCommands = append(sudoCommands, append([]string{name}, args...))
			if name == "test" {
				// Legacy-layout probe misses: provisioning uses <home>/app.
				return &executor.Result{ExitCode: 1}, nil
			}
			if name == "cp" && len(args) == 2 && strings.Contains(args[1], "sites-available") {
				if b, err := os.ReadFile(args[0]); err == nil {
					vhostContent = string(b)
				}
			}
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoWithInputFunc: func(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
			if len(args) >= 1 {
				teeFiles = append(teeFiles, struct{ path, content string }{args[len(args)-1], input})
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	NewProvisioner(db, mock, nil).provision(context.Background(), "ws-go")

	status, errMsg := getWebsiteStatus(t, db, "ws-go")
	if status != "active" {
		t.Fatalf("status = %q (%s), want active", status, errMsg)
	}
	var port int
	var runtime string
	if err := db.QueryRow(`SELECT app_port, app_runtime FROM websites WHERE id = 'ws-go'`).Scan(&port, &runtime); err != nil {
		t.Fatal(err)
	}
	if port < 8200 || port > 8299 {
		t.Fatalf("app_port = %d, want 8200-8299", port)
	}
	if runtime != "go" {
		t.Fatalf("app_runtime = %q, want go", runtime)
	}
	var unit string
	for _, f := range teeFiles {
		if strings.Contains(f.path, "jenderal-app-ws-go.service") {
			unit = f.content
		}
	}
	if unit == "" {
		t.Fatalf("app unit not written; tee files = %+v", teeFiles)
	}
	if !strings.Contains(unit, "Environment=PORT=") {
		t.Errorf("unit missing PORT env:\n%s", unit)
	}
	if !strings.Contains(vhostContent, "proxy_pass http://127.0.0.1:") {
		t.Errorf("vhost missing app proxy:\n%s", vhostContent)
	}
	for _, c := range sudoCommands {
		if c[0] == "systemctl" && len(c) >= 2 && c[1] == "start" && strings.Contains(strings.Join(c, " "), "jenderal-app") {
			t.Fatalf("app unit must not start during provisioning; calls = %#v", sudoCommands)
		}
	}
}

func TestProvision_LaravelSite_NoAppUnit(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-lrv", "lrv.example.com", "php", "8.3", "pending")
	if _, err := db.Exec(`UPDATE websites SET framework = 'laravel', framework_version = '12', setup_mode = 'config-only',
		document_root = '/home/web_lrv_example_com/app/public' WHERE id = 'ws-lrv'`); err != nil {
		t.Fatal(err)
	}
	var teePaths []string
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoWithInputFunc: func(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
			if len(args) >= 1 && strings.Contains(args[len(args)-1], "jenderal-app-") {
				teePaths = append(teePaths, args[len(args)-1])
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	NewProvisioner(db, mock, nil).provision(context.Background(), "ws-lrv")
	for _, p := range teePaths {
		if strings.Contains(p, "jenderal-app-") {
			t.Errorf("app unit written for laravel site: %s", p)
		}
	}
	var port int
	if err := db.QueryRow(`SELECT app_port FROM websites WHERE id = 'ws-lrv'`).Scan(&port); err != nil {
		t.Fatal(err)
	}
	if port != 0 {
		t.Fatalf("app_port = %d, want 0 for laravel site", port)
	}
}

func TestProvision_GoSite_InstallsToolchainWhenMissing(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertGoTestWebsite(t, db, "ws-go2", "go2.example.com")
	installCalled := false
	mock := &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "/usr/local/go/bin/go" {
				return &executor.Result{ExitCode: 1}, nil
			}
			if name == "test" {
				return &executor.Result{ExitCode: 1}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "test" {
				return &executor.Result{ExitCode: 1}, nil
			}
			if name == "bash" && len(args) >= 2 && args[0] == "-c" && strings.Contains(args[1], "1.27.1") {
				installCalled = true
				return &executor.Result{ExitCode: 0, Stdout: "go version go1.27.1 linux/amd64"}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoWithInputFunc: func(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
	}
	NewProvisioner(db, mock, nil).provision(context.Background(), "ws-go2")
	if !installCalled {
		t.Fatal("toolchain install script was not executed")
	}
	status, errMsg := getWebsiteStatus(t, db, "ws-go2")
	if status != "active" {
		t.Fatalf("status = %q (%s), want active", status, errMsg)
	}
}
