package sshaccount

import (
	"context"
	"database/sql"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/database"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

func TestValidateUsername(t *testing.T) {
	cases := map[string]bool{
		"budi":        true,
		"a":           true,
		"user_1":      true,
		"a-b_c":       true,
		"_lead":       true,
		"":            false,
		"1abc":        false,
		"-abc":        false,
		"UpperCase":   false,
		"web_example": false,
		"has space":   false,
		"sixtyfourcharssixtyfourcharssixtyfourcharssixtyfourcharsoverflow": false,
	}
	for name, want := range cases {
		if got := ValidateUsername(name); got != want {
			t.Errorf("ValidateUsername(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestAuthorizedKeysContent(t *testing.T) {
	keys := []model.SSHKey{
		{PublicKey: "ssh-ed25519 AAAAC3Nza budi@laptop"},
		{PublicKey: "  ssh-rsa AAAAB3Nza budi@desktop  "},
	}
	content := authorizedKeysContent(keys)
	lines := strings.Split(content, "\n")
	if len(lines) != 3 || lines[2] != "" {
		t.Fatalf("content = %q, want two keys with trailing newline", content)
	}
	if lines[0] != "ssh-ed25519 AAAAC3Nza budi@laptop" {
		t.Errorf("first line = %q, want trimmed key", lines[0])
	}
	if lines[1] != "ssh-rsa AAAAB3Nza budi@desktop" {
		t.Errorf("second line = %q, want trimmed key", lines[1])
	}
	if authorizedKeysContent(nil) != "" {
		t.Error("empty key list should render empty file")
	}
}

func TestFingerprintKeyRejectsMalformedInput(t *testing.T) {
	called := false
	svc := &Service{exec: &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		called = true
		return &executor.Result{ExitCode: 0, Stdout: "256 SHA256:abc comment (ED25519)"}, nil
	}}}

	for _, key := range []string{
		"",
		"not a key",
		"ssh-rsa",
		"command=\"rm -rf /\" ssh-rsa AAAAB3Nza",
		"no-pty ssh-ed25519 AAAAC3Nza",
		"ssh-ed25519 AAAAB2not/base64!! key",
		"ssh-ed25519 AAAAC3Nza extra1 extra2",
	} {
		if _, err := svc.fingerprintKey(context.Background(), key); err == nil {
			t.Errorf("fingerprintKey(%q) expected rejection", key)
		}
	}
	if called {
		t.Error("ssh-keygen should not run for structurally invalid keys")
	}
}

func TestFingerprintKeyUsesServerSideMetadata(t *testing.T) {
	svc := &Service{exec: &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		if name != "ssh-keygen" {
			t.Fatalf("expected ssh-keygen, got %s", name)
		}
		return &executor.Result{ExitCode: 0, Stdout: "3072 SHA256:ABCDEFG comment (RSA)\n"}, nil
	}}}

	key, err := svc.fingerprintKey(context.Background(), "ssh-rsa AAAAB3NzaC1 budi@host")
	if err != nil {
		t.Fatalf("fingerprintKey: %v", err)
	}
	if key.Fingerprint != "SHA256:ABCDEFG" {
		t.Errorf("fingerprint = %q", key.Fingerprint)
	}
	if key.Algo != "RSA" || key.Bits != 3072 {
		t.Errorf("algo/bits = %s/%d", key.Algo, key.Bits)
	}
}

func TestFingerprintKeyRejectsShortRSA(t *testing.T) {
	svc := &Service{exec: &executor.MockExecutor{RunFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		return &executor.Result{ExitCode: 0, Stdout: "1024 SHA256:SHORT k (RSA)"}, nil
	}}}
	if _, err := svc.fingerprintKey(context.Background(), "ssh-rsa AAAAB3NzaC1 short"); err == nil {
		t.Error("expected rejection of RSA keys below 2048 bits")
	}
}

func TestSanitizeKeyName(t *testing.T) {
	if got := sanitizeKeyName("  laptop \x07 key "); got != "laptop  key" {
		t.Errorf("sanitizeKeyName = %q", got)
	}
	long := strings.Repeat("x", 150)
	if got := sanitizeKeyName(long); len(got) != 100 {
		t.Errorf("sanitizeKeyName length = %d, want 100", len(got))
	}
}

