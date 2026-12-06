package hostutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCacheRootUsesOSCacheUnlessRelocated(t *testing.T) {
	userRoot, e := os.UserCacheDir()
	if e != nil {
		t.Skip(e)
	}
	t.Setenv("SKILL_CLI_CACHE_DIR", "")
	if root, e := CacheRoot(); e != nil || root != filepath.Join(userRoot, "skill-cli") {
		t.Fatal(root, e)
	}
	explicit := filepath.Join(t.TempDir(), "relocated cache")
	t.Setenv("SKILL_CLI_CACHE_DIR", explicit)
	if root, e := CacheRoot(); e != nil || root != explicit {
		t.Fatal(root, e)
	}
}
