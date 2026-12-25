package ticket

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/marketcalls/openalgo-cli/internal/savefile"
)

// journalVersion is the format of the file.
const journalVersion = 1

type journalFile struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

type fileJournal struct{ path string }

// OpenJournal returns the journal in a file that only the user can read. It makes
// the folder when it is not there.
func OpenJournal(path string) (Journal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return fileJournal{path}, nil
}

func (j fileJournal) Load() ([]Entry, error) {
	data, err := savefile.Read(j.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries, damage := readEntries(data)
	if damage == nil {
		return entries, nil
	}
	kept, err := savefile.Keep(j.path)
	if err != nil {
		return nil, fmt.Errorf("%w; no copy could be made: %w", damage, err)
	}
	if err := j.Save(nil); err != nil {
		return nil, fmt.Errorf("%w; it is kept as %s: %w", damage, kept, err)
	}
	return nil, fmt.Errorf("%w; it is kept as %s", damage, kept)
}

func readEntries(data []byte) ([]Entry, error) {
	var file journalFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, err
	}
	switch {
	case file.Version > journalVersion:
		return nil, errors.New("a newer version of this program wrote it")
	case file.Version < 1:
		return nil, errors.New("it has no format number")
	}
	return file.Entries, nil
}

func (j fileJournal) Save(entries []Entry) error {
	if entries == nil {
		entries = []Entry{}
	}
	data, err := json.MarshalIndent(journalFile{journalVersion, entries}, "", "  ")
	if err != nil {
		return err
	}
	return savefile.Change(j.path, func(old []byte) ([]byte, error) {
		if _, damage := readEntries(old); old != nil && damage != nil {
			if _, err := savefile.Keep(j.path); err != nil {
				return nil, err
			}
		}
		return append(data, '\n'), nil
	})
}