// fakeSSHExecutor dispatches system commands with stateful behaviour: the
// Linux account exists only after a successful useradd.
type fakeSSHExecutor struct {
	exists        bool
	useraddN      int
	usermodN      int
	missingOK     bool
	chpasswdN     int
	chpasswdInput string
	aclInstalled  bool
	setfaclPre    bool
	canEnter      bool
	chmodN        int
	calls         [][]string
	teeWrites     []string
	// passwd/groups override what getent and id -nG report for the account.
	passwd string
	groups string
}

func (f *fakeSSHExecutor) Run(ctx context.Context, name string, args ...string) (*executor.Result, error) {
	return f.RunSudo(ctx, name, args...)
}

func (f *fakeSSHExecutor) RunSudo(ctx context.Context, name string, args ...string) (*executor.Result, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	switch name {
	case "getent":
		if f.passwd != "" {
			return &executor.Result{ExitCode: 0, Stdout: f.passwd + "\n"}, nil
		}
		if f.exists && len(args) == 2 {
			return &executor.Result{ExitCode: 0, Stdout: args[1] + ":x:1001:1001::/home/" + args[1] + ":/bin/bash\n"}, nil
		}
		return &executor.Result{ExitCode: 2}, nil
	case "id":
		if len(args) > 0 && args[0] == "-nG" {
			if f.groups != "" {
				return &executor.Result{ExitCode: 0, Stdout: f.groups + "\n"}, nil
			}
			return &executor.Result{ExitCode: 0, Stdout: args[len(args)-1] + "\n"}, nil
		}
		if f.exists || f.passwd != "" {
			return &executor.Result{ExitCode: 0}, nil
		}
		return &executor.Result{ExitCode: 1}, nil
	case "useradd":
		f.useraddN++
		f.exists = true
		return &executor.Result{ExitCode: 0}, nil
	case "usermod":
		f.usermodN++
		return &executor.Result{ExitCode: 0}, nil
	case "apt-get":
		for _, arg := range args {
			if arg == "acl" {
				f.aclInstalled = true
			}
		}
		return &executor.Result{ExitCode: 0}, nil
	case "setfacl", "getfacl":
		if f.aclInstalled || f.setfaclPre {
			return &executor.Result{ExitCode: 0}, nil
		}
		return &executor.Result{ExitCode: 1, Stderr: name + ": command not found"}, nil
	case "chmod":
		f.chmodN++
		return &executor.Result{ExitCode: 0}, nil
	case "-u":
		// sudo -u <account> -- /bin/sh -c 'cd -- "$1"' sh <dir>: the
		// traversal check for that account.
		for _, arg := range args {
			if arg == `cd -- "$1"` {
				if f.canEnter {
					return &executor.Result{ExitCode: 0}, nil
				}
				return &executor.Result{ExitCode: 1}, nil
			}
		}
		return &executor.Result{ExitCode: 0}, nil
	case "test", "/usr/bin/test":
		if f.canEnter {
			return &executor.Result{ExitCode: 0}, nil
		}
		return &executor.Result{ExitCode: 1}, nil
	case "cat", "mkdir", "tee", "chown", "rm", "touch":
		return &executor.Result{ExitCode: 0}, nil
	default:
		return &executor.Result{ExitCode: 0}, nil
	}
}

func (f *fakeSSHExecutor) RunSudoWithInput(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
	switch name {
	case "chpasswd":
		f.chpasswdN++
		f.chpasswdInput = input
	case "tee":
		f.teeWrites = append(f.teeWrites, input+" -> "+args[len(args)-1])
	case "-u":
		// Writes performed as the site account: sudo -u <user> -- tee <path>
		if len(args) > 2 && args[2] == "tee" {
			f.teeWrites = append(f.teeWrites, input+" -> "+args[len(args)-1])
		}
	}
	return f.RunSudo(ctx, name, args...)
}

func (f *fakeSSHExecutor) RunSudoStream(ctx context.Context, w io.Writer, name string, args ...string) (int, error) {
	return 0, nil
}

func (f *fakeSSHExecutor) RunSudoStreamSplit(context.Context, io.Writer, io.Writer, string, ...string) (int, error) {
	return 0, nil
}

func (f *fakeSSHExecutor) RunSudoWithInputStream(ctx context.Context, stdin io.Reader, stderrW io.Writer, name string, args ...string) (int, error) {
	return 0, nil
}

func setupSSHTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:?_foreign_keys=ON")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = db.Exec(
		`INSERT INTO users (id, username, email, password, is_active, ssh_enabled, created_at, updated_at)
		 VALUES ('u-admin', 'admin', 'admin@test', 'x', 1, 1, ?, ?)`,
		now, now,
	)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return db
}

