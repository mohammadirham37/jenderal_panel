// Package apprestart lets a website's app service be restarted outside the
// panel UI without root access:
//
//   - a narrow sudoers rule (one file per site in /etc/sudoers.d) that allows
//     the site owner's SSH account exactly `systemctl restart <unit>` and
//     `systemctl status <unit>` for the site's own jenderal-app unit;
//   - a per-site restart token for the public restart hook endpoint, so
//     deploy scripts can restart the app over HTTPS.
//
// The rules are derived from the database and reconciled (installed,
// rewritten, removed) at startup, periodically and on every relevant change,
// so deploys, app restarts and "Repair access" never lose them, and a
// changed owner, revoked SSH access or deleted site removes them. Restarts
// made over SSH are read back from the sudo journal into the activity log.
package apprestart

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

const (
	sudoersDir = "/etc/sudoers.d"
	// rulePrefix names the managed rule files. sudo skips files in
	// sudoers.d whose name contains a dot, so staging files end in ".new".
	rulePrefix = "jenderal-app-restart-"
	systemctl  = "/usr/bin/systemctl"
	unitPrefix = "jenderal-app-"

	tokenPrefix = "jrt_"

	journalCursorSetting = "app_restart.journal_cursor"
)

// appTypes are the website types that run a jenderal-app systemd unit.
var appTypes = map[string]bool{"node": true, "go": true, "python": true, "deno": true, "bun": true}

