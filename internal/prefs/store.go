package prefs

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/savefile"
)

// saveDelay lets several changes in a row, such as moving through a list, become
// one write.
const saveDelay = 500 * time.Millisecond

type fileStore struct {
	path string
	// saving lets one save run at a time. It is taken before mu.
	saving sync.Mutex

	mu sync.Mutex
	// now is what Get returns, and saved is what it was at the last save. What is
	// behind their slices and maps never changes.
	now, saved Prefs
	timer      *time.Timer // nil when no save is planned
	// reading and writing are the two halves of Problem.
	reading, writing string
	// leave is true when the file must not be written.
	leave bool
}

// Open reads the preferences. A file that is not there gives Default. One that
// cannot be read is moved aside, Store.Problem says where, and Default is used, but
// with the privacy switch on: nobody knows what the file said about it. Open fails only
// when the folder cannot be made.
func Open(path string) (Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	s := &fileStore{path: path, now: Default()}
	data, err := savefile.Read(path)
	if !errors.Is(err, fs.ErrNotExist) {
		var lost []string
		if err == nil {
			s.now, lost, err = decode(data)
		}
		s.reading, s.leave = s.judge(lost, err)
	}
	s.saved = s.now
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errNewer) {
		s.now.Private = true
		s.reading += " Private figures are hidden until you show them."
		if !s.leave { // the next start does not find the file, and would show them
			s.timer = time.AfterFunc(saveDelay, func() { _ = s.save() })
		}
	}
	return s, nil
}

// judge says what is wrong with a file that was read, and keeps it under another
// name if so. leave is true when the file must not be written.
func (s *fileStore) judge(lost []string, err error) (problem string, leave bool) {
	name := filepath.Base(s.path)
	switch {
	case errors.Is(err, errNewer):
		return name + " was written by a newer version of this program. Changes made here are not saved.", true
	case err != nil:
		problem = fmt.Sprintf("%s could not be read (%s), so the settings begin anew.", name, savefile.Reason(err))
	case len(lost) > 0:
		problem = fmt.Sprintf("Some settings in %s could not be read and have their default (%s).", name, strings.Join(lost, ", "))
	default:
		return "", false
	}
	problem, kept := savefile.SetAside(s.path, problem, err != nil)
	return problem, !kept
}

func (s *fileStore) Get() Prefs {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

func (s *fileStore) Problem() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.reading + " " + s.writing)
}

func (s *fileStore) Update(change func(*Prefs) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.now.Clone()
	if err := change(&next); err != nil {
		return err
	}
	s.now = next
	if s.timer == nil {
		s.timer = time.AfterFunc(saveDelay, func() { _ = s.save() }) // Problem has the error
	}
	return nil
}

func (s *fileStore) Close() error { return s.save() }

// save writes the file if something has changed. The error is that of Problem.
func (s *fileStore) save() error {
	s.saving.Lock()
	defer s.saving.Unlock()
	s.mu.Lock()
	now, saved, leave := s.now, s.saved, s.leave
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.mu.Unlock()
	if bytes.Equal(encode(now), encode(saved)) {
		return nil
	}
	if leave {
		return errors.New(s.Problem())
	}

	merged, reading := now, ""
	err := savefile.Change(s.path, func(old []byte) ([]byte, error) {
		if old == nil {
			return encode(now), nil
		}
		theirs, lost, err := decode(old)
		if err == nil {
			merged = merge(saved, now, theirs)
		}
		if reading, leave = s.judge(lost, err); leave {
			return nil, errors.New(reading)
		}
		return encode(merged), nil
	})

	s.mu.Lock()
	defer s.mu.Unlock()
	s.leave = leave
	if reading != "" {
		s.reading = reading
	}
	s.writing = ""
	switch {
	case leave:
		return err
	case err != nil:
		s.writing = fmt.Sprintf("%s could not be saved: %s.", filepath.Base(s.path), savefile.Reason(err))
		return errors.New(s.writing)
	}
	// Only the watchlists of the other window come over. More may have changed here
	// in the meantime.
	lists := mergeLists(now.Watchlists, s.now.Watchlists, merged.Watchlists)
	s.saved, s.now = now.showing(merged.Watchlists), s.now.showing(lists)
	return nil
}

// showing returns p with other watchlists and the same one on screen.
func (p Prefs) showing(lists []Watchlist) Prefs {
	shown := p.List().Name
	p.Watchlists = lists
	p.Watchlist = max(find(lists, shown), 0)
	return p
}
