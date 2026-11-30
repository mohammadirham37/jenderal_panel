package website

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

func TestRenderPoolDefaultsMatchThePreviousPool(t *testing.T) {
	out, err := RenderPool(PoolData{Domain: "a.test", WebUser: "web_a", PHPVersion: "8.3", HomeDir: "/home/web_a", LogDir: "/home/web_a/logs"})
	if err != nil {
		t.Fatal(err)
	}
	want := "pm = dynamic\npm.max_children = 5\npm.start_servers = 2\npm.min_spare_servers = 1\npm.max_spare_servers = 3\n\nphp_admin_value"
	if !strings.Contains(out, want) {
		t.Errorf("default pool changed:\n%s", out)
	}
}

func TestRenderPoolPerPM(t *testing.T) {
	cases := []struct {
		pool    FPMPoolSettings
		want    []string
		notWant []string
	}{
		{
			FPMPoolSettings{PM: "ondemand", MaxChildren: 20, ProcessIdleTimeout: 15, MaxRequests: 500},
			[]string{"pm = ondemand", "pm.max_children = 20", "pm.process_idle_timeout = 15s", "pm.max_requests = 500"},
			[]string{"start_servers", "spare"},
		},
		{
			FPMPoolSettings{PM: "static", MaxChildren: 8},
			[]string{"pm = static", "pm.max_children = 8"},
			[]string{"start_servers", "spare", "idle_timeout", "max_requests"},
		},
	}
	for _, c := range cases {
		out, err := RenderPool(PoolData{Domain: "a.test", WebUser: "web_a", PHPVersion: "8.3", Pool: c.pool})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: missing %q in\n%s", c.pool.PM, w, out)
			}
		}
		for _, w := range c.notWant {
			if strings.Contains(out, w) {
				t.Errorf("%s: unexpected %q in\n%s", c.pool.PM, w, out)
			}
		}
	}
}

func TestFPMPoolValidate(t *testing.T) {
	ok := []FPMPoolSettings{
		DefaultFPMPoolSettings(),
		{PM: "dynamic", MaxChildren: 30, StartServers: 4, MinSpareServers: 2, MaxSpareServers: 6, MaxRequests: 500},
		{PM: "ondemand", MaxChildren: 10, ProcessIdleTimeout: 10},
		{PM: "static", MaxChildren: 1},
	}
	for _, p := range ok {
		if err := p.Validate(); err != nil {
			t.Errorf("%+v: %v", p, err)
		}
	}
	bad := []FPMPoolSettings{
		{PM: "auto", MaxChildren: 5},
		{PM: "static", MaxChildren: 0},
		{PM: "static", MaxChildren: maxFPMChildren + 1},
		{PM: "static", MaxChildren: 5, MaxRequests: -1},
		{PM: "dynamic", MaxChildren: 5, StartServers: 2, MinSpareServers: 0, MaxSpareServers: 3},
		{PM: "dynamic", MaxChildren: 5, StartServers: 2, MinSpareServers: 3, MaxSpareServers: 2},
		{PM: "dynamic", MaxChildren: 4, StartServers: 2, MinSpareServers: 1, MaxSpareServers: 5},
		{PM: "dynamic", MaxChildren: 5, StartServers: 4, MinSpareServers: 1, MaxSpareServers: 3},
		{PM: "ondemand", MaxChildren: 5, ProcessIdleTimeout: 0},
	}
	for _, p := range bad {
		var de *model.DomainError
		if err := p.Validate(); !errors.As(err, &de) {
			t.Errorf("%+v: want validation error, got %v", p, err)
		}
	}
}

