package hostutil

import (
	"os"
	"path/filepath"
)

// AtomicWrite publishes only complete files, on the same filesystem.
func AtomicWrite(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".skill-cli-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, path)
}

// CacheRoot is the per-user directory for catalog caches, OAuth locks and
// stored results. SKILL_CLI_CACHE_DIR relocates it; macOS has no standard
// environment variable for the user cache directory. Processes that refresh
// one OAuth session must share this directory, because its lock lives here.
func CacheRoot() (string, error) {
	if base := os.Getenv("SKILL_CLI_CACHE_DIR"); base != "" {
		return base, nil
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "skill-cli"), nil
}
