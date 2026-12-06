//go:build !windows

package outputs

import (
	"os"
	"path/filepath"
	"testing"
)

// Counterpart of the protected-DACL review on Windows: on Unix, owner-only modes.
func TestReviewPublishedAndStagedFilesAreOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "private.json")
	if err := WriteFile(path, []byte(`{"explicit":"business data"}`), false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("published file is not owner-only", info, err)
	}
	staged, err := NewAtomicFile(filepath.Join(dir, "download.bin"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Abort()
	if info, err = os.Stat(staged.name); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("staged download is not owner-only", info, err)
	}
	if err = Private(dir, true); err != nil {
		t.Fatal(err)
	}
	if info, err = os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("private directory is not owner-only", info, err)
	}
}
