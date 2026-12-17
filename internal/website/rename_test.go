package website

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

// renameMock records sudo calls; "test -e/-f" probes answer "missing" and
// nginx -t answers nginxExit.
func renameMock(calls *[]string, nginxExit int) *executor.MockExecutor {
	return &executor.MockExecutor{
		RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			return &executor.Result{ExitCode: 0}, nil
		},
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			line := strings.Join(append([]string{name}, args...), " ")
			*calls = append(*calls, line)
			if name == "test" {
				return &executor.Result{ExitCode: 1}, nil
			}
			if name == "nginx" && len(args) == 1 && args[0] == "-t" {
				return &executor.Result{ExitCode: nginxExit, Stderr: "emerg: broken"}, nil
			}
			return &executor.Result{ExitCode: 0}, nil
		},
	}
}

func hasCall(calls []string, want string) bool {
	for _, c := range calls {
		if c == want {
			return true
		}
	}
	return false
}

type fakeDomainSSL struct {
	removed   []string
	hadActive bool
	issued    chan string
}

func (f *fakeDomainSSL) RemoveDomainCertificates(ctx context.Context, websiteID, domain string) (bool, error) {
	f.removed = append(f.removed, domain)
	return f.hadActive, nil
}

func (f *fakeDomainSSL) Issue(ctx context.Context, websiteID, domain string) (model.SSLCertificate, error) {
	f.issued <- domain
	return model.SSLCertificate{Domain: domain, Status: "active"}, nil
}

