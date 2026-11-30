package terminal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A scoped terminal is a non-login bash as the site account: without the
// site environment npm (from the per-site NVM) is "command not found".
func TestSiteEnvLineLoadsTheSiteNodeRuntime(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	home := t.TempDir()
	nodeBin := filepath.Join(home, ".nvm", "versions", "node", "v24.0.0", "bin")
	if err := os.MkdirAll(nodeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nodeBin, "npm"), []byte("#!/bin/sh\necho npm-ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Minimal nvm: "nvm use default" puts the default version on PATH.
	nvm := `nvm() { if [ "$1" = use ]; then PATH="$NVM_DIR/versions/node/v24.0.0/bin:$PATH"; fi; }` + "\n"
	if err := os.WriteFile(filepath.Join(home, ".nvm", "nvm.sh"), []byte(nvm), 0o644); err != nil {
		t.Fatal(err)
	}

	line := strings.ReplaceAll(siteEnvLine("web_example"), "/home/web_example", home)
	out, err := exec.Command("bash", "--norc", "-c", line+"npm; echo \"$HOME\"; case \":$PATH:\" in *\":"+home+"/.jenderal/bin:\"*) echo php-shim;; esac").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := strings.Fields(string(out))
	if len(got) != 3 || got[0] != "npm-ok" || got[1] != home || got[2] != "php-shim" {
		t.Errorf("output = %q", out)
	}

	// Sites without a Node runtime still get a working shell.
	empty := t.TempDir()
	line = strings.ReplaceAll(siteEnvLine("web_example"), "/home/web_example", empty)
	if out, err := exec.Command("bash", "--norc", "-c", line+"echo ready").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "ready" {
		t.Errorf("no runtime: %v %q", err, out)
	}
}
