package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTransfersBinaryMultipartAndAtomicDownload(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	t.Setenv("TRANSFER_TOKEN", "secret-fixture-only")
	payload := []byte{0, 255, 10, 13, 3, 0, 200}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer secret-fixture-only" {
			t.Error("missing credential")
		}
		if r.ProtoMajor != 1 {
			t.Error("not single-attempt HTTP1")
		}
		switch r.URL.Path {
		case "/raw":
			b, e := io.ReadAll(r.Body)
			if e != nil || !bytes.Equal(b, payload) || r.Header.Get("Content-Type") != "application/octet-stream" || r.ContentLength != int64(len(payload)) {
				t.Error("raw upload mismatch", e, r.ContentLength)
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"accepted":true}`)
		case "/multi":
			reader, e := r.MultipartReader()
			if e != nil {
				t.Error(e)
				return
			}
			first, e := reader.NextPart()
			if e != nil {
				t.Error(e)
				return
			}
			b, _ := io.ReadAll(first)
			if first.FormName() != "title" || string(b) != "报告" {
				t.Error("literal field")
			}
			second, e := reader.NextPart()
			if e != nil {
				t.Error(e)
				return
			}
			b, _ = io.ReadAll(second)
			if second.FormName() != "attachment" || second.FileName() != "sample.bin" || !bytes.Equal(b, payload) {
				t.Error("multipart file")
			}
			io.WriteString(w, `{}`)
		case "/download":
			w.Header().Set("Content-Disposition", `attachment; filename="../../unsafe"`)
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(payload)
		case "/large":
			w.Write(bytes.Repeat([]byte("x"), 1024))
		case "/error":
			w.WriteHeader(403)
			io.WriteString(w, "secret-fixture-only should never print")
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	data, _ := json.Marshal(map[string]any{"providers": map[string]any{"api": map[string]any{"type": "http", "url": server.URL, "headers": map[string]string{"Authorization": "Bearer ${TRANSFER_TOKEN}"}}}})
	os.WriteFile(cfg, data, 0600)
	input := filepath.Join(dir, "sample.bin")
	os.WriteFile(input, payload, 0600)
	run := func(args ...string) (string, error) {
		cmd := NewCommand()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(append([]string{"--config", cfg}, args...))
		e := cmd.Execute()
		return out.String(), e
	}
	out, e := run("call", "api", "/raw", "-X", "POST", "--upload-file", input, "--header", "Content-Type: application/octet-stream")
	if e != nil || !strings.Contains(out, `"upload":{"bytes":7`) {
		t.Fatal(out, e)
	}
	out, e = run("call", "api", "/multi", "-X", "POST", "--form", "attachment=@"+input, "--form", "title=报告")
	if e != nil {
		t.Fatal(out, e)
	}
	target := filepath.Join(dir, "result.bin")
	out, e = run("call", "api", "/download", "-X", "GET", "--output", target)
	if e != nil || !strings.Contains(out, `"saved":true`) {
		t.Fatal(out, e)
	}
	b, _ := os.ReadFile(target)
	sum := sha256.Sum256(payload)
	if !bytes.Equal(b, payload) || !strings.Contains(out, hex.EncodeToString(sum[:])) || strings.Contains(out, target) {
		t.Fatal("bad downloaded bytes/receipt", out)
	}
	n := calls.Load()
	_, e = run("call", "api", "/download", "-X", "GET", "--output", target)
	if e == nil || calls.Load() != n {
		t.Fatal("existing target should fail before request")
	}
	out, e = run("call", "api", "/download", "-X", "GET", "--output", target, "--overwrite")
	if e != nil {
		t.Fatal(out, e)
	}
	oversized := filepath.Join(dir, "large.bin")
	out, e = run("call", "api", "/large", "-X", "GET", "--output", oversized, "--transfer-max-bytes", "100")
	if e == nil {
		t.Fatal(out)
	}
	if _, e = os.Stat(oversized); !os.IsNotExist(e) {
		t.Fatal("partial file published")
	}
	out, e = run("call", "api", "/error", "-X", "GET", "--output", filepath.Join(dir, "error.bin"))
	if e == nil || strings.Contains(out, "secret-fixture-only") {
		t.Fatal("error body leaked", out, e)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".skill-cli-transfer-*"))
	if len(matches) != 0 {
		t.Fatal("staging leak", matches)
	}
}

func TestTransferPreflightNoMutation(t *testing.T) {
	t.Setenv("SKILL_CLI_HOME", t.TempDir())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.Write([]byte(`{}`)) }))
	defer server.Close()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	os.WriteFile(cfg, []byte(`{"providers":{"api":{"type":"http","url":"`+server.URL+`"}}}`), 0600)
	file := filepath.Join(dir, "in.bin")
	os.WriteFile(file, []byte("12345"), 0600)
	cases := [][]string{
		{"call", "api", "/", "-X", "POST", "--upload-file", ""},
		{"call", "api", "/", "-X", "POST", "--upload-file", file, "--header", "Content-Type: application/octet-stream", "--json", "@nonexistent"},
		{"call", "api", "/", "-X", "POST", "--form", "f=@" + file, "--transfer-max-bytes", "5"},
		{"call", "api", "/", "-X", "GET", "--output", filepath.Join(dir, "out"), "--output-file", filepath.Join(dir, "json")},
		{"call", "api", "/", "-X", "GET", "--output", filepath.Join(dir, "out"), "--paginate"},
		{"--gateway", server.URL, "call", "api", "/", "-X", "POST", "--upload-file", file, "--header", "Content-Type: application/octet-stream"},
		{"--catalog", server.URL + "/api/v1/skills", "call", "api", "/", "-X", "POST", "--upload-file", file, "--header", "Content-Type: application/octet-stream"},
	}
	for _, args := range cases {
		cmd := NewCommand()
		cmd.SetOut(io.Discard)
		cmd.SetArgs(append([]string{"--config", cfg}, args...))
		if e := cmd.Execute(); e == nil || calls.Load() != 0 {
			t.Fatal(args, e, calls.Load())
		}
	}
}

func TestTransferSourceChangesAndSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "input")
	os.WriteFile(path, []byte("abc"), 0600)
	source, e := openTransferSource(path, 10)
	if e != nil {
		t.Fatal(e)
	}
	defer source.file.Close()
	os.WriteFile(path, []byte("abcdef"), 0600)
	if source.check() == nil {
		t.Fatal("growth unobserved")
	}
	link := filepath.Join(dir, "link")
	if os.Symlink(path, link) == nil {
		if _, e = openTransferSource(link, 10); e == nil {
			t.Fatal("symlink accepted")
		}
	}
}
