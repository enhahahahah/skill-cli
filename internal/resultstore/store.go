// Package resultstore is an explicit, OS-user-local, expiring result store.
// Handles are opaque names, never provider paths or authentication capabilities.
package resultstore

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/gofrs/flock"
	"github.com/wolvever/skill-cli/internal/outputs"
)

const DefaultQuota int64 = 256 << 20
const DefaultTTL = 24 * time.Hour

var validRef = regexp.MustCompile(`^result_[0-9a-f]{32}$`)
var ErrNotFound = errors.New("result is missing, expired or belongs to another profile")
var ErrCorrupt = errors.New("stored result is corrupt")
var ErrQuota = errors.New("result store quota or entry limit exceeded")
var ErrTooLarge = errors.New("stored result exceeds max-bytes")

type Metadata struct {
	Ref     string    `json:"ref"`
	Bytes   int64     `json:"bytes"`
	Created time.Time `json:"created_at"`
	Expires time.Time `json:"expires_at"`
}
type ListResult struct {
	Items          []Metadata `json:"items"`
	CorruptRefs    []string   `json:"corrupt_refs,omitempty"`
	UnmanagedBytes int64      `json:"unmanaged_bytes,omitempty"`
}
type Options struct {
	Dir, Profile    string
	TTL             time.Duration
	Quota, MaxBytes int64
	Now             func() time.Time
}
type Store struct {
	dir             string
	ttl             time.Duration
	quota, maxBytes int64
	now             func() time.Time
}
type record struct {
	Version int `json:"version"`
	Metadata
	SHA256  string          `json:"sha256"`
	Payload json.RawMessage `json:"-"`
}

func New(o Options) (*Store, error) {
	if o.Dir == "" || o.TTL < time.Second || o.TTL > 7*24*time.Hour || o.Quota < 1 || o.Quota > 1<<30 || o.MaxBytes < 1 || o.MaxBytes > 1<<30 {
		return nil, errors.New("invalid result store limits")
	}
	if o.Profile == "" {
		o.Profile = "default"
	}
	h := sha256.Sum256([]byte(o.Profile))
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Store{dir: filepath.Join(o.Dir, hex.EncodeToString(h[:])), ttl: o.TTL, quota: o.Quota, maxBytes: o.MaxBytes, now: o.Now}, nil
}
func (s *Store) lock(ctx context.Context) (func(), error) {
	if e := os.MkdirAll(s.dir, 0700); e != nil {
		return nil, errors.New("cannot create private result store")
	}
	info, e := os.Lstat(s.dir)
	if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("invalid result store directory")
	}
	if e = outputs.Private(s.dir, true); e != nil {
		return nil, errors.New("cannot protect result store")
	}
	lockPath := filepath.Join(s.dir, ".lock")
	if info, e := os.Lstat(lockPath); e == nil && !info.Mode().IsRegular() {
		return nil, errors.New("invalid result store lock")
	}
	lock := flock.New(lockPath)
	ok, e := lock.TryLockContext(ctx, 20*time.Millisecond)
	if e != nil || !ok {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot lock result store")
	}
	return func() { _ = lock.Unlock(); _ = lock.Close() }, nil
}
func payloadValid(raw []byte) bool {
	var e struct {
		OK    *bool  `json:"ok"`
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	return json.Unmarshal(raw, &e) == nil && e.OK != nil && (*e.OK || (e.Error != "" && e.Code != ""))
}
func (s *Store) read(ref string, loadPayload bool) (record, error) {
	var r record
	path := filepath.Join(s.dir, ref+".json")
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return r, ErrNotFound
	}
	if e != nil || !info.Mode().IsRegular() {
		return r, ErrCorrupt
	}
	f, e := os.Open(path)
	if e != nil {
		return r, ErrCorrupt
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 4096)
	b, e := reader.ReadSlice('\n')
	if e != nil {
		return r, ErrCorrupt
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || d.Decode(new(any)) != io.EOF {
		return r, ErrCorrupt
	}
	if r.Version != 1 || r.Ref != ref || r.Bytes < 1 || r.Bytes > 1<<30 || info.Size() != int64(len(b))+r.Bytes || len(r.SHA256) != 64 || r.Created.IsZero() || !r.Expires.After(r.Created) || r.Expires.Sub(r.Created) > 7*24*time.Hour || r.Created.After(s.now().Add(time.Minute)) {
		return record{}, ErrCorrupt
	}
	if _, e = hex.DecodeString(r.SHA256); e != nil {
		return record{}, ErrCorrupt
	}
	if !loadPayload {
		return r, nil
	}
	if r.Bytes > s.maxBytes {
		return record{}, ErrTooLarge
	}
	r.Payload, e = io.ReadAll(io.LimitReader(reader, r.Bytes+1))
	if e != nil || int64(len(r.Payload)) != r.Bytes {
		return record{}, ErrCorrupt
	}
	sum := sha256.Sum256(r.Payload)
	if r.SHA256 != hex.EncodeToString(sum[:]) || !payloadValid(r.Payload) {
		return record{}, ErrCorrupt
	}
	return r, nil
}

// scan counts corrupt records against quota; they are never treated as free.
func (s *Store) scan() (ListResult, int64, int, error) {
	out := ListResult{Items: []Metadata{}}
	var used int64
	count := 0
	f, e := os.Open(s.dir)
	if e != nil {
		return out, 0, 0, e
	}
	names, e := f.Readdirnames(8193)
	_ = f.Close()
	if e != nil && e != io.EOF {
		return out, 0, 0, e
	}
	if len(names) > 8192 {
		return out, 0, 0, ErrQuota
	}
	for _, name := range names {
		if name == ".lock" {
			continue
		}
		info, e := os.Lstat(filepath.Join(s.dir, name))
		if e != nil {
			return out, 0, 0, e
		}
		count++
		used += info.Size()
		if !info.Mode().IsRegular() {
			return out, 0, 0, ErrCorrupt
		}
		if filepath.Ext(name) != ".json" || len(name) < 5 || !validRef.MatchString(name[:len(name)-5]) {
			out.UnmanagedBytes += info.Size()
			continue
		}
		ref := name[:len(name)-5]
		r, e := s.read(ref, false)
		if e != nil {
			out.CorruptRefs = append(out.CorruptRefs, ref)
			continue
		}
		if !r.Expires.After(s.now()) {
			if e = os.Remove(filepath.Join(s.dir, name)); e != nil {
				return out, 0, 0, e
			}
			count--
			used -= info.Size()
			continue
		}
		out.Items = append(out.Items, r.Metadata)
	}
	sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].Ref < out.Items[j].Ref })
	sort.Strings(out.CorruptRefs)
	return out, used, count, nil
}
func (s *Store) Put(ctx context.Context, payload []byte) (Metadata, error) {
	if int64(len(payload)) > s.maxBytes || !payloadValid(payload) {
		return Metadata{}, errors.New("result exceeds max-bytes or is not an envelope")
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return Metadata{}, e
	}
	defer unlock()
	listed, used, count, e := s.scan()
	if e != nil {
		return Metadata{}, e
	}
	if len(listed.CorruptRefs) > 0 {
		return Metadata{}, ErrCorrupt
	}
	var nonce [16]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return Metadata{}, errors.New("cannot generate result handle")
	}
	now := s.now().UTC()
	m := Metadata{Ref: "result_" + hex.EncodeToString(nonce[:]), Bytes: int64(len(payload)), Created: now, Expires: now.Add(s.ttl)}
	sum := sha256.Sum256(payload)
	raw, e := json.Marshal(record{Version: 1, Metadata: m, SHA256: hex.EncodeToString(sum[:]), Payload: payload})
	if e != nil {
		return Metadata{}, e
	}
	raw = append(append(raw, '\n'), payload...)
	if count >= 4096 || int64(len(raw)) > s.quota-used {
		return Metadata{}, ErrQuota
	}
	if e = outputs.WriteFile(filepath.Join(s.dir, m.Ref+".json"), raw, false); e != nil {
		return Metadata{}, errors.New("cannot publish stored result")
	}
	return m, nil
}

