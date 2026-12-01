package outputs

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSelectPreservesFailureAndExactValues(t *testing.T) {
	raw := []byte(`{"ok":false,"code":"TOOL_ERROR","error":"bad input","hint":"fix format","data":{"rows":[{"id":9007199254740993,"name":"cat"}],"a/b":{"~key":null}}}`)
	got, e := Select(raw, []string{"/rows/0/id", "/a~1b/~0key"}, 4096)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Contains(got, []byte(`9007199254740993`)) || !bytes.Contains(got, []byte(`"ok":false`)) || !bytes.Contains(got, []byte(`"code":"TOOL_ERROR"`)) {
		t.Fatal(string(got))
	}
	got, e = Select(raw, []string{"/a~1b/~0key"}, 4096)
	if e != nil || !bytes.Contains(got, []byte(`"data":null`)) {
		t.Fatal(string(got), e)
	}
	for _, path := range []string{"rows", "/missing", "/rows/01", "/rows/-", "/rows/99", "/rows/0/id/no", "/bad~2escape"} {
		if _, e = Select(raw, []string{path}, 4096); e == nil {
			t.Fatal("accepted missing/invalid path", path)
		}
	}
	if _, e = Select(raw, []string{"/rows/0/id"}, 32); e == nil {
		t.Fatal("unbounded projection input")
	}
	paths := []string{}
	for i := 0; i < 33; i++ {
		paths = append(paths, "/"+strings.Repeat("x", i))
	}
	if ValidatePaths(paths) == nil {
		t.Fatal("unbounded paths")
	}
	if ValidatePaths([]string{strings.Repeat("/x", 33)}) == nil || ValidatePaths([]string{"/x", "/x"}) == nil {
		t.Fatal("unbounded/duplicate paths")
	}
	var selected map[string]any
	if json.Unmarshal(got, &selected) != nil || selected["ok"] != false {
		t.Fatal(selected)
	}
}
func TestAtomicNoOverwriteAndPrivatePermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if WriteFile(path, []byte(`{"complete":true}`), false) == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal("concurrent no-clobber", successes.Load())
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != `{"complete":true}` {
		t.Fatal(string(b), e)
	}
	if WriteFile(path, []byte(`new`), false) == nil {
		t.Fatal("overwrote without permission")
	}
	if e = WriteFile(path, []byte(`{"replacement":true}`), true); e != nil {
		t.Fatal(e)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal(info.Mode())
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatal("staging files leaked", entries)
	}
	if WriteFile(filepath.Join(path, "nested"), []byte("bad"), false) == nil {
		t.Fatal("file parent accepted")
	}
	link := filepath.Join(dir, "link")
	if os.Symlink(path, link) == nil {
		if WriteFile(link, []byte("bad"), true) == nil {
			t.Fatal("symlink target accepted")
		}
	}
}

func TestBoundedPrettyFormatting(t *testing.T) {
	for _, raw := range []string{`{"s":"a,}:[]\\\"","a":[{},[],1,{"n":null}],"empty":{}}`, `[1,2,3]`, `{"x":{"y":{"z":true}}}`} {
		var want bytes.Buffer
		if e := json.Indent(&want, []byte(raw), "", "  "); e != nil {
			t.Fatal(e)
		}
		got, e := Format([]byte(raw), true, int64(want.Len()))
		if e != nil || string(got) != want.String() {
			t.Fatal(string(got), want.String(), e)
		}
		if _, e = Format([]byte(raw), true, int64(want.Len()-1)); e == nil {
			t.Fatal("pretty exceeded exact budget")
		}
	}
	deep := []byte(strings.Repeat("[", 5000) + "0" + strings.Repeat("]", 5000))
	if _, e := Format(deep, true, 16384); e == nil {
		t.Fatal("deep indentation amplification not bounded")
	}
}
