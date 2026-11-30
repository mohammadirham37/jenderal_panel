package sshaccount

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
)

// A website's deploy key (generated on the Deployment tab) lives in the site
// account's ~/.ssh, which is 0700 on purpose: ssh refuses a key others can
// read. A panel SSH account that runs "git pull" in the site therefore had
// no key GitHub accepts. Each account with access to the site gets its own
// copy of the key (0600, owned by the account) plus a git include that
// applies it to repositories under the site home only, so git pull over SSH
// uses the same deploy key as the panel. The account can already read and
// write every file of the site; the read-only deploy key adds nothing to
// that.

func siteDeployKeyPath(webUser string) string { return "/home/" + webUser + "/.ssh/deploy_key" }

func accountDeployKeyPath(username, webUser string) string {
	return HomeDir(username) + "/.ssh/jenderal/" + webUser
}

func accountSiteGitConfigPath(username, webUser string) string {
	return HomeDir(username) + "/.config/jenderal/git/" + webUser + ".gitconfig"
}

func accountGlobalGitConfig(username string) string { return HomeDir(username) + "/.gitconfig" }

// siteGitIncludeKey scopes the include to repositories inside the site home
// (the trailing slash makes gitdir match everything below it).
func siteGitIncludeKey(webUser string) string { return "includeIf.gitdir:/home/" + webUser + "/.path" }

// siteRepoDirs are the project roots panel deploys clone into; git only
// trusts them for another account when listed in safe.directory, which must
// be in the global config (git ignores it in included files evaluated by
// gitdir, as those are resolved after the ownership check).
func siteRepoDirs(webUser string) []string {
	home := "/home/" + webUser
	return []string{home + "/app", home + "/public"}
}

func siteGitConfig(username, webUser string) string {
	return "# Managed by Jenderal Panel: use " + webUser + "'s deploy key for its repositories.\n" +
		"[core]\n\tsshCommand = ssh -i " + accountDeployKeyPath(username, webUser) +
		" -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new\n"
}

// syncDeployKey installs or refreshes the account's copy of the site deploy
// key, or removes it when the site has none. Best effort: SSH access to the
// files must not fail because git is missing or the key cannot be copied.
func (s *Service) syncDeployKey(ctx context.Context, username, webUser string) {
	key, ok := s.readFile(ctx, siteDeployKeyPath(webUser))
	if !ok || !strings.Contains(key, "PRIVATE KEY") {
		s.removeDeployKey(ctx, username, webUser)
		return
	}
	if err := s.installDeployKey(ctx, username, webUser, key); err != nil {
		slog.Warn("ssh account deploy key sync failed", "account", username, "site", webUser, "error", err)
	}
}

func (s *Service) installDeployKey(ctx context.Context, username, webUser, key string) error {
	home := HomeDir(username)
	// Everything inside the account's home is written as the account: a
	// root write would follow a symlink planted there.
	if err := s.runSudoOK(ctx, "-u", username, "--", "mkdir", "-p", "-m", "700",
		home+"/.ssh/jenderal", home+"/.config/jenderal/git"); err != nil {
		return fmt.Errorf("create key directories: %w", err)
	}
	keyPath := accountDeployKeyPath(username, webUser)
	if current, ok := s.readFile(ctx, keyPath); !ok || current != key {
		if err := s.writeAsAccount(ctx, username, keyPath, key); err != nil {
			return fmt.Errorf("copy deploy key: %w", err)
		}
	}
	configPath := accountSiteGitConfigPath(username, webUser)
	want := siteGitConfig(username, webUser)
	if current, ok := s.readFile(ctx, configPath); !ok || current != want {
		if err := s.writeAsAccount(ctx, username, configPath, want); err != nil {
			return fmt.Errorf("write site git config: %w", err)
		}
	}

	global := accountGlobalGitConfig(username)
	if err := s.runSudoOK(ctx, "-u", username, "--", "git", "config", "--file", global,
		siteGitIncludeKey(webUser), configPath); err != nil {
		return fmt.Errorf("add git include: %w", err)
	}
	trusted := map[string]bool{}
	if res, err := s.exec.RunSudo(ctx, "-u", username, "--", "git", "config", "--file", global, "--get-all", "safe.directory"); err == nil && res != nil {
		for _, line := range strings.Split(res.Stdout, "\n") {
			trusted[strings.TrimSpace(line)] = true
		}
	}
	for _, dir := range siteRepoDirs(webUser) {
		if trusted[dir] {
			continue
		}
		if err := s.runSudoOK(ctx, "-u", username, "--", "git", "config", "--file", global, "--add", "safe.directory", dir); err != nil {
			return fmt.Errorf("trust %s: %w", dir, err)
		}
	}
	return nil
}

// removeDeployKey drops the account's copy of a site deploy key and its git
// configuration. Only acts when a copy exists, so the periodic reconcile
// stays cheap for sites without a deploy key.
func (s *Service) removeDeployKey(ctx context.Context, username, webUser string) {
	keyPath := accountDeployKeyPath(username, webUser)
	if res, err := s.exec.RunSudo(ctx, "test", "-e", keyPath); err != nil || res == nil || res.ExitCode != 0 {
		return
	}
	_, _ = s.exec.RunSudo(ctx, "-u", username, "--", "rm", "-f", "--", keyPath, accountSiteGitConfigPath(username, webUser))
	global := accountGlobalGitConfig(username)
	_, _ = s.exec.RunSudo(ctx, "-u", username, "--", "git", "config", "--file", global, "--unset-all", siteGitIncludeKey(webUser))
	_, _ = s.exec.RunSudo(ctx, "-u", username, "--", "git", "config", "--file", global, "--unset-all", "safe.directory", "^/home/"+webUser+"/")
}

// writeAsAccount writes content to path as the account with mode 0600.
func (s *Service) writeAsAccount(ctx context.Context, username, path, content string) error {
	result, err := s.exec.RunSudoWithInput(ctx, content, "-u", username, "--", "/bin/sh", "-c",
		`umask 077 && cat > "$1" && chmod 600 "$1"`, "sh", path)
	if err != nil {
		return err
	}
	if result == nil || result.ExitCode != 0 {
		detail := "no result"
		if result != nil {
			detail = strings.TrimSpace(result.Stderr)
		}
		return fmt.Errorf("write %s: %s", path, detail)
	}
	return nil
}
