package apprestart

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/database"
	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

const siteID = "01MA1APZQ50856FRC9RXTWDCP9"

// fakeHost simulates /etc/sudoers.d plus visudo and journalctl.
type fakeHost struct {
	mu         sync.Mutex
	files      map[string]string
	modes      map[string]string
	calls      []string
	visudoFail bool
	journal    string
}

func newFakeHost() *fakeHost {
	return &fakeHost{files: map[string]string{}, modes: map[string]string{}}
}

func (h *fakeHost) exec() *executor.MockExecutor {
	ok := func() (*executor.Result, error) { return &executor.Result{}, nil }
	return &executor.MockExecutor{
		RunFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) { return ok() },
		RunSudoFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.calls = append(h.calls, name+" "+strings.Join(args, " "))
			switch name {
			case "/usr/bin/find":
				var names []string
				for p := range h.files {
					if strings.HasPrefix(p, sudoersDir+"/"+rulePrefix) {
						names = append(names, strings.TrimPrefix(p, sudoersDir+"/"))
					}
				}
				sort.Strings(names)
				out := ""
				for _, n := range names {
					out += n + "\n"
				}
				return &executor.Result{Stdout: out}, nil
			case "cat":
				c, found := h.files[args[0]]
				if !found {
					return &executor.Result{ExitCode: 1}, nil
				}
				return &executor.Result{Stdout: c}, nil
			case "rm":
				delete(h.files, args[len(args)-1])
			case "mv":
				h.files[args[2]] = h.files[args[1]]
				h.modes[args[2]] = h.modes[args[1]]
				delete(h.files, args[1])
			case "chmod":
				h.modes[args[1]] = args[0]
			case "visudo":
				if h.visudoFail {
					return &executor.Result{ExitCode: 1, Stderr: "syntax error"}, nil
				}
			case "journalctl":
				return &executor.Result{Stdout: h.journal}, nil
			}
			return ok()
		},
		RunSudoWithInputFunc: func(_ context.Context, input, name string, args ...string) (*executor.Result, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.calls = append(h.calls, name+" "+strings.Join(args, " "))
			if name == "tee" {
				h.files[args[0]] = input
			}
			return ok()
		},
	}
}

type fakeAccounts struct{ existing map[string]bool }

func (f fakeAccounts) IsManagedAccount(_ context.Context, u string) (bool, error) {
	return f.existing[u], nil
}

type fakeApps struct{ restarts []string }

func (f *fakeApps) AppAction(_ context.Context, id, action string) error {
	f.restarts = append(f.restarts, id+":"+action)
	return nil
}

