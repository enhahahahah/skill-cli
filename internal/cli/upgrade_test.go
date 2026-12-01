package cli

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestUpgradeCheckChecksumAndInstallation(t *testing.T) {
	binary := []byte("new-owned-test-executable")
	sum := sha256.Sum256(binary)
	bad := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprintf(w, `{"tag_name":"v0.2.0","assets":[{"name":"skill-cli_linux_amd64","browser_download_url":"%s/binary"},{"name":"checksums.txt","browser_download_url":"%s/checksums"}]}`, srv.URL, srv.URL)
		case "/checksums":
			if bad {
				fmt.Fprintf(w, "%064d  skill-cli_linux_amd64", 0)
			} else {
				fmt.Fprintf(w, "%x  skill-cli_linux_amd64", sum)
			}
		case "/binary":
			w.Write(binary)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	target := filepath.Join(t.TempDir(), "owned-fixture")
	os.WriteFile(target, []byte("original"), 0700)
	u := &updater{client: srv.Client(), api: srv.URL, validateURL: func(string) error { return nil }, target: target, goos: "linux", arch: "amd64", current: "0.1.0-dev"}
	info, e := u.run(context.Background(), "", true)
	if e != nil || info["available"] != true || info["installed"] != false {
		t.Fatal(info, e)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "original" {
		t.Fatal("check wrote executable")
	}
	bad = true
	if _, e = u.run(context.Background(), "", false); e == nil {
		t.Fatal("checksum ignored")
	}
	got, _ = os.ReadFile(target)
	if string(got) != "original" {
		t.Fatal("bad checksum replaced executable")
	}
	bad = false
	info, e = u.run(context.Background(), "", false)
	if e != nil || info["installed"] != true {
		t.Fatal(info, e)
	}
	got, _ = os.ReadFile(target)
	if string(got) != string(binary) {
		t.Fatal("not installed")
	}
}
func TestUpgradeVersionsAndHosts(t *testing.T) {
	for _, pair := range [][2]string{{"v0.2.0", "0.1.0-dev"}, {"v0.1.0", "0.1.0-dev"}} {
		if !newer(pair[0], pair[1]) {
			t.Fatal(pair)
		}
	}
	if newer("v0.1.0", "0.2.0") || newer("v0.1.0", "0.1.0") {
		t.Fatal("downgrade allowed")
	}
	for _, raw := range []string{"http://github.com/x", "https://evil.example/file", "https://github.com@evil.example/file"} {
		if releaseURL(raw) == nil {
			t.Fatal(raw)
		}
	}
}

func TestWindowsReplacementRetainsBackup(t *testing.T) {
	target := filepath.Join(t.TempDir(), "owned.exe")
	if e := os.WriteFile(target, []byte("old"), 0700); e != nil {
		t.Fatal(e)
	}
	backup, e := installBinary(target, []byte("new"), "windows")
	if e != nil {
		t.Fatal(e)
	}
	old, e := os.ReadFile(backup)
	if e != nil || string(old) != "old" {
		t.Fatal("backup", e)
	}
	now, e := os.ReadFile(target)
	if e != nil || string(now) != "new" {
		t.Fatal("replacement", e)
	}
}