func TestSetPasswordMirrorsPanelPasswordOntoAccount(t *testing.T) {
	db := setupSSHTestDB(t)
	fake := &fakeSSHExecutor{}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))

	if err := svc.Provision(context.Background(), "u-admin"); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if err := svc.SetPassword(context.Background(), "u-admin", "s3cret pa:ss"); err != nil {
		t.Fatalf("SetPassword: %v", err)
	}
	if fake.chpasswdN != 1 {
		t.Fatalf("chpasswd ran %d times, want 1", fake.chpasswdN)
	}
	if fake.chpasswdInput != "admin:s3cret pa:ss\n" {
		t.Errorf("chpasswd input = %q, want %q", fake.chpasswdInput, "admin:s3cret pa:ss\n")
	}
}

func TestSetPasswordSkipsWithoutAccountOrSSH(t *testing.T) {
	db := setupSSHTestDB(t)
	if _, err := db.Exec(`UPDATE users SET ssh_enabled = 0 WHERE id = 'u-admin'`); err != nil {
		t.Fatalf("disable ssh: %v", err)
	}
	fake := &fakeSSHExecutor{}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))

	if err := svc.SetPassword(context.Background(), "u-admin", "secret"); err != nil {
		t.Fatalf("SetPassword with ssh disabled: %v", err)
	}
	if fake.chpasswdN != 0 {
		t.Errorf("chpasswd must not run with ssh disabled, ran %d times", fake.chpasswdN)
	}

	if _, err := db.Exec(`UPDATE users SET ssh_enabled = 1 WHERE id = 'u-admin'`); err != nil {
		t.Fatalf("enable ssh: %v", err)
	}
	if err := svc.SetPassword(context.Background(), "u-admin", "secret"); err != nil {
		t.Fatalf("SetPassword with missing account: %v", err)
	}
	if fake.chpasswdN != 0 {
		t.Errorf("chpasswd must not run without a system account, ran %d times", fake.chpasswdN)
	}

	if err := svc.SetPassword(context.Background(), "u-admin", ""); err == nil {
		t.Error("expected rejection of empty password")
	}
	if err := svc.SetPassword(context.Background(), "u-admin", "line\nbreak"); err == nil {
		t.Error("expected rejection of password with line break")
	}
}

func TestLockToleratesMissingSystemAccount(t *testing.T) {
	db := setupSSHTestDB(t)
	fake := &fakeSSHExecutor{}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))

	if err := svc.Lock(context.Background(), "u-admin"); err != nil {
		t.Fatalf("Lock with missing system account must succeed: %v", err)
	}
	if fake.usermodN != 0 {
		t.Errorf("usermod must not run without a system account, ran %d times", fake.usermodN)
	}
}

func TestResumeProvisionsMissingSystemAccount(t *testing.T) {
	db := setupSSHTestDB(t)
	fake := &fakeSSHExecutor{}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))

	if err := svc.Resume(context.Background(), "u-admin"); err != nil {
		t.Fatalf("Resume with missing system account must self-heal: %v", err)
	}
	if fake.useraddN == 0 {
		t.Error("Resume must provision the missing account")
	}
	if fake.exists == false {
		t.Error("account should exist after provisioning")
	}
}

func TestSyncOwnedWebsitesSkipsMissingSystemAccount(t *testing.T) {
	db := setupSSHTestDB(t)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO websites (id, domain, app_type, php_version, document_root, web_user, status, created_by, created_at, updated_at)
		 VALUES ('w-1', 'example.com', 'php', '8.2', '/home/web_example_com/public', 'web_example_com', 'active', 'u-admin', ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed website: %v", err)
	}

	fake := &fakeSSHExecutor{}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))

	if err := svc.SyncOwnedWebsites(context.Background(), "u-admin"); err != nil {
		t.Fatalf("SyncOwnedWebsites: %v", err)
	}
	if fake.usermodN != 0 {
		t.Errorf("ACL usermod must not run without a system account, ran %d times", fake.usermodN)
	}
}

