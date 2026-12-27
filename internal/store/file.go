package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/config"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

const (
	tempSuffix = ".tmp"
	// settingsWait is how long a change of the settings waits for another terminal that
	// is writing them, which takes some milliseconds. It is less than an order waits for
	// the disk, because one goroutine writes both.
	settingsWait = 150 * time.Millisecond
	// longestRepeat is more than any keyboard takes to repeat a held key.
	longestRepeat = time.Minute
)

var errSettingsBusy = errors.New("another terminal is writing the settings")

// fileStore keeps these files in one folder:
//
//	<account>.lock                  the lock, with the Holder inside; never removed
//	<account>-live.json             a State
//	<account>-sandbox.json          a State
//	<account>-live.damaged-*.json   a State that could not be read
//	<account>-settings.json         Settings
//	<account>-settings.lock         held while a terminal changes them; never removed
//	key-timing-<terminal>.json      a KeyTiming, for all accounts
type fileStore struct {
	dir     string
	account string
	holder  *Holder

	// mu lets one goroutine at a time use the state files and the lock file.
	mu   sync.Mutex
	lock *os.File // nil when this terminal does not hold the account
	// kept holds the modes whose file on disk may be replaced: what is in it was
	// read, or a copy was made.
	kept map[trade.Mode]bool

	// settings lets one goroutine at a time change the settings. It is separate,
	// so that a change of settings never holds up an order.
	settings sync.Mutex

	// step is called between the parts of a write. Tests fail or die there.
	step func(at string) error
}

// Open opens the saved state of one account and tries to take its lock. When
// another terminal holds it, Open succeeds and HeldBy is not nil. It fails when
// the folder cannot be used, since stops could then not be saved.
func Open(dir, account string) (Store, error) {
	if account == "" || account == "." || account == ".." || strings.ContainsAny(account, `/\:`) {
		return nil, fmt.Errorf("%q cannot be the name of an account", account)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &fileStore{dir: dir, account: account, kept: map[trade.Mode]bool{}, step: func(string) error { return nil }}
	lock, err := os.OpenFile(s.path(".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	locked, err := tryLock(lock)
	if err == nil && !locked {
		time.Sleep(lookTime) // it may only be another terminal that looks
		locked, err = tryLock(lock)
	}
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("cannot lock %s: %w", lock.Name(), err)
	}
	if !locked {
		_ = lock.Close()
		s.holder = readHolder(lock.Name())
		return s, nil
	}
	s.lock = lock
	writeHolder(lock)
	s.removeTemporary()
	return s, nil
}

// AccountID returns a short hash that names an account in file names. A server
// on this computer has the same id under each of its usual names; under any other
// second name a server is a different account.
func AccountID(host, apiKey string) string {
	host = strings.ToLower(config.NormalizeHost(host))
	if u, err := url.Parse(host); err == nil {
		name, port := u.Hostname(), u.Port()
		if ip := net.ParseIP(name); ip != nil && ip.IsLoopback() {
			name = "localhost"
		}
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		host = u.Scheme + "://" + net.JoinHostPort(name, port) + u.Path
	}
	sum := sha256.Sum256([]byte(host + "\n" + apiKey))
	return hex.EncodeToString(sum[:8])
}

func (s *fileStore) HeldBy() *Holder { return s.holder }

// lookTime is much longer than LookAgain holds the lock.
const lookTime = 50 * time.Millisecond

// LookAgain takes the lock for a moment, which only works when nobody has it.
func (s *fileStore) LookAgain() *Holder {
	if s.holder == nil {
		return nil
	}
	lock, err := os.OpenFile(s.path(".lock"), os.O_RDWR, 0o600)
	if err != nil {
		return s.holder // nothing shows that it has ended
	}
	free, err := tryLock(lock)
	_ = release(lock)
	switch {
	case err != nil:
		return s.holder
	case free:
		return nil
	}
	return readHolder(lock.Name())
}

func (s *fileStore) Load(mode trade.Mode) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(mode)
}

func (s *fileStore) load(mode trade.Mode) (State, error) {
	path, err := s.statePath(mode)
	if err != nil {
		return State{}, err
	}
	state, err := readState(path, mode)
	if err == nil {
		s.kept[mode] = true
		return state, nil
	}
	damaged := &DamagedError{Path: path, Err: err}
	if s.lock != nil {
		damaged.Copy, err = s.keep(path)
		s.kept[mode] = err == nil
		if err != nil {
			damaged.Err = fmt.Errorf("%w; no copy could be made: %w", damaged.Err, err)
		}
	}
	return State{Mode: mode}, damaged
}

func readState(path string, mode trade.Mode) (State, error) {
	data, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return State{Mode: mode}, nil
	}
	if err != nil {
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return State{}, err
	}
	switch {
	case state.Version > Version:
		return State{}, fmt.Errorf("a newer version of this program wrote it (format %d)", state.Version)
	case state.Version < 1:
		return State{}, errors.New("it has no format number")
	case state.Mode != mode:
		return State{}, fmt.Errorf("it is for the mode %q", state.Mode)
	}
	if state.Day != nil {
		if err := state.Day.Limit.validate(); err != nil {
			return State{}, err
		}
	}
	return state, nil
}

