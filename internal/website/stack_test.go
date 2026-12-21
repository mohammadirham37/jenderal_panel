package website

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

func stackMock(calls *[]string, nginxExit int) *executor.MockExecutor {
	m := renameMock(calls, nginxExit)
	m.RunSudoWithInputFunc = func(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
		*calls = append(*calls, "input: "+strings.Join(append([]string{name}, args...), " "))
		return &executor.Result{ExitCode: 0}, nil
	}
	return m
}

func TestChangeStackFromLaravelToGo(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-stack", "shop.example.com", "laravel", "8.3", "active")
	if _, err := db.Exec(`UPDATE websites SET framework = 'laravel', framework_version = '12', document_root = '/home/shop_example_com/app/public' WHERE id = 'ws-stack'`); err != nil {
		t.Fatal(err)
	}
	var calls []string
	svc := NewService(db, stackMock(&calls, 0), nil)

	w, err := svc.ChangeStack(context.Background(), "ws-stack", ChangeStackRequest{Template: "go-build"})
	if err != nil {
		t.Fatalf("ChangeStack() error = %v", err)
	}
	if w.AppType != "go" || w.AppRuntime != "go" || w.PHPVersion != "" || w.Framework != "go" {
		t.Fatalf("stack = %s/%s php=%q framework=%q", w.AppType, w.AppRuntime, w.PHPVersion, w.Framework)
	}
	if w.AppPort <= 0 || w.AppStartCommand != "./app" {
		t.Fatalf("app port %d, start %q", w.AppPort, w.AppStartCommand)
	}
	if w.DocumentRoot != "/home/"+w.WebUser+"/app/public" {
		t.Fatalf("document root = %q", w.DocumentRoot)
	}
	if !hasCall(calls, "rm -f /etc/php/8.3/fpm/pool.d/shop.example.com.conf") {
		t.Errorf("old PHP-FPM pool was not removed: %v", calls)
	}
	if !hasCall(calls, "systemctl enable "+appUnitName("ws-stack")) {
		t.Errorf("Go app unit was not installed: %v", calls)
	}
}

func TestChangeStackFromGoToLaravel(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-stack-go", "api.example.com", "go", "", "active")
	if _, err := db.Exec(`UPDATE websites SET framework = 'go', app_runtime = 'go', app_port = 9012, app_start_command = './app', document_root = '/home/api_example_com/app/public' WHERE id = 'ws-stack-go'`); err != nil {
		t.Fatal(err)
	}
	var calls []string
	svc := NewService(db, stackMock(&calls, 0), nil)

	w, err := svc.ChangeStack(context.Background(), "ws-stack-go", ChangeStackRequest{Template: "laravel", PHPVersion: "8.3", FrameworkVersion: "12"})
	if err != nil {
		t.Fatalf("ChangeStack() error = %v", err)
	}
	if w.AppType != "laravel" || w.PHPVersion != "8.3" || w.AppRuntime != "" || w.AppStartCommand != "" {
		t.Fatalf("stack = %s php=%q runtime=%q start=%q", w.AppType, w.PHPVersion, w.AppRuntime, w.AppStartCommand)
	}
	if !hasCall(calls, "systemctl stop "+appUnitName("ws-stack-go")) {
		t.Errorf("old app service was not stopped: %v", calls)
	}
	if !hasCall(calls, "systemctl restart php8.3-fpm") {
		t.Errorf("PHP-FPM was not restarted for the new pool: %v", calls)
	}
}

func TestChangeStackRestoresTheSiteWhenNginxRejectsIt(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-stack-bad", "bad.example.com", "php", "8.3", "active")
	var calls []string
	svc := NewService(db, stackMock(&calls, 1), nil)

	_, err := svc.ChangeStack(context.Background(), "ws-stack-bad", ChangeStackRequest{Template: "static"})
	var domainErr *model.DomainError
	if !errors.As(err, &domainErr) || !strings.Contains(domainErr.Message, "nginx rejected") {
		t.Fatalf("err = %v, want a visible nginx error", err)
	}
	w, err := svc.Get(context.Background(), "ws-stack-bad")
	if err != nil {
		t.Fatal(err)
	}
	if w.AppType != "php" || w.PHPVersion != "8.3" {
		t.Fatalf("site not restored: %s php=%q", w.AppType, w.PHPVersion)
	}
	if hasCall(calls, "rm -f /etc/php/8.3/fpm/pool.d/bad.example.com.conf") {
		t.Errorf("old pool removed although the switch failed")
	}
}

func TestChangeStackRejectsInvalidRequests(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-stack-busy", "busy.example.com", "php", "8.3", "installing")
	insertTestWebsite(t, db, "ws-stack-same", "same.example.com", "static", "", "active")
	var calls []string
	svc := NewService(db, stackMock(&calls, 0), nil)

	for _, c := range []struct {
		id  string
		req ChangeStackRequest
	}{
		{"ws-stack-busy", ChangeStackRequest{Template: "static"}},
		{"ws-stack-same", ChangeStackRequest{Template: "laravel-octane"}},
		{"ws-stack-same", ChangeStackRequest{Template: "static"}},
		{"ws-stack-same", ChangeStackRequest{Template: "reverse-proxy", ProxyHost: "", ProxyPort: 0}},
		{"ws-stack-same", ChangeStackRequest{Template: "nope"}},
	} {
		_, err := svc.ChangeStack(context.Background(), c.id, c.req)
		var domainErr *model.DomainError
		if !errors.As(err, &domainErr) || domainErr.Code != "VALIDATION_ERROR" {
			t.Errorf("%s %+v: err = %v, want a validation error", c.id, c.req, err)
		}
	}
}
