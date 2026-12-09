package paneltmp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSetupPointsTMPDIRAtAnEmptyPrivateDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tmp")
	t.Setenv("TMPDIR", os.TempDir())
	if err := os.MkdirAll(filepath.Join(dir, "multipart-old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "jenderal-restore-1.sql"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Setup(dir); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if got := os.TempDir(); got != dir {
		t.Errorf("os.TempDir() = %q, want %q", got, dir)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("leftovers not cleared: %v", entries)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, err %v; want 0700", info.Mode().Perm(), err)
	}
}

func TestSetupLeavesTMPDIRAloneOnFailure(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	t.Setenv("TMPDIR", "/original")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Setup(filepath.Join(blocker, "tmp")); err == nil {
		t.Fatal("Setup under a regular file must fail")
	}
	if got := os.Getenv("TMPDIR"); got != "/original" {
		t.Errorf("TMPDIR changed to %q on failure", got)
	}
}
