package api

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// seededPermissions reads the permission names Seed() creates.
func seededPermissions(t *testing.T) map[string]bool {
	t.Helper()
	src, err := os.ReadFile("../auth/rbac.go")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, m := range regexp.MustCompile(`\{"([a-z_]+\.[a-z_.]+)", "[a-z_]+"\}`).FindAllStringSubmatch(string(src), -1) {
		names[m[1]] = true
	}
	if len(names) < 30 {
		t.Fatalf("parsed only %d seeded permissions; the pattern no longer matches rbac.go", len(names))
	}
	return names
}

// A route guarded by a permission nobody holds is unreachable even for
// admins (users.manage once hid website ownership transfer).
func TestRoutesRequireSeededPermissions(t *testing.T) {
	seeded := seededPermissions(t)
	src, err := os.ReadFile("router.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`RequirePermission\(deps\.RBAC, "([^"]+)"\)`).FindAllStringSubmatch(string(src), -1) {
		if !seeded[m[1]] {
			t.Errorf("router.go requires permission %q, which Seed() never creates", m[1])
		}
	}
}

func TestFrontendChecksSeededPermissions(t *testing.T) {
	seeded := seededPermissions(t)
	pattern := regexp.MustCompile(`hasPermission\(\s*\$permissions,\s*'([^']+)'`)
	root := filepath.Join("..", "..", "web", "src")
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !(strings.HasSuffix(path, ".svelte") || strings.HasSuffix(path, ".ts")) {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range pattern.FindAllStringSubmatch(string(src), -1) {
			if !seeded[m[1]] {
				t.Errorf("%s checks permission %q, which Seed() never creates", path, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
