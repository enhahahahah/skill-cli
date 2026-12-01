package outputs

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var ErrSelection = errors.New("selection path is missing, invalid or too complex")

// Format computes indentation expansion before allocating it. A small but deeply
// nested input must not allocate an enormous pretty-printed buffer before the
// byte budget is checked.
func Format(raw []byte, pretty bool, limit int64) ([]byte, error) {
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return nil, errors.New("invalid result JSON")
	}
	b := compact.Bytes()
	size := int64(len(b))
	if pretty {
		depth := int64(0)
		quoted, escaped := false, false
		for i, c := range b {
			if quoted {
				if escaped {
					escaped = false
				} else if c == '\\' {
					escaped = true
				} else if c == '"' {
					quoted = false
				}
				continue
			}
			if c == '"' {
				quoted = true
				continue
			}
			switch c {
			case '{', '[':
				depth++
				if i+1 < len(b) && b[i+1] != '}' && b[i+1] != ']' {
					size += 1 + 2*depth
				}
			case ',':
				size += 1 + 2*depth
			case ':':
				size++
			case '}', ']':
				depth--
				if i > 0 && b[i-1] != '{' && b[i-1] != '[' {
					size += 1 + 2*depth
				}
			}
			if size > limit {
				return nil, errors.New("formatted result exceeds byte budget")
			}
		}
	}
	if size > limit {
		return nil, errors.New("formatted result exceeds byte budget")
	}
	if !pretty {
		return bytes.Clone(b), nil
	}
	var out bytes.Buffer
	if e := json.Indent(&out, b, "", "  "); e != nil {
		return nil, e
	}
	if int64(out.Len()) > limit {
		return nil, errors.New("formatted result exceeds byte budget")
	}
	return out.Bytes(), nil
}

func ValidatePaths(paths []string) error {
	if len(paths) > 32 {
		return ErrSelection
	}
	total := 0
	seen := map[string]bool{}
	for _, path := range paths {
		total += len(path)
		if len(path) > 512 || total > 4096 || seen[path] {
			return ErrSelection
		}
		seen[path] = true
		if path == "" {
			continue
		}
		if path[0] != '/' || strings.Count(path, "/") > 32 {
			return ErrSelection
		}
		for _, part := range strings.Split(path[1:], "/") {
			for i := 0; i < len(part); i++ {
				if part[i] == '~' {
					if i+1 == len(part) || (part[i+1] != '0' && part[i+1] != '1') {
						return ErrSelection
					}
					i++
				}
			}
		}
	}
	return nil
}

// Select uses explicit RFC6901 pointers relative to data. It never evaluates
// expressions, wildcard searches, scripts or fields outside the result data.
func Select(raw []byte, paths []string, limit int64) ([]byte, error) {
	if int64(len(raw)) > limit {
		return nil, errors.New("result input exceeds max-bytes")
	}
	if e := ValidatePaths(paths); e != nil {
		return nil, e
	}
	if len(paths) == 0 {
		return raw, nil
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return nil, ErrSelection
	}
	source, ok := envelope["data"]
	if !ok {
		return nil, ErrSelection
	}
	var data any
	d := json.NewDecoder(bytes.NewReader(source))
	d.UseNumber()
	if d.Decode(&data) != nil {
		return nil, ErrSelection
	}
	selected := map[string]any{}
	for _, path := range paths {
		value := data
		if path != "" {
			for _, part := range strings.Split(path[1:], "/") {
				part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
				switch node := value.(type) {
				case map[string]any:
					var found bool
					value, found = node[part]
					if !found {
						return nil, ErrSelection
					}
				case []any:
					if part == "" || (len(part) > 1 && part[0] == '0') {
						return nil, ErrSelection
					}
					i, e := strconv.Atoi(part)
					if e != nil || i < 0 || i >= len(node) || strconv.Itoa(i) != part {
						return nil, ErrSelection
					}
					value = node[i]
				default:
					return nil, ErrSelection
				}
			}
		}
		selected[path] = value
	}
	var value any = selected
	if len(paths) == 1 {
		value = selected[paths[0]]
	}
	b, e := json.Marshal(value)
	if e != nil {
		return nil, e
	}
	envelope["data"] = b
	return json.Marshal(envelope)
}

func CheckFile(path string, overwrite bool) error {
	if path == "" || strings.ContainsRune(path, 0) {
		return errors.New("invalid output path")
	}
	info, e := os.Lstat(path)
	if e == nil {
		if !overwrite || !info.Mode().IsRegular() {
			return errors.New("output exists or is not a regular file")
		}
	} else if !os.IsNotExist(e) {
		return errors.New("output path is unavailable")
	}
	parent, e := os.Stat(filepath.Dir(path))
	if e != nil || !parent.IsDir() {
		return errors.New("output parent directory must already exist")
	}
	return nil
}

func ProbeFile(path string, overwrite bool) error {
	if e := CheckFile(path, overwrite); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".skill-cli-result-probe-*")
	if e != nil {
		return errors.New("output directory is not writable")
	}
	defer os.Remove(f.Name())
	if e = Private(f.Name(), false); e == nil {
		_, e = f.Write([]byte("{}"))
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return errors.New("cannot stage private output in destination directory")
	}
	return nil
}

// WriteFile atomically publishes a private complete file. Hard-link publication
// guarantees no-clobber under concurrent writers; unsupported filesystems fail.
func WriteFile(path string, data []byte, overwrite bool) error {
	if e := CheckFile(path, overwrite); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".skill-cli-result-*")
	if e != nil {
		return errors.New("cannot stage output file")
	}
	name := f.Name()
	defer os.Remove(name)
	if e = Private(name, false); e == nil {
		_, e = f.Write(data)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return errors.New("cannot write complete output file")
	}
	if overwrite {
		e = replace(name, path)
	} else {
		e = os.Link(name, path)
	}
	if e != nil {
		return errors.New("cannot publish output file; destination may already exist")
	}
	return nil
}

func ReadBounded(path string, limit int64) ([]byte, error) {
	info, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("result file is invalid or too large")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, errors.New("result file is invalid or too large")
	}
	return b, nil
}