// websiteIDRegex keeps the id safe inside a sudoers rule, a file name and a
// systemd unit name (ULIDs in practice).
var websiteIDRegex = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-]{0,63}$`)

// usernameRegex mirrors sshaccount's panel username rule; anything else is
// never written into sudoers.
var usernameRegex = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// AccountChecker reports whether a username is a panel-managed SSH account
// that exists on the system (and is not a protected system account).
type AccountChecker interface {
	IsManagedAccount(ctx context.Context, username string) (bool, error)
}

// AppRestarter restarts a website's app unit.
type AppRestarter interface {
	AppAction(ctx context.Context, websiteID, action string) error
}

// Service manages app restart access.
type Service struct {
	db       *sql.DB
	exec     executor.CommandExecutor
	audit    *audit.Service
	accounts AccountChecker
	apps     AppRestarter

	// mu serializes reconciles and journal scans.
	mu sync.Mutex
}

// NewService creates the app restart access service.
func NewService(db *sql.DB, exec executor.CommandExecutor, auditSvc *audit.Service, accounts AccountChecker, apps AppRestarter) *Service {
	return &Service{db: db, exec: exec, audit: auditSvc, accounts: accounts, apps: apps}
}

// UnitName is the systemd unit of a website's app service.
func UnitName(websiteID string) string { return unitPrefix + websiteID }

func ruleFile(websiteID string) string { return rulePrefix + websiteID }

func rulePath(name string) string { return sudoersDir + "/" + name }

// AllowedCommands lists the exact commands the sudoers rule allows.
func AllowedCommands(websiteID string) []string {
	unit := UnitName(websiteID)
	return []string{
		systemctl + " restart " + unit,
		systemctl + " status " + unit,
	}
}

// renderRule renders the sudoers file. No wildcards, no other commands:
// sudo matches the arguments exactly. `systemctl status` pages output
// through less in secure mode under sudo (systemd >= 247), so the pager
// cannot spawn a shell.
func renderRule(username, websiteID string) string {
	return "# Managed by Jenderal Panel - do not edit; regenerated from the panel database.\n" +
		"# Lets the SSH account of website " + websiteID + " restart and inspect its own app service only.\n" +
		username + " ALL=(root) NOPASSWD: " + strings.Join(AllowedCommands(websiteID), ", ") + "\n"
}

// site is one website's restart-access configuration.
type site struct {
	ID             string
	AppType        string
	OwnerID        string
	OwnerName      string
	OwnerSSH       bool
	SSHEnabled     bool
	TokenHash      string
	TokenCreatedAt string
}

const siteQuery = `SELECT w.id, COALESCE(w.app_type, ''), COALESCE(w.created_by, ''),
       COALESCE(u.username, ''), COALESCE(u.ssh_enabled, 0),
       COALESCE(r.ssh_enabled, 0), COALESCE(r.token_hash, ''), COALESCE(r.token_created_at, '')
  FROM websites w
  LEFT JOIN users u ON u.id = w.created_by
  LEFT JOIN website_app_restart r ON r.website_id = w.id`

func scanSite(row interface{ Scan(...any) error }) (site, error) {
	var st site
	var ownerSSH, sshEnabled int
	err := row.Scan(&st.ID, &st.AppType, &st.OwnerID, &st.OwnerName, &ownerSSH, &sshEnabled, &st.TokenHash, &st.TokenCreatedAt)
	st.OwnerSSH = ownerSSH == 1
	st.SSHEnabled = sshEnabled == 1
	return st, err
}

func (s *Service) loadSite(ctx context.Context, websiteID string) (site, error) {
	st, err := scanSite(s.db.QueryRowContext(ctx, siteQuery+` WHERE w.id = ?`, websiteID))
	if errors.Is(err, sql.ErrNoRows) {
		return site{}, model.ErrNotFound
	}
	if err != nil {
		return site{}, fmt.Errorf("load website: %w", err)
	}
	return st, nil
}

func (s *Service) loadAppSite(ctx context.Context, websiteID string) (site, error) {
	st, err := s.loadSite(ctx, websiteID)
	if err != nil {
		return site{}, err
	}
	if !appTypes[st.AppType] {
		return site{}, model.NewValidationError("restart access is only available for app websites (node, go, python, deno, bun)")
	}
	if !websiteIDRegex.MatchString(st.ID) {
		return site{}, model.NewValidationError("unsupported website id")
	}
	return st, nil
}

// sshBlocker explains why an enabled SSH rule cannot be installed for the
// site, or returns "" when it can.
func (s *Service) sshBlocker(ctx context.Context, st site) (string, error) {
	switch {
	case !appTypes[st.AppType] || !websiteIDRegex.MatchString(st.ID):
		return "not an app website", nil
	case st.OwnerID == "" || st.OwnerName == "":
		return "the website has no owning panel user", nil
	case !st.OwnerSSH:
		return "the owner " + st.OwnerName + " has no SSH access; enable SSH for that user first", nil
	case !usernameRegex.MatchString(st.OwnerName) || strings.HasPrefix(st.OwnerName, "web_"):
		return "the owner's username cannot be used as an SSH account", nil
	}
	ok, err := s.accounts.IsManagedAccount(ctx, st.OwnerName)
	if err != nil {
		return "", err
	}
	if !ok {
		return "the SSH account " + st.OwnerName + " does not exist on this server (or is a protected system account)", nil
	}
	return "", nil
}

// Status is the API view of a website's restart access.
type Status struct {
	Unit           string   `json:"unit"`
	SSHEnabled     bool     `json:"ssh_enabled"`
	SSHUser        string   `json:"ssh_user"`
	SSHActive      bool     `json:"ssh_active"`
	SSHBlocker     string   `json:"ssh_blocker,omitempty"`
	Commands       []string `json:"commands"`
	TokenSet       bool     `json:"token_set"`
	TokenCreatedAt string   `json:"token_created_at,omitempty"`
	HookPath       string   `json:"hook_path"`
}

// HookPath is the public restart hook endpoint of a website.
func HookPath(websiteID string) string {
	return "/api/v1/websites/" + websiteID + "/app/restart-hook"
}

// Status reports the website's restart access configuration and whether
// the sudoers rule is installed right now.
func (s *Service) Status(ctx context.Context, websiteID string) (Status, error) {
	st, err := s.loadAppSite(ctx, websiteID)
	if err != nil {
		return Status{}, err
	}
	out := Status{
		Unit:           UnitName(st.ID),
		SSHEnabled:     st.SSHEnabled,
		SSHUser:        st.OwnerName,
		Commands:       AllowedCommands(st.ID),
		TokenSet:       st.TokenHash != "",
		TokenCreatedAt: st.TokenCreatedAt,
		HookPath:       HookPath(st.ID),
	}
	if st.SSHEnabled {
		blocker, err := s.sshBlocker(ctx, st)
		if err != nil {
			return Status{}, err
		}
		out.SSHBlocker = blocker
		if blocker == "" {
			want := renderRule(st.OwnerName, st.ID)
			current, ok := s.readRule(ctx, ruleFile(st.ID))
			out.SSHActive = ok && current == want
		}
	}
	return out, nil
}

func (s *Service) upsert(ctx context.Context, websiteID, column string, value any) error {
	now := time.Now().UTC().Format(time.RFC3339)
	// column is one of a fixed set chosen by the callers below.
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO website_app_restart (website_id, `+column+`, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(website_id) DO UPDATE SET `+column+` = excluded.`+column+`, updated_at = excluded.updated_at`,
		websiteID, value, now)
	if err != nil {
		return fmt.Errorf("save restart access: %w", err)
	}
	return nil
}

