// Package paneltmp moves the panel's temporary files off /tmp. Ubuntu 26.04
// mounts /tmp as tmpfs (half the RAM), so large uploads and database dumps
// (multipart spill files, restore staging, exports) failed there with
// "no space left on device". The panel uses a disk-backed directory instead.
package paneltmp

import (
	"fmt"
	"os"
	"path/filepath"
)

// Dir is the disk-backed temp directory, under the panel's data directory.
const Dir = "/var/lib/jenderal/tmp"

// Setup prepares dir (mode 0700, emptied of leftovers from a previous run)
// and points TMPDIR at it, so os.TempDir, os.CreateTemp("") and net/http's
// multipart spill files all land there. On any error TMPDIR is left as is.
func Setup(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod %s: %w", dir, err)
	}
	// Nothing is in flight at startup, so every entry is a leftover of an
	// interrupted upload, export or restore from the previous run.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read %s: %w", dir, err)
	}
	for _, entry := range entries {
		_ = os.RemoveAll(filepath.Join(dir, entry.Name()))
	}
	probe, err := os.CreateTemp(dir, "probe-*")
	if err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	probe.Close()
	os.Remove(probe.Name())
	return os.Setenv("TMPDIR", dir)
}