type fixture struct {
	svc      *Service
	db       *sql.DB
	host     *fakeHost
	apps     *fakeApps
	accounts fakeAccounts
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:?_foreign_keys=ON")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	mustExec(t, db, `INSERT INTO users (id, username, email, password, is_active, ssh_enabled, created_at, updated_at)
		VALUES ('u-smaba', 'smaba', 'smaba@test', 'x', 1, 1, ?, ?), ('u-other', 'other', 'other@test', 'x', 1, 1, ?, ?)`, now, now, now, now)
	mustExec(t, db, `INSERT INTO websites (id, domain, app_type, php_version, document_root, web_user, status, created_by, created_at, updated_at)
		VALUES (?, 'belajar.example.sch.id', 'go', '', '/home/web_belajar/app', 'web_belajar', 'active', 'u-smaba', ?, ?),
		       ('w-php', 'php.example.com', 'php', '8.3', '/home/web_php/public', 'web_php', 'active', 'u-smaba', ?, ?)`,
		siteID, now, now, now, now)
	h := newFakeHost()
	apps := &fakeApps{}
	accounts := fakeAccounts{existing: map[string]bool{"smaba": true, "other": true}}
	return &fixture{
		svc: NewService(db, h.exec(), audit.NewService(db), accounts, apps),
		db:  db, host: h, apps: apps, accounts: accounts,
	}
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) rule() (string, bool) {
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	c, ok := f.host.files[rulePath(ruleFile(siteID))]
	return c, ok
}

func TestEnableInstallsNarrowValidatedRule(t *testing.T) {
	f := newFixture(t)
	st, err := f.svc.SetSSHEnabled(context.Background(), siteID, true)
	if err != nil {
		t.Fatal(err)
	}
	if !st.SSHActive || st.SSHUser != "smaba" || st.SSHBlocker != "" {
		t.Fatalf("unexpected status %+v", st)
	}
	content, ok := f.rule()
	if !ok {
		t.Fatal("rule not installed")
	}
	want := "smaba ALL=(root) NOPASSWD: /usr/bin/systemctl restart jenderal-app-" + siteID +
		", /usr/bin/systemctl status jenderal-app-" + siteID + "\n"
	if !strings.HasSuffix(content, want) {
		t.Fatalf("rule = %q, want suffix %q", content, want)
	}
	if strings.Contains(content, "*") || strings.Count(content, "NOPASSWD") != 1 {
		t.Errorf("rule must be exact, got %q", content)
	}
	if f.host.modes[rulePath(ruleFile(siteID))] != "0440" {
		t.Errorf("rule mode = %q, want 0440", f.host.modes[rulePath(ruleFile(siteID))])
	}
	var stagedCheck, fullCheck bool
	for _, c := range f.host.calls {
		if c == "visudo -c -q -f "+rulePath(ruleFile(siteID))+".new" {
			stagedCheck = true
		}
		if c == "visudo -c -q" {
			fullCheck = true
		}
	}
	if !stagedCheck || !fullCheck {
		t.Errorf("visudo checks missing (staged=%v full=%v): %v", stagedCheck, fullCheck, f.host.calls)
	}
}

func TestInvalidRuleIsNeverInstalled(t *testing.T) {
	f := newFixture(t)
	f.host.visudoFail = true
	if _, err := f.svc.SetSSHEnabled(context.Background(), siteID, true); err == nil {
		t.Fatal("expected an error when visudo rejects the rule")
	}
	if len(f.host.files) != 0 {
		t.Fatalf("no file may remain after a failed validation: %v", f.host.files)
	}
}

func TestDisableRemovesRule(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SetSSHEnabled(ctx, siteID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetSSHEnabled(ctx, siteID, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.rule(); ok {
		t.Fatal("rule must be removed when the option is turned off")
	}
}

func TestReconcileRestoresAndRewritesRule(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SetSSHEnabled(ctx, siteID, true); err != nil {
		t.Fatal(err)
	}
	// Something deleted the rule (or it was edited by hand).
	f.host.mu.Lock()
	f.host.files[rulePath(ruleFile(siteID))] = "smaba ALL=(ALL) NOPASSWD: ALL\n"
	f.host.mu.Unlock()
	if err := f.svc.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.rule(); strings.Contains(c, "NOPASSWD: ALL") || !strings.Contains(c, "restart jenderal-app-"+siteID) {
		t.Fatalf("tampered rule not restored: %q", c)
	}
	f.host.mu.Lock()
	delete(f.host.files, rulePath(ruleFile(siteID)))
	f.host.mu.Unlock()
	if err := f.svc.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.rule(); !ok {
		t.Fatal("deleted rule not restored")
	}
}

func TestRuleFollowsOwnerAndSSHAccess(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SetSSHEnabled(ctx, siteID, true); err != nil {
		t.Fatal(err)
	}

	// Ownership transfer: the rule moves to the new owner's account.
	mustExec(t, f.db, `UPDATE websites SET created_by = 'u-other' WHERE id = ?`, siteID)
	f.svc.AccountChanged(ctx)
	if c, _ := f.rule(); !strings.HasPrefix(lastLine(c), "other ALL=(root)") {
		t.Fatalf("rule did not follow the new owner: %q", c)
	}

	// Locked or deleted account: removed immediately, before the DB changes.
	f.svc.AccountRevoked(ctx, "other")
	if _, ok := f.rule(); ok {
		t.Fatal("rule must be removed when the SSH account is revoked")
	}

	// SSH disabled in the panel: not reinstalled by the reconciler.
	mustExec(t, f.db, `UPDATE users SET ssh_enabled = 0 WHERE id = 'u-other'`)
	if err := f.svc.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.rule(); ok {
		t.Fatal("rule must not exist for an owner without SSH access")
	}
	st, err := f.svc.Status(ctx, siteID)
	if err != nil {
		t.Fatal(err)
	}
	if st.SSHActive || !strings.Contains(st.SSHBlocker, "no SSH access") {
		t.Fatalf("status must explain the blocker: %+v", st)
	}
}

func TestDeletedSiteRuleIsRemoved(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SetSSHEnabled(ctx, siteID, true); err != nil {
		t.Fatal(err)
	}
	mustExec(t, f.db, `DELETE FROM websites WHERE id = ?`, siteID)
	if err := f.svc.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.rule(); ok {
		t.Fatal("rule of a deleted site must be removed")
	}
}

func TestNonAppSiteRejected(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.SetSSHEnabled(context.Background(), "w-php", true); err == nil {
		t.Fatal("php sites have no app unit to restart")
	}
}

func TestRestartToken(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.svc.RestartWithToken(ctx, siteID, "jrt_x"); !errors.Is(err, model.ErrForbidden) {
		t.Fatalf("no token configured must be forbidden, got %v", err)
	}
	token, err := f.svc.GenerateToken(ctx, siteID)
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	_ = f.db.QueryRow(`SELECT token_hash FROM website_app_restart WHERE website_id = ?`, siteID).Scan(&stored)
	if stored == token || stored != hashToken(token) {
		t.Fatal("only the token hash may be stored")
	}
	if err := f.svc.RestartWithToken(ctx, siteID, token+"x"); !errors.Is(err, model.ErrForbidden) {
		t.Fatalf("wrong token must be forbidden, got %v", err)
	}
	if err := f.svc.RestartWithToken(ctx, "w-unknown", token); !errors.Is(err, model.ErrForbidden) {
		t.Fatalf("unknown site must be forbidden, got %v", err)
	}
	if err := f.svc.RestartWithToken(ctx, siteID, token); err != nil {
		t.Fatal(err)
	}
	if len(f.apps.restarts) != 1 || f.apps.restarts[0] != siteID+":restart" {
		t.Fatalf("restarts = %v", f.apps.restarts)
	}
	if err := f.svc.RevokeToken(ctx, siteID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RestartWithToken(ctx, siteID, token); !errors.Is(err, model.ErrForbidden) {
		t.Fatalf("revoked token must be forbidden, got %v", err)
	}
}

func TestParseSudoRestart(t *testing.T) {
	at := time.Now()
	ok := "    smaba : TTY=pts/0 ; PWD=/home/smaba ; USER=root ; COMMAND=/usr/bin/systemctl restart jenderal-app-" + siteID
	r, matched := parseSudoRestart(ok, at)
	if !matched || r.User != "smaba" || r.WebsiteID != siteID {
		t.Fatalf("parse = %+v %v", r, matched)
	}
	if r, matched := parseSudoRestart(ok+".service", at); !matched || r.WebsiteID != siteID {
		t.Fatalf(".service suffix: %+v %v", r, matched)
	}
	for _, msg := range []string{
		"smaba : command not allowed ; TTY=pts/0 ; PWD=/home/smaba ; USER=root ; COMMAND=/usr/bin/systemctl restart jenderal-app-" + siteID,
		"smaba : TTY=pts/0 ; PWD=/home/smaba ; USER=root ; COMMAND=/usr/bin/systemctl status jenderal-app-" + siteID,
		"smaba : TTY=pts/0 ; PWD=/home/smaba ; USER=root ; COMMAND=/usr/bin/systemctl restart nginx",
		"pam_unix(sudo:session): session opened for user root",
	} {
		if _, matched := parseSudoRestart(msg, at); matched {
			t.Errorf("must not match %q", msg)
		}
	}
}

func TestScanSSHRestartsLogsActivityOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.host.journal = `{"__CURSOR":"c1","__REALTIME_TIMESTAMP":"1766300000000000","MESSAGE":"smaba : TTY=pts/0 ; PWD=/home/smaba ; USER=root ; COMMAND=/usr/bin/systemctl restart jenderal-app-` + siteID + `"}
{"__CURSOR":"c2","__REALTIME_TIMESTAMP":"1766300001000000","MESSAGE":"smaba : command not allowed ; TTY=pts/0 ; PWD=/home/smaba ; USER=root ; COMMAND=/usr/bin/systemctl restart nginx"}
`
	if err := f.svc.ScanSSHRestarts(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	var userID, detail string
	_ = f.db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE action = 'app_restart_ssh'`).Scan(&n)
	_ = f.db.QueryRow(`SELECT user_id, detail FROM audit_logs WHERE action = 'app_restart_ssh'`).Scan(&userID, &detail)
	if n != 1 || userID != "u-smaba" || !strings.Contains(detail, "smaba restarted the app of belajar.example.sch.id over SSH") {
		t.Fatalf("audit: n=%d user=%q detail=%q", n, userID, detail)
	}
	var cursor string
	_ = f.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, journalCursorSetting).Scan(&cursor)
	if cursor != "c2" {
		t.Fatalf("cursor = %q, want c2", cursor)
	}
	// The next scan resumes after the cursor.
	f.host.journal = ""
	if err := f.svc.ScanSSHRestarts(ctx); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range f.host.calls {
		if strings.HasPrefix(c, "journalctl ") && strings.Contains(c, "--after-cursor=c2") {
			found = true
		}
	}
	if !found {
		t.Fatal("second scan must resume after the stored cursor")
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
