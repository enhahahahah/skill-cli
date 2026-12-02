package outputs

import (
	"errors"
	"os"
	"path/filepath"
)

// AtomicFile is a private same-directory staging file. The caller must Commit
// only after its bounded stream has fully completed; Abort never deletes target.
type AtomicFile struct {
	file              *os.File
	name, target      string
	overwrite, closed bool
}

func NewAtomicFile(path string, overwrite bool) (*AtomicFile, error) {
	if e := CheckFile(path, overwrite); e != nil {
		return nil, e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".skill-cli-transfer-*")
	if e != nil {
		return nil, errors.New("cannot stage private file")
	}
	stage := &AtomicFile{file: f, name: f.Name(), target: path, overwrite: overwrite}
	if e = Private(stage.name, false); e != nil {
		stage.Abort()
		return nil, errors.New("cannot protect staged file")
	}
	return stage, nil
}
func (s *AtomicFile) Write(b []byte) (int, error) {
	if s.closed {
		return 0, os.ErrClosed
	}
	return s.file.Write(b)
}
func (s *AtomicFile) Abort() {
	if !s.closed {
		_ = s.file.Close()
		s.closed = true
	}
	_ = os.Remove(s.name)
}
func (s *AtomicFile) Commit() error {
	if s.closed {
		return errors.New("staged file is closed")
	}
	e := s.file.Sync()
	ce := s.file.Close()
	s.closed = true
	if e == nil {
		e = ce
	}
	if e != nil {
		s.Abort()
		return errors.New("cannot finish staged file")
	}
	if e = CheckFile(s.target, s.overwrite); e != nil {
		s.Abort()
		return e
	}
	if s.overwrite {
		e = replace(s.name, s.target)
	} else {
		e = os.Link(s.name, s.target)
	}
	if e != nil {
		s.Abort()
		return errors.New("cannot atomically publish downloaded file; target may exist")
	}
	_ = os.Remove(s.name)
	return nil
}