func TestReconcileAllSyncsOnlySSHEnabledUsers(t *testing.T) {
	db := setupSSHTestDB(t)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO users (id, username, email, password, is_active, ssh_enabled, created_at, updated_at)
		 VALUES ('u-user', 'budi', 'budi@test', 'x', 1, 0, ?, ?)`, now, now,
	); err != nil {
		t.Fatalf("seed disabled user: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO websites (id, domain, app_type, php_version, document_root, web_user, status, created_by, created_at, updated_at)
		 VALUES ('w-1', 'example.com', 'php', '8.2', '/home/web_example_com/public', 'web_example_com', 'active', 'u-admin', ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed website: %v", err)
	}

	fake := &fakeSSHExecutor{}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))
	if err := svc.Provision(context.Background(), "u-admin"); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	fake.usermodN = 0

	if err := svc.ReconcileAll(context.Background()); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if fake.usermodN == 0 {
		t.Error("ReconcileAll must re-grant site access for the SSH-enabled user")
	}

	if _, err := db.Exec(`UPDATE users SET ssh_enabled = 0`); err != nil {
		t.Fatalf("disable all users: %v", err)
	}
	fake.usermodN = 0
	if err := svc.ReconcileAll(context.Background()); err != nil {
		t.Fatalf("ReconcileAll with no enabled users: %v", err)
	}
	if fake.usermodN != 0 {
		t.Errorf("usermod ran %d times with no SSH-enabled users, want 0", fake.usermodN)
	}
}

func TestGrantWebsiteOwnerVerifiesTraverseAccess(t *testing.T) {
	db := setupSSHTestDB(t)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO websites (id, domain, app_type, php_version, document_root, web_user, status, created_by, created_at, updated_at)
		 VALUES ('w-1', 'example.com', 'php', '8.2', '/home/web_example_com/public', 'web_example_com', 'active', 'u-admin', ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed website: %v", err)
	}
	fake := &fakeSSHExecutor{setfaclPre: true}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))
	if err := svc.Provision(context.Background(), "u-admin"); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	fake.canEnter = true
	if err := svc.GrantWebsiteOwner(context.Background(), "w-1"); err != nil {
		t.Fatalf("GrantWebsiteOwner: %v", err)
	}

	fake.canEnter = false
	err := svc.GrantWebsiteOwner(context.Background(), "w-1")
	if err == nil || !strings.Contains(err.Error(), "log out and log back in") {
		t.Fatalf("GrantWebsiteOwner without traversal = %v, want re-login guidance", err)
	}
}

func TestGrantWebsiteInstallsAclWhenMissing(t *testing.T) {
	db := setupSSHTestDB(t)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO websites (id, domain, app_type, php_version, document_root, web_user, status, created_by, created_at, updated_at)
		 VALUES ('w-2', 'acl.example.com', 'php', '8.2', '/home/web_acl_example/public', 'web_acl_example', 'active', 'u-admin', ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed website: %v", err)
	}
	fake := &fakeSSHExecutor{}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))

	if err := svc.Provision(context.Background(), "u-admin"); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if !fake.aclInstalled {
		t.Error("missing setfacl must trigger the acl package installation")
	}
	for _, call := range fake.calls {
		if call[0] == "chmod" && strings.Contains(strings.Join(call, " "), "g+rwX") {
			t.Errorf("group-write fallback must not run once acl is installed: %v", call)
		}
	}
	// The chown must set the OWNER only: the www-data group on the managed
	// directories is the nginx worker's access path and must survive.
	for _, call := range fake.calls {
		if call[0] == "chown" && strings.Contains(call[len(call)-1], "web_acl_example_com:") {
			t.Errorf("chown overwrote the group: %v", call)
		}
	}
}

func TestGrantWebsiteAppliesGroupCooperationAndUmask(t *testing.T) {
	db := setupSSHTestDB(t)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO websites (id, domain, app_type, php_version, document_root, web_user, status, created_by, created_at, updated_at)
		 VALUES ('w-1', 'cooperation.example.com', 'php', '8.2', '/home/web_coop_example/public', 'web_coop_example', 'active', 'u-admin', ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed website: %v", err)
	}
	fake := &fakeSSHExecutor{setfaclPre: true}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))

	if err := svc.Provision(context.Background(), "u-admin"); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	var setgidDirs, groupWriteFiles, umaskLine, profileOwned bool
	for _, call := range fake.calls {
		joined := strings.Join(call, " ")
		if call[0] == "/usr/bin/find" {
			if strings.Contains(joined, "-name .ssh -prune -o -type d -exec chmod g+rwxs") {
				setgidDirs = true
			}
			if strings.Contains(joined, "-name .ssh -prune -o -type f -exec chmod g+rw") {
				groupWriteFiles = true
			}
		}
		// The profile is written and mode-set as the account itself, so no
		// root chown is involved any more.
		if call[0] == "-u" && strings.Contains(joined, "-u admin -- chmod 600 /home/admin/.bash_profile") {
			profileOwned = true
		}
	}
	for _, write := range fake.teeWrites {
		if strings.Contains(write, "umask 0002") && strings.Contains(write, "/home/admin/.bash_profile") {
			umaskLine = true
		}
	}
	if !setgidDirs || !groupWriteFiles {
		t.Errorf("group cooperation finds missing: setgidDirs=%v groupWriteFiles=%v", setgidDirs, groupWriteFiles)
	}
	if !umaskLine {
		t.Errorf("umask 0002 was not written to the SSH profile, writes=%v", fake.teeWrites)
	}
	if !profileOwned {
		t.Error("the umask profile must be written and mode-set as the SSH account")
	}
}

func TestGrantWebsiteEnforcesStrictSshDirPermissions(t *testing.T) {
	db := setupSSHTestDB(t)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO websites (id, domain, app_type, php_version, document_root, web_user, status, created_by, created_at, updated_at)
		 VALUES ('w-1', 'sshdir.example.com', 'php', '8.2', '/home/web_sshdir_example/public', 'web_sshdir_example', 'active', 'u-admin', ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed website: %v", err)
	}
	fake := &fakeSSHExecutor{setfaclPre: true, canEnter: true}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))

	if err := svc.Provision(context.Background(), "u-admin"); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	const sshDir = "/home/web_sshdir_example/.ssh"
	var strippedACL, strictDir, strictFiles bool
	for _, call := range fake.calls {
		joined := strings.Join(call, " ")
		if call[0] == "setfacl" && strings.Contains(joined, "-R -b "+sshDir) {
			strippedACL = true
		}
		if call[0] == "chmod" && strings.Contains(joined, "700 "+sshDir) {
			strictDir = true
		}
		if call[0] == "/usr/bin/find" && strings.HasPrefix(joined, "/usr/bin/find "+sshDir+" -type f -exec chmod 600") {
			strictFiles = true
		}
	}
	if !strippedACL {
		t.Errorf("panel ACLs were not stripped from %s, calls=%v", sshDir, fake.calls)
	}
	if !strictDir {
		t.Errorf("the .ssh directory was not re-pinned to 700, calls=%v", fake.calls)
	}
	if !strictFiles {
		t.Errorf(".ssh files were not re-pinned to 600, calls=%v", fake.calls)
	}
}

// Environment-carrying variants behave like their plain counterparts here;
// the panel only uses them to keep secrets out of argv.
func (f *fakeSSHExecutor) RunSudoWithEnv(ctx context.Context, env map[string]string, name string, args ...string) (*executor.Result, error) {
	return f.RunSudo(ctx, name, args...)
}

func (f *fakeSSHExecutor) RunSudoWithInputStreamEnv(ctx context.Context, env map[string]string, stdin io.Reader, stderrW io.Writer, name string, args ...string) (int, error) {
	return f.RunSudoWithInputStream(ctx, stdin, stderrW, name, args...)
}

// Files the SSH account creates (git merge, npm run build, artisan optimize)
// take their modes from the default ACL, whose owning-group entry may be ---:
// the site account (PHP-FPM) needs its own named entries, current and
// default, or Laravel answers 500 on an unreadable bootstrap/cache/config.php.
func TestGrantWebsiteGivesTheSiteAccountNamedACLs(t *testing.T) {
	db := setupSSHTestDB(t)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(
		`INSERT INTO websites (id, domain, app_type, php_version, document_root, web_user, status, created_by, created_at, updated_at)
		 VALUES ('w-1', 'deploy.example.com', 'laravel', '8.4', '/home/web_deploy_example/app/public', 'web_deploy_example', 'active', 'u-admin', ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed website: %v", err)
	}
	fake := &fakeSSHExecutor{setfaclPre: true}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))
	if err := svc.Provision(context.Background(), "u-admin"); err != nil {
		t.Fatalf("Provision: %v", err)
	}

	want := map[string]bool{
		"setfacl -R -m u:admin:rwX,u:web_deploy_example:rwX /home/web_deploy_example":    false,
		"setfacl -R -d -m u:admin:rwX,u:web_deploy_example:rwX /home/web_deploy_example": false,
	}
	for _, call := range fake.calls {
		joined := strings.Join(call, " ")
		if _, ok := want[joined]; ok {
			want[joined] = true
		}
		if call[0] == "setfacl" && strings.Contains(joined, "g::") {
			t.Errorf("the owning-group entry must not be widened (www-data boundaries): %s", joined)
		}
	}
	for call, seen := range want {
		if !seen {
			t.Errorf("missing %q", call)
		}
	}
}