func newFPMService(t *testing.T, fpmTestExit int) (*Service, *[]string) {
	t.Helper()
	db := setupTestDB(t)
	t.Cleanup(func() { db.Close() })
	insertTestWebsite(t, db, "w1", "shop.test", "php", "8.3", "active")
	var calls []string
	mock := &executor.MockExecutor{
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			calls = append(calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
			switch name {
			case "cat":
				return &executor.Result{Stdout: "[shop.test]\nold pool\n"}, nil
			case "php-fpm8.3":
				return &executor.Result{ExitCode: fpmTestExit, Stderr: "ERROR: bad pool"}, nil
			}
			return &executor.Result{}, nil
		},
	}
	return NewService(db, mock, nil), &calls
}

func TestSaveFPMPoolWritesTestsPersistsAndReloads(t *testing.T) {
	svc, calls := newFPMService(t, 0)
	p := FPMPoolSettings{PM: "dynamic", MaxChildren: 20, StartServers: 4, MinSpareServers: 2, MaxSpareServers: 6, MaxRequests: 500, ProcessIdleTimeout: 10}
	if _, err := svc.SaveFPMPool(context.Background(), "w1", p); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(*calls, "\n")
	for _, want := range []string{"cp ", "/etc/php/8.3/fpm/pool.d/shop.test.conf", "php-fpm8.3 -t", "systemctl reload php8.3-fpm"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in calls:\n%s", want, joined)
		}
	}
	view, err := svc.GetFPMPool(context.Background(), "w1")
	if err != nil {
		t.Fatal(err)
	}
	if view.FPMPoolSettings != p || view.PHPVersion != "8.3" {
		t.Errorf("stored = %+v", view)
	}
}

func TestSaveFPMPoolRollsBackWhenPHPFPMRejectsIt(t *testing.T) {
	svc, calls := newFPMService(t, 1)
	_, err := svc.SaveFPMPool(context.Background(), "w1", FPMPoolSettings{PM: "static", MaxChildren: 10})
	var de *model.DomainError
	if !errors.As(err, &de) || !strings.Contains(err.Error(), "bad pool") {
		t.Fatalf("err = %v", err)
	}
	copies := 0
	for _, c := range *calls {
		if strings.HasPrefix(c, "cp ") {
			copies++
		}
		if strings.HasPrefix(c, "systemctl reload") {
			t.Errorf("FPM reloaded with a rejected pool: %s", c)
		}
	}
	if copies != 2 {
		t.Errorf("want the new pool and the restored pool copied, got %d copies", copies)
	}
	view, _ := svc.GetFPMPool(context.Background(), "w1")
	if view.FPMPoolSettings != DefaultFPMPoolSettings() {
		t.Errorf("rejected settings were stored: %+v", view.FPMPoolSettings)
	}
}

func TestSaveFPMPoolRejectsStaticSites(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "s1", "static.test", "static", "", "active")
	svc := NewService(db, &executor.MockExecutor{}, nil)
	if _, err := svc.SaveFPMPool(context.Background(), "s1", DefaultFPMPoolSettings()); err == nil {
		t.Fatal("static site accepted a PHP-FPM pool")
	}
}

func TestWriteFPMPoolKeepsStoredSettings(t *testing.T) {
	svc, _ := newFPMService(t, 0)
	p := FPMPoolSettings{PM: "static", MaxChildren: 12}
	if _, err := svc.SaveFPMPool(context.Background(), "w1", p); err != nil {
		t.Fatal(err)
	}
	stored, err := loadFPMPool(context.Background(), svc.db, "w1")
	if err != nil || stored.PM != "static" || stored.MaxChildren != 12 {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	// Changing the PHP version re-renders the pool from the stored row.
	var rendered string
	svc.exec = &executor.MockExecutor{
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "cp" {
				data, _ := os.ReadFile(args[0])
				rendered = string(data)
			}
			return &executor.Result{}, nil
		},
	}
	w, _ := svc.Get(context.Background(), "w1")
	if err := svc.writeFPMPool(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rendered, "pm = static") || !strings.Contains(rendered, "pm.max_children = 12") {
		t.Errorf("rewritten pool lost the stored settings:\n%s", rendered)
	}
}
