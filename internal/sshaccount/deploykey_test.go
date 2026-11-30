package sshaccount

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
)

// deployKeyExec answers cat with the given files and records every call.
type deployKeyExec struct {
	fakeSSHExecutor
	files  map[string]string
	inputs map[string]string
}

func (d *deployKeyExec) RunSudo(ctx context.Context, name string, args ...string) (*executor.Result, error) {
	d.calls = append(d.calls, append([]string{name}, args...))
	switch name {
	case "cat":
		if c, ok := d.files[args[0]]; ok {
			return &executor.Result{Stdout: c}, nil
		}
		return &executor.Result{ExitCode: 1}, nil
	case "test":
		if _, ok := d.files[args[len(args)-1]]; ok {
			return &executor.Result{}, nil
		}
		return &executor.Result{ExitCode: 1}, nil
	}
	return &executor.Result{}, nil
}

func (d *deployKeyExec) RunSudoWithInput(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
	d.calls = append(d.calls, append([]string{name}, args...))
	d.inputs[args[len(args)-1]] = input
	return &executor.Result{}, nil
}

const testKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"

func TestSyncDeployKeyCopiesTheSiteKeyForTheAccount(t *testing.T) {
	d := &deployKeyExec{files: map[string]string{"/home/web_site/.ssh/deploy_key": testKey}, inputs: map[string]string{}}
	svc := &Service{exec: d}
	svc.syncDeployKey(context.Background(), "perantara", "web_site")

	if d.inputs["/home/perantara/.ssh/jenderal/web_site"] != testKey {
		t.Errorf("key copy = %q", d.inputs["/home/perantara/.ssh/jenderal/web_site"])
	}
	cfg := d.inputs["/home/perantara/.config/jenderal/git/web_site.gitconfig"]
	if !strings.Contains(cfg, "sshCommand = ssh -i /home/perantara/.ssh/jenderal/web_site -o IdentitiesOnly=yes") {
		t.Errorf("site git config = %q", cfg)
	}
	var joined []string
	for _, c := range d.calls {
		joined = append(joined, strings.Join(c, " "))
	}
	all := strings.Join(joined, "\n")
	for _, want := range []string{
		"-u perantara -- git config --file /home/perantara/.gitconfig includeIf.gitdir:/home/web_site/.path /home/perantara/.config/jenderal/git/web_site.gitconfig",
		"-u perantara -- git config --file /home/perantara/.gitconfig --add safe.directory /home/web_site/app",
		"-u perantara -- git config --file /home/perantara/.gitconfig --add safe.directory /home/web_site/public",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
	// Files in the account's home are written as the account, never root.
	for _, c := range d.calls {
		if c[0] != "-u" && c[0] != "cat" && c[0] != "test" {
			t.Errorf("root command in the account home: %v", c)
		}
	}

	// Up to date: nothing is rewritten.
	d.files["/home/perantara/.ssh/jenderal/web_site"] = testKey
	d.files["/home/perantara/.config/jenderal/git/web_site.gitconfig"] = cfg
	d.inputs = map[string]string{}
	svc.syncDeployKey(context.Background(), "perantara", "web_site")
	if len(d.inputs) != 0 {
		t.Errorf("unchanged key rewritten: %v", d.inputs)
	}
}

func TestSyncDeployKeyRemovesTheCopyWhenTheSiteHasNoKey(t *testing.T) {
	d := &deployKeyExec{files: map[string]string{"/home/perantara/.ssh/jenderal/web_site": testKey}, inputs: map[string]string{}}
	(&Service{exec: d}).syncDeployKey(context.Background(), "perantara", "web_site")
	var all []string
	for _, c := range d.calls {
		all = append(all, strings.Join(c, " "))
	}
	joined := strings.Join(all, "\n")
	for _, want := range []string{
		"-u perantara -- rm -f -- /home/perantara/.ssh/jenderal/web_site /home/perantara/.config/jenderal/git/web_site.gitconfig",
		"--unset-all includeIf.gitdir:/home/web_site/.path",
		"--unset-all safe.directory ^/home/web_site/",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in\n%s", want, joined)
		}
	}
}

// The include must only apply inside the site home, with real git.
func TestSiteGitIncludeAppliesOnlyInsideTheSiteHome(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	// gitdir matches the resolved path (macOS temp dirs sit behind /var).
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	site := filepath.Join(root, "web_site")
	other := filepath.Join(root, "other")
	for _, dir := range []string{filepath.Join(site, "app"), other} {
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v %s", err, out)
		}
	}
	siteCfg := filepath.Join(root, "site.gitconfig")
	os.WriteFile(siteCfg, []byte(siteGitConfig("perantara", "web_site")), 0o600)
	global := filepath.Join(root, "global.gitconfig")
	key := strings.Replace(siteGitIncludeKey("web_site"), "/home/web_site/", site+"/", 1)
	if out, err := exec.Command("git", "config", "--file", global, key, siteCfg).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	get := func(dir string) string {
		cmd := exec.Command("git", "-C", dir, "config", "--get", "core.sshCommand")
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+global, "GIT_CONFIG_NOSYSTEM=1")
		out, _ := cmd.Output()
		return strings.TrimSpace(string(out))
	}
	if got := get(filepath.Join(site, "app")); !strings.Contains(got, "/home/perantara/.ssh/jenderal/web_site") {
		t.Errorf("site repo sshCommand = %q", got)
	}
	if got := get(other); got != "" {
		t.Errorf("other repo picked up the site key: %q", got)
	}
}