// keep gives a damaged file a second name, under which it stays when the first is
// replaced. That needs no space and no permission to read. Where the file system
// cannot do it, keep writes a copy. The name comes from the time of the file, so
// a file is kept once however often it is read.
func (s *fileStore) keep(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	name := strings.TrimSuffix(path, ".json") + ".damaged-" + info.ModTime().UTC().Format("20060102T150405.000000000") + ".json"
	if err := os.Link(path, name); err == nil || errors.Is(err, fs.ErrExist) {
		return name, nil
	}
	data, err := readFile(path)
	if err == nil {
		err = s.replace(name, data)
	}
	if err != nil {
		return "", err
	}
	return name, nil
}

func (s *fileStore) Save(state State) error {
	path, err := s.statePath(state.Mode)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder != nil {
		return ErrReadOnly
	}
	if s.lock == nil {
		return fmt.Errorf("save %s: %w", path, fs.ErrClosed)
	}
	if !s.kept[state.Mode] {
		if _, err := s.load(state.Mode); !s.kept[state.Mode] {
			return err
		}
	}
	state.Version, state.SavedAt = Version, time.Now().UTC()
	return s.write(path, state)
}

func (s *fileStore) Settings() Settings {
	data, err := readFile(s.path("-settings.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return Settings{}
	}
	// The cap is read by itself, so that a wrong one does not cost the rest.
	var saved struct {
		Settings
		EntryCap json.RawMessage `json:"entry_cap"`
	}
	if err != nil || json.Unmarshal(data, &saved) != nil {
		return Settings{CapUnread: true}
	}
	settings := saved.Settings
	var limit market.Offset
	if len(saved.EntryCap) > 0 && json.Unmarshal(saved.EntryCap, &limit) != nil || limit.IsSet() && limit.ValidateCap() != nil {
		settings.CapUnread = true
		return settings
	}
	settings.EntryCap, settings.CapUnread = limit, settings.CapUnread && !limit.IsSet()
	return settings
}

func (s *fileStore) UpdateSettings(change func(*Settings)) error {
	s.settings.Lock()
	defer s.settings.Unlock()
	lock, err := s.lockSettings()
	if err != nil {
		return err
	}
	defer func() { _ = release(lock) }()
	settings := s.Settings()
	change(&settings)
	return s.write(s.path("-settings.json"), settings)
}

// lockSettings keeps other terminals from changing the settings, whichever of them
// holds the account.
func (s *fileStore) lockSettings() (*os.File, error) {
	lock, err := os.OpenFile(s.path("-settings.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for until := time.Now().Add(settingsWait); ; time.Sleep(5 * time.Millisecond) {
		locked, err := tryLock(lock)
		if locked {
			return lock, nil
		}
		if err == nil && time.Now().After(until) {
			err = errSettingsBusy
		}
		if err != nil {
			_ = lock.Close()
			return nil, err
		}
	}
}

// savedTiming is a KeyTiming in its file, with the name for people who look.
type savedTiming struct {
	Terminal string `json:"terminal"`
	KeyTiming
}

func (s *fileStore) KeyTiming(terminal string) (KeyTiming, bool) {
	var saved savedTiming
	if !read(s.timingPath(terminal), &saved) || saved.Delay <= 0 || saved.Gap <= 0 || max(saved.Delay, saved.Gap) > longestRepeat {
		return KeyTiming{}, false
	}
	return saved.KeyTiming, true
}

func (s *fileStore) SaveKeyTiming(terminal string, timing KeyTiming) error {
	return s.write(s.timingPath(terminal), savedTiming{terminal, timing})
}

func (s *fileStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	lock := s.lock
	s.lock = nil
	return errors.Join(lock.Truncate(0), release(lock))
}

// release gives a lock back and closes its file. Closing alone would do that too, but
// Windows may take a moment for it, and on other systems a program that is just being
// started holds a copy of the file.
func release(lock *os.File) error { return errors.Join(unlock(lock), lock.Close()) }

func (s *fileStore) path(rest string) string { return filepath.Join(s.dir, s.account+rest) }

func (s *fileStore) statePath(mode trade.Mode) (string, error) {
	if mode != trade.ModeLive && mode != trade.ModeSandbox {
		return "", fmt.Errorf("there is no saved state for the mode %q", mode)
	}
	return s.path("-" + string(mode) + ".json"), nil
}

// timingPath hashes the name, which comes from the terminal and may hold anything.
func (s *fileStore) timingPath(terminal string) string {
	sum := sha256.Sum256([]byte(terminal))
	return filepath.Join(s.dir, "key-timing-"+hex.EncodeToString(sum[:8])+".json")
}

// read reports whether a file was there and could be understood.
func read(path string, into any) bool {
	data, err := readFile(path)
	return err == nil && json.Unmarshal(data, into) == nil
}

// readFile returns the content of a file that another terminal may be replacing.
func readFile(path string) (data []byte, err error) {
	err = insist(busy, func() error {
		data, err = os.ReadFile(path)
		return err
	})
	return data, err
}

// insist does something again for a moment while the file is busy.
func insist(busy func(error) bool, do func() error) error {
	for wait := time.Millisecond; ; wait *= 2 {
		err := do()
		if err == nil || !busy(err) || wait > 200*time.Millisecond {
			return err
		}
		time.Sleep(wait)
	}
}

func (s *fileStore) write(path string, content any) error {
	data, err := json.MarshalIndent(content, "", "  ")
	if err != nil {
		return err
	}
	return s.replace(path, append(data, '\n'))
}

// replace gives a file new content and returns when that is on disk. If it fails
// before the end, the old content stays.
func (s *fileStore) replace(path string, data []byte) (err error) {
	f, err := os.CreateTemp(s.dir, filepath.Base(path)+".*"+tempSuffix) // with permissions 0600
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := s.step("written"); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := s.step("synced"); err != nil {
		return err
	}
	if err := insist(busy, func() error { return os.Rename(f.Name(), path) }); err != nil {
		return err
	}
	if err := s.step("renamed"); err != nil {
		return err
	}
	return syncDir(s.dir)
}

// removeTemporary removes what a terminal that died while saving a state left
// behind. Only the terminal that holds the account may do this.
func (s *fileStore) removeTemporary() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		prefix := s.account + "-" + string(mode) + "."
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), tempSuffix) {
				_ = os.Remove(filepath.Join(s.dir, e.Name()))
			}
		}
	}
}

// writeHolder says in the lock file who holds it. The lock counts even when this
// fails; another terminal then cannot say who it is.
func writeHolder(lock *os.File) {
	data, err := json.Marshal(Holder{PID: os.Getpid(), StartedAt: time.Now().UTC()})
	if err == nil && lock.Truncate(0) == nil {
		_, _ = lock.WriteAt(data, 0)
	}
}

func readHolder(path string) *Holder {
	var holder Holder
	if !read(path, &holder) {
		return &Holder{}
	}
	return &holder
}