// SetSSHEnabled turns the owner's SSH restart permission on or off and
// applies it immediately. Enabling is saved even when the rule cannot be
// installed yet (e.g. the owner has no SSH access); Status reports why, and
// the reconciler installs it once the blocker is gone.
func (s *Service) SetSSHEnabled(ctx context.Context, websiteID string, enabled bool) (Status, error) {
	if _, err := s.loadAppSite(ctx, websiteID); err != nil {
		return Status{}, err
	}
	value := 0
	if enabled {
		value = 1
	}
	if err := s.upsert(ctx, websiteID, "ssh_enabled", value); err != nil {
		return Status{}, err
	}
	if err := s.Reconcile(ctx); err != nil {
		return Status{}, err
	}
	return s.Status(ctx, websiteID)
}

// ─── Sudoers reconcile ────────────────────────────────────────────

// desiredRules maps rule file names to their content from the database.
// Accounts in exclude never get a rule (used right after an account is
// locked or deleted, before its database row changes).
func (s *Service) desiredRules(ctx context.Context, exclude map[string]bool) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, siteQuery+` WHERE r.ssh_enabled = 1`)
	if err != nil {
		return nil, fmt.Errorf("list restart access: %w", err)
	}
	var sites []site
	for rows.Next() {
		st, err := scanSite(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan restart access: %w", err)
		}
		sites = append(sites, st)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	desired := map[string]string{}
	for _, st := range sites {
		if exclude[st.OwnerName] {
			continue
		}
		blocker, err := s.sshBlocker(ctx, st)
		if err != nil {
			return nil, err
		}
		if blocker != "" {
			continue
		}
		desired[ruleFile(st.ID)] = renderRule(st.OwnerName, st.ID)
	}
	return desired, nil
}