func TestChangeDomainMovesTheSiteToTheNewDomain(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-rename", "old.example.com", "php", "8.3", "active")
	if _, err := db.Exec(`CREATE TABLE backups (id TEXT, type TEXT, target TEXT);
		CREATE TABLE backup_schedules (id TEXT, type TEXT, target TEXT);
		INSERT INTO backups VALUES ('b1', 'website', 'old.example.com');
		INSERT INTO backup_schedules VALUES ('s1', 'website', 'old.example.com');`); err != nil {
		t.Fatal(err)
	}

	var calls []string
	svc := NewService(db, renameMock(&calls, 0), nil)
	ssl := &fakeDomainSSL{hadActive: true, issued: make(chan string, 1)}
	svc.SetDomainSSL(ssl)

	result, err := svc.ChangeDomain(context.Background(), "ws-rename", "New.Example.com")
	if err != nil {
		t.Fatalf("ChangeDomain: %v", err)
	}
	if result.Website.Domain != "new.example.com" || !result.SSLRequested {
		t.Fatalf("result = %+v", result)
	}

	var domain, userDomain, webUser, primary string
	if err := db.QueryRow(`SELECT domain, user_domain, web_user FROM websites WHERE id = 'ws-rename'`).Scan(&domain, &userDomain, &webUser); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT name FROM domains WHERE website_id = 'ws-rename' AND type = 'primary'`).Scan(&primary); err != nil {
		t.Fatal(err)
	}
	if domain != "new.example.com" || primary != "new.example.com" {
		t.Errorf("domain = %q, primary = %q", domain, primary)
	}
	if userDomain != "old.example.com" || webUser != DomainToUser("old.example.com") {
		t.Errorf("system user must stay: user_domain = %q, web_user = %q", userDomain, webUser)
	}
	for _, table := range []string{"backups", "backup_schedules"} {
		var target string
		_ = db.QueryRow(`SELECT target FROM ` + table).Scan(&target)
		if target != "new.example.com" {
			t.Errorf("%s target = %q", table, target)
		}
	}

	for _, want := range []string{
		"ln -sfn /etc/nginx/sites-available/new.example.com /etc/nginx/sites-enabled/new.example.com",
		"php-fpm8.3 -t",
		"rm -f /etc/nginx/sites-enabled/old.example.com",
		"rm -f /etc/nginx/sites-available/old.example.com",
		"rm -f /etc/nginx/sites-available/old.example.com.ssl",
		"rm -f /etc/php/8.3/fpm/pool.d/old.example.com.conf",
		"systemctl reload php8.3-fpm",
	} {
		if !hasCall(calls, want) {
			t.Errorf("missing call %q", want)
		}
	}
	for _, c := range calls {
		if strings.Contains(c, "restart") {
			t.Errorf("a domain change must not restart shared services: %q", c)
		}
		if strings.HasPrefix(c, "rm") && strings.Contains(c, "new.example.com") {
			t.Errorf("new-domain files removed: %q", c)
		}
	}
	if len(ssl.removed) != 1 || ssl.removed[0] != "old.example.com" {
		t.Errorf("old certificates removed for %v", ssl.removed)
	}
	select {
	case d := <-ssl.issued:
		if d != "new.example.com" {
			t.Errorf("certificate requested for %q", d)
		}
	case <-time.After(2 * time.Second):
		t.Error("no certificate requested for the new domain")
	}

	// The renamed site keeps its old system user; deleting it must still
	// pass the user-name safety check.
	calls = nil
	if err := svc.Delete(context.Background(), "ws-rename"); err != nil {
		t.Fatalf("Delete after rename: %v", err)
	}
	if !hasCall(calls, "rm -rf /home/"+DomainToUser("old.example.com")) {
		t.Error("delete after rename did not remove the site's home")
	}
}

func TestChangeDomainRollsBackWhenNginxRejectsTheConfig(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-rename-bad", "keep.example.com", "static", "", "active")

	var calls []string
	svc := NewService(db, renameMock(&calls, 1), nil)
	if _, err := svc.ChangeDomain(context.Background(), "ws-rename-bad", "other.example.com"); err == nil {
		t.Fatal("a rejected nginx config must fail the change")
	}
	var domain, primary string
	_ = db.QueryRow(`SELECT domain FROM websites WHERE id = 'ws-rename-bad'`).Scan(&domain)
	_ = db.QueryRow(`SELECT name FROM domains WHERE website_id = 'ws-rename-bad' AND type = 'primary'`).Scan(&primary)
	if domain != "keep.example.com" || primary != "keep.example.com" {
		t.Errorf("domain not restored: %q / %q", domain, primary)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "rm") && strings.Contains(c, "keep.example.com") {
			t.Errorf("old-domain file removed on failure: %q", c)
		}
	}
	if !hasCall(calls, "rm -f /etc/nginx/sites-enabled/other.example.com /etc/nginx/sites-available/other.example.com "+wpHardeningPath("other.example.com")) {
		t.Errorf("new-domain files not cleaned up; calls:\n%s", strings.Join(calls, "\n"))
	}
}

func TestChangeDomainRejectsDomainsOfOtherSites(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-a", "a.example.com", "static", "", "active")
	insertTestWebsite(t, db, "ws-b", "b.example.com", "static", "", "active")
	if _, err := db.Exec(`INSERT INTO domains (id, website_id, name, type, created_at) VALUES ('alias-b', 'ws-b', 'www.b.example.com', 'alias', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var calls []string
	svc := NewService(db, renameMock(&calls, 0), nil)
	for _, d := range []string{"b.example.com", "www.b.example.com", "a.example.com", "not a domain", "localhost"} {
		if _, err := svc.ChangeDomain(context.Background(), "ws-a", d); err == nil {
			t.Errorf("ChangeDomain(%q) must be rejected", d)
		}
	}
}

func TestChangeDomainPromotesOwnAlias(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-promote", "promote.example.com", "static", "", "active")
	if _, err := db.Exec(`INSERT INTO domains (id, website_id, name, type, created_at) VALUES ('alias-p', 'ws-promote', 'www.promote.example.com', 'alias', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var calls []string
	svc := NewService(db, renameMock(&calls, 0), nil)
	if _, err := svc.ChangeDomain(context.Background(), "ws-promote", "www.promote.example.com"); err != nil {
		t.Fatalf("ChangeDomain: %v", err)
	}
	var count int
	_ = db.QueryRow(`SELECT COUNT(*) FROM domains WHERE website_id = 'ws-promote'`).Scan(&count)
	if count != 1 {
		t.Errorf("domains rows = %d, want 1 (alias promoted, old domain removed)", count)
	}
}
