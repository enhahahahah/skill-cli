package outputs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicStreamNoOverwriteAndCleanup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "result")
	stage, e := NewAtomicFile(target, false)
	if e != nil {
		t.Fatal(e)
	}
	defer stage.Abort()
	stage.Write([]byte("new"))
	os.WriteFile(target, []byte("racer"), 0600)
	if stage.Commit() == nil {
		t.Fatal("overwrote raced target")
	}
	b, _ := os.ReadFile(target)
	if string(b) != "racer" {
		t.Fatal(string(b))
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".skill-cli-transfer-*"))
	if len(matches) != 0 {
		t.Fatal(matches)
	}
	stage, e = NewAtomicFile(target, true)
	if e != nil {
		t.Fatal(e)
	}
	defer stage.Abort()
	stage.Write([]byte("replacement"))
	if e = stage.Commit(); e != nil {
		t.Fatal(e)
	}
	b, _ = os.ReadFile(target)
	if string(b) != "replacement" {
		t.Fatal(string(b))
	}
}
func TestAtomicStreamAbortNeverPublishes(t *testing.T) {
	target := filepath.Join(t.TempDir(), "result")
	stage, e := NewAtomicFile(target, false)
	if e != nil {
		t.Fatal(e)
	}
	stage.Write([]byte("partial"))
	stage.Abort()
	if _, e = os.Stat(target); !os.IsNotExist(e) {
		t.Fatal("partial published")
	}
}