// Probe verifies known metadata/quota and private write readiness before an
// invocation. The result's future size and concurrent disk failures remain
// unknowable until publication, which is never grounds to replay a mutation.
func (s *Store) Probe(ctx context.Context) error {
	unlock, e := s.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	listed, used, count, e := s.scan()
	if e != nil {
		return e
	}
	if len(listed.CorruptRefs) > 0 {
		return ErrCorrupt
	}
	if used >= s.quota || count >= 4096 {
		return ErrQuota
	}
	now := s.now().UTC()
	minimum, _ := json.Marshal(record{Version: 1, Metadata: Metadata{Ref: "result_00000000000000000000000000000000", Bytes: 11, Created: now, Expires: now.Add(s.ttl)}, SHA256: "0000000000000000000000000000000000000000000000000000000000000000"})
	if int64(len(minimum)+1+11) > s.quota-used {
		return ErrQuota
	}
	f, e := os.CreateTemp(s.dir, ".probe-*")
	if e != nil {
		return errors.New("result store is not writable")
	}
	defer os.Remove(f.Name())
	if e = outputs.Private(f.Name(), false); e == nil {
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
		return errors.New("cannot stage private stored result")
	}
	return nil
}
func (s *Store) Get(ctx context.Context, ref string) ([]byte, error) {
	if !validRef.MatchString(ref) {
		return nil, ErrNotFound
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return nil, e
	}
	defer unlock()
	r, e := s.read(ref, false)
	if e != nil {
		return nil, e
	}
	if !r.Expires.After(s.now()) {
		_ = os.Remove(filepath.Join(s.dir, ref+".json"))
		return nil, ErrNotFound
	}
	r, e = s.read(ref, true)
	if e != nil {
		return nil, e
	}
	return bytes.Clone(r.Payload), nil
}
func (s *Store) List(ctx context.Context) (ListResult, error) {
	unlock, e := s.lock(ctx)
	if e != nil {
		return ListResult{}, e
	}
	defer unlock()
	out, _, _, e := s.scan()
	return out, e
}
func (s *Store) Delete(ctx context.Context, ref string) error {
	if !validRef.MatchString(ref) {
		return ErrNotFound
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	e = os.Remove(filepath.Join(s.dir, ref+".json"))
	if os.IsNotExist(e) {
		return ErrNotFound
	}
	return e
}