// installedRules lists the managed files currently in sudoers.d (staging
// leftovers included, so they get cleaned up).
func (s *Service) installedRules(ctx context.Context) ([]string, error) {
	result, err := s.exec.RunSudo(ctx, "/usr/bin/find", sudoersDir, "-maxdepth", "1", "-type", "f", "-name", rulePrefix+"*", "-printf", "%f\\n")
	if err != nil {
		return nil, fmt.Errorf("list sudoers rules: %w", err)
	}
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("list sudoers rules: %s", strings.TrimSpace(result.Stderr))
	}
	var names []string
	for line := range strings.SplitSeq(result.Stdout, "\n") {
		if name := strings.TrimSpace(line); strings.HasPrefix(name, rulePrefix) && !strings.Contains(name, "/") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (s *Service) readRule(ctx context.Context, name string) (string, bool) {
	result, err := s.exec.RunSudo(ctx, "cat", rulePath(name))
	if err != nil || result == nil || result.ExitCode != 0 {
		return "", false
	}
	return result.Stdout, true
}

// Reconcile converges /etc/sudoers.d with the database.
func (s *Service) Reconcile(ctx context.Context) error {
	return s.reconcile(ctx, nil)
}

// AccountRevoked removes every rule of a panel account right away: it is
// called when the account is locked or deleted, possibly before the
// database reflects it.
func (s *Service) AccountRevoked(ctx context.Context, username string) {
	if err := s.reconcile(ctx, map[string]bool{username: true}); err != nil {
		log.Printf("app restart access: revoke %s: %v", username, err)
	}
}

// AccountChanged re-applies the rules after SSH access or site ownership
// changed.
func (s *Service) AccountChanged(ctx context.Context) {
	if err := s.Reconcile(ctx); err != nil {
		log.Printf("app restart access: reconcile: %v", err)
	}
}

func (s *Service) reconcile(ctx context.Context, exclude map[string]bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	desired, err := s.desiredRules(ctx, exclude)
	if err != nil {
		return err
	}
	installed, err := s.installedRules(ctx)
	if err != nil {
		return err
	}

	var failures []error
	for _, name := range installed {
		if _, keep := desired[name]; keep {
			continue
		}
		if err := s.runOK(ctx, "rm", "-f", rulePath(name)); err != nil {
			failures = append(failures, err)
			continue
		}
		if !strings.Contains(name, ".") {
			websiteID := strings.TrimPrefix(name, rulePrefix)
			_ = s.audit.Log(ctx, audit.LogEntry{Action: "app_restart_ssh_revoke", Module: "website", Target: websiteID,
				Detail: "removed the SSH app restart sudoers rule " + name})
		}
	}

	names := make([]string, 0, len(desired))
	for name := range desired {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		content := desired[name]
		if current, ok := s.readRule(ctx, name); ok && current == content {
			continue
		}
		if err := s.installRule(ctx, name, content); err != nil {
			failures = append(failures, err)
			continue
		}
		websiteID := strings.TrimPrefix(name, rulePrefix)
		_ = s.audit.Log(ctx, audit.LogEntry{Action: "app_restart_ssh_grant", Module: "website", Target: websiteID,
			Detail: "installed the SSH app restart sudoers rule " + name})
	}
	return errors.Join(failures...)
}

// installRule stages the rule, validates it with visudo, then moves it into
// place and validates the whole sudoers configuration; any failure removes
// the file again so sudo keeps working.
func (s *Service) installRule(ctx context.Context, name, content string) error {
	final := rulePath(name)
	staging := final + ".new"
	cleanup := func() { _, _ = s.exec.RunSudo(ctx, "rm", "-f", staging) }

	result, err := s.exec.RunSudoWithInput(ctx, content, "tee", staging)
	if err != nil {
		return fmt.Errorf("write %s: %w", staging, err)
	}
	if result.ExitCode != 0 {
		cleanup()
		return fmt.Errorf("write %s: %s", staging, strings.TrimSpace(result.Stderr))
	}
	for _, args := range [][]string{
		{"chown", "root:root", staging},
		{"chmod", "0440", staging},
		{"visudo", "-c", "-q", "-f", staging},
	} {
		if err := s.runOK(ctx, args[0], args[1:]...); err != nil {
			cleanup()
			return fmt.Errorf("validate %s: %w", name, err)
		}
	}
	if err := s.runOK(ctx, "mv", "-f", staging, final); err != nil {
		cleanup()
		return fmt.Errorf("install %s: %w", name, err)
	}
	if err := s.runOK(ctx, "visudo", "-c", "-q"); err != nil {
		_, _ = s.exec.RunSudo(ctx, "rm", "-f", final)
		return fmt.Errorf("sudoers check failed after installing %s (removed): %w", name, err)
	}
	return nil
}

func (s *Service) runOK(ctx context.Context, name string, args ...string) error {
	result, err := s.exec.RunSudo(ctx, name, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if result.ExitCode != 0 {
		msg := strings.TrimSpace(result.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(result.Stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("exit status %d", result.ExitCode)
		}
		return fmt.Errorf("%s: %s", name, msg)
	}
	return nil
}

// ─── Restart token ────────────────────────────────────────────────

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// GenerateToken creates (or replaces) the website's restart token and
// returns it once; only its hash is stored.
func (s *Service) GenerateToken(ctx context.Context, websiteID string) (string, error) {
	if _, err := s.loadAppSite(ctx, websiteID); err != nil {
		return "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	token := tokenPrefix + hex.EncodeToString(raw)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO website_app_restart (website_id, token_hash, token_created_at, updated_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(website_id) DO UPDATE SET token_hash = excluded.token_hash,
		   token_created_at = excluded.token_created_at, updated_at = excluded.updated_at`,
		websiteID, hashToken(token), now, now)
	if err != nil {
		return "", fmt.Errorf("save token: %w", err)
	}
	return token, nil
}

// RevokeToken disables the restart hook for the website.
func (s *Service) RevokeToken(ctx context.Context, websiteID string) error {
	if _, err := s.loadAppSite(ctx, websiteID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE website_app_restart SET token_hash = '', token_created_at = '', updated_at = ? WHERE website_id = ?`,
		time.Now().UTC().Format(time.RFC3339), websiteID)
	if err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	return nil
}

// RestartWithToken restarts the website's app when token matches its
// restart token. Unknown sites, sites without a token and wrong tokens all
// answer forbidden so the endpoint reveals nothing.
func (s *Service) RestartWithToken(ctx context.Context, websiteID, token string) error {
	if token == "" || !websiteIDRegex.MatchString(websiteID) {
		return model.ErrForbidden
	}
	st, err := s.loadSite(ctx, websiteID)
	if errors.Is(err, model.ErrNotFound) {
		return model.ErrForbidden
	}
	if err != nil {
		return err
	}
	if st.TokenHash == "" || !appTypes[st.AppType] ||
		subtle.ConstantTimeCompare([]byte(hashToken(token)), []byte(st.TokenHash)) != 1 {
		return model.ErrForbidden
	}
	return s.apps.AppAction(ctx, websiteID, "restart")
}

// ─── SSH restart activity ─────────────────────────────────────────

// sudoRestartRegex matches the sudo journal line of an allowed restart:
// "smaba : TTY=pts/0 ; PWD=/home/smaba ; USER=root ; COMMAND=/usr/bin/systemctl restart jenderal-app-ID".
var sudoRestartRegex = regexp.MustCompile(`^\s*([a-z_][a-z0-9_-]*) : (.*;\s*)?COMMAND=(?:/usr)?/bin/systemctl restart ` +
	regexp.QuoteMeta(unitPrefix) + `([0-9A-Za-z][0-9A-Za-z-]*?)(?:\.service)?\s*$`)

type sudoRestart struct {
	User      string
	WebsiteID string
	At        time.Time
}

// parseSudoRestart extracts a successful SSH restart from a sudo journal
// message; denied attempts are not restarts.
func parseSudoRestart(message string, at time.Time) (sudoRestart, bool) {
	m := sudoRestartRegex.FindStringSubmatch(message)
	if m == nil {
		return sudoRestart{}, false
	}
	lower := strings.ToLower(m[2])
	for _, denied := range []string{"command not allowed", "incorrect password", "password is required", "not in sudoers", "authentication failure"} {
		if strings.Contains(lower, denied) {
			return sudoRestart{}, false
		}
	}
	return sudoRestart{User: m[1], WebsiteID: m[3], At: at}, true
}

type journalEntry struct {
	Cursor   string `json:"__CURSOR"`
	Realtime string `json:"__REALTIME_TIMESTAMP"`
	Message  any    `json:"MESSAGE"`
}

// ScanSSHRestarts reads new sudo journal entries and records every app
// restart made over SSH in the activity log (who, which site, when).
func (s *Service) ScanSSHRestarts(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var cursor string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, journalCursorSetting).Scan(&cursor)
	args := []string{"-t", "sudo", "-o", "json", "--no-pager", "-q"}
	if cursor != "" {
		args = append(args, "--after-cursor="+cursor)
	} else {
		args = append(args, "--since=-15min")
	}
	result, err := s.exec.RunSudo(ctx, "journalctl", args...)
	if err != nil {
		return fmt.Errorf("read sudo journal: %w", err)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("read sudo journal: %s", strings.TrimSpace(result.Stderr))
	}

	last := ""
	for line := range strings.SplitSeq(result.Stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var e journalEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue
		}
		if e.Cursor != "" {
			last = e.Cursor
		}
		message, ok := e.Message.(string)
		if !ok {
			continue
		}
		at := time.Now().UTC()
		var usec int64
		if _, err := fmt.Sscanf(e.Realtime, "%d", &usec); err == nil && usec > 0 {
			at = time.UnixMicro(usec).UTC()
		}
		restart, ok := parseSudoRestart(message, at)
		if !ok {
			continue
		}
		s.logSSHRestart(ctx, restart)
	}
	if last != "" && last != cursor {
		_, err := s.db.ExecContext(ctx,
			`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			journalCursorSetting, last, time.Now().UTC().Format(time.RFC3339))
		if err != nil {
			return fmt.Errorf("save journal cursor: %w", err)
		}
	}
	return nil
}

func (s *Service) logSSHRestart(ctx context.Context, r sudoRestart) {
	var userID, domain string
	_ = s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, r.User).Scan(&userID)
	_ = s.db.QueryRowContext(ctx, `SELECT domain FROM websites WHERE id = ?`, r.WebsiteID).Scan(&domain)
	target := r.WebsiteID
	detail := r.User + " restarted " + UnitName(r.WebsiteID) + " over SSH (sudo) at " + r.At.Format(time.RFC3339)
	if domain != "" {
		detail = r.User + " restarted the app of " + domain + " over SSH (sudo) at " + r.At.Format(time.RFC3339)
	}
	_ = s.audit.Log(ctx, audit.LogEntry{UserID: userID, Action: "app_restart_ssh", Module: "website", Target: target, Detail: detail, IP: "ssh"})
}

// Start reconciles the sudoers rules now and every five minutes, and reads
// SSH restarts from the journal every minute.
func (s *Service) Start(ctx context.Context) {
	go func() {
		if err := s.Reconcile(ctx); err != nil {
			log.Printf("app restart access: reconcile: %v", err)
		}
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		tick := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				tick++
				if err := s.ScanSSHRestarts(ctx); err != nil {
					log.Printf("app restart access: journal scan: %v", err)
				}
				if tick%5 == 0 {
					if err := s.Reconcile(ctx); err != nil {
						log.Printf("app restart access: reconcile: %v", err)
					}
				}
			}
		}
	}()
}
