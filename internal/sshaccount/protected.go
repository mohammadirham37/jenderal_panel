package sshaccount

import (
	"context"
	"fmt"
	"os/user"
	"strconv"
	"strings"

	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

// A panel user's SSH account shares its name with a Linux account. When a
// Linux account of that name already exists and was not made by the panel -
// the panel's own service account, root, a system daemon, the cloud image's
// sudo user - provisioning would adopt it: keys, passwords and shells set for
// the panel user would land on that account, and deleting the panel user
// would userdel it. Those accounts are never touched.

// reservedAccounts are refused even before they exist on this server: root,
// and the panel's default service account name.
var reservedAccounts = map[string]bool{"root": true, "jenderal": true}

// privilegedGroups grant root or root-equivalent access.
var privilegedGroups = map[string]bool{
	"root": true, "sudo": true, "admin": true, "wheel": true, "docker": true, "lxd": true, "adm": true,
}

// minRegularUID is where Ubuntu starts regular (non-system) accounts.
const minRegularUID = 1000

// serviceAccountName is the account the panel process runs as.
func serviceAccountName() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// protectedAccountReason returns why username must not be managed as a
// panel SSH account, or "" when it is safe (missing, or a regular account
// in /home/<username> without privileged groups, as the panel creates them).
func (s *Service) protectedAccountReason(ctx context.Context, username string) (string, error) {
	if username == serviceAccountName() {
		return "it is the account Jenderal Panel itself runs as", nil
	}
	if reservedAccounts[username] {
		return "it is reserved for the system", nil
	}
	res, err := s.exec.RunSudo(ctx, "getent", "passwd", username)
	if err != nil {
		return "", fmt.Errorf("check account %s: %w", username, err)
	}
	if res.ExitCode == 2 {
		return "", nil // no such account yet; the panel will create it
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("check account %s: %s", username, strings.TrimSpace(res.Stderr))
	}
	fields := strings.Split(strings.TrimSpace(res.Stdout), ":")
	if len(fields) < 7 {
		return "", fmt.Errorf("check account %s: unexpected getent output", username)
	}
	uid, err := strconv.Atoi(fields[2])
	if err != nil || uid < minRegularUID || uid == 65534 {
		return "a system account with that name already exists on this server", nil
	}
	if fields[5] != HomeDir(username) {
		return "an account with that name already exists with its home outside " + HomeDir(username), nil
	}
	groups, err := s.exec.RunSudo(ctx, "id", "-nG", username)
	if err != nil {
		return "", fmt.Errorf("check groups of %s: %w", username, err)
	}
	if groups.ExitCode == 0 {
		for group := range strings.FieldsSeq(groups.Stdout) {
			// The account's own group (useradd creates it with the same name)
			// says nothing about privileges.
			if group != username && privilegedGroups[group] {
				return "an administrator account with that name already exists on this server (member of " + group + ")", nil
			}
		}
	}
	return "", nil
}

// protectedAccountError explains why SSH cannot be set up for the user.
func protectedAccountError(username, reason string) error {
	return model.NewValidationError(fmt.Sprintf(
		"SSH cannot be used for the panel user %q: %s, and giving it SSH would hand over that account. Create a panel user with a different username for SSH access.",
		username, reason))
}

// requireManageableAccount fails with an explanation when username is a
// protected Linux account.
func (s *Service) requireManageableAccount(ctx context.Context, username string) error {
	reason, err := s.protectedAccountReason(ctx, username)
	if err != nil {
		return err
	}
	if reason != "" {
		return protectedAccountError(username, reason)
	}
	return nil
}

// isProtectedAccount reports whether username must be left alone; callers
// that run implicitly (lock, delete, reconcile, password sync) skip it.
func (s *Service) isProtectedAccount(ctx context.Context, username string) (bool, error) {
	reason, err := s.protectedAccountReason(ctx, username)
	return reason != "", err
}

// CheckUsername reports whether a panel username can get SSH access, for the
// user forms; nil means it can.
func (s *Service) CheckUsername(ctx context.Context, username string) error {
	if !ValidateUsername(username) {
		return ErrInvalidUsername
	}
	return s.requireManageableAccount(ctx, username)
}

// HealServiceAccount undoes what older panels could do to the account the
// panel runs as when a panel user shared its name: the account gets its
// nologin shell back and an authorized_keys file written for that panel user
// is moved aside. The panel never needs to log in over SSH as itself.
func (s *Service) HealServiceAccount(ctx context.Context) error {
	name := serviceAccountName()
	if name == "" || name == "root" {
		return nil
	}
	var panelUsers int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE username = ?`, name).Scan(&panelUsers); err != nil {
		return fmt.Errorf("check panel users named %s: %w", name, err)
	}
	if panelUsers == 0 {
		return nil
	}
	res, err := s.exec.RunSudo(ctx, "getent", "passwd", name)
	if err != nil || res.ExitCode != 0 {
		return err
	}
	fields := strings.Split(strings.TrimSpace(res.Stdout), ":")
	if len(fields) < 7 {
		return nil
	}
	home, shell := fields[5], fields[6]
	if !strings.HasSuffix(shell, "/nologin") && !strings.HasSuffix(shell, "/false") {
		if err := s.runSudoOK(ctx, "usermod", "-s", "/usr/sbin/nologin", name); err != nil {
			return fmt.Errorf("restore nologin shell for %s: %w", name, err)
		}
	}
	keys := home + "/.ssh/authorized_keys"
	if probe, err := s.exec.RunSudo(ctx, "test", "-e", keys); err == nil && probe.ExitCode == 0 {
		if err := s.runSudoOK(ctx, "mv", "-f", keys, keys+".disabled-by-jenderal"); err != nil {
			return fmt.Errorf("disable %s: %w", keys, err)
		}
	}
	return nil
}

// IsManagedAccount reports whether username is a panel-managed SSH account
// that exists on the system: a valid panel username, not a protected system
// or panel service account, and present in the passwd database. Callers
// granting privileges to the account (e.g. the app-restart sudoers rule)
// must check this first.
func (s *Service) IsManagedAccount(ctx context.Context, username string) (bool, error) {
	if !ValidateUsername(username) {
		return false, nil
	}
	if protected, err := s.isProtectedAccount(ctx, username); err != nil || protected {
		return false, err
	}
	return s.accountExists(ctx, username)
}
