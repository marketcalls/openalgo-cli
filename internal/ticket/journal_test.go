package ticket

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func entries() []Entry {
	return []Entry{
		{
			Mode: trade.ModeLive, SentAt: time.Date(2026, 12, 24, 9, 30, 5, 0, time.UTC), Line: "BUY 130 " + contract.Symbol + " at 99.50",
			Orders: []Sought{{Ref: contract, Side: trade.Buy, Product: market.ProductNRML, Quantity: d("130")}}, Seen: []string{"11"}, Blind: true, Astray: true,
		},
		{Mode: trade.ModeSandbox, SentAt: time.Date(2026, 12, 24, 9, 31, 0, 0, time.UTC), Line: "cancel order 11"},
	}
}

func openJournal(t *testing.T) (Journal, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "terminal", "account-orders.json")
	journal, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	return journal, path
}

func TestJournalKeepsEntries(t *testing.T) {
	journal, path := openJournal(t)
	if got, err := journal.Load(); err != nil || len(got) != 0 {
		t.Fatalf("a new journal has %v, %v", got, err)
	}
	for _, want := range [][]Entry{entries(), entries()[:1], nil} {
		if err := journal.Save(want); err != nil {
			t.Fatal(err)
		}
		again, err := OpenJournal(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := again.Load()
		if err != nil || len(got) != len(want) {
			t.Fatalf("got %v, %v", got, err)
		}
		for i := range want {
			for j := range want[i].Orders {
				if !got[i].Orders[j].Quantity.Equal(want[i].Orders[j].Quantity) {
					t.Errorf("quantity %s", got[i].Orders[j].Quantity)
				}
				got[i].Orders[j].Quantity = want[i].Orders[j].Quantity
			}
			if !reflect.DeepEqual(got[i], want[i]) {
				t.Errorf("entry %d: got %+v, want %+v", i, got[i], want[i])
			}
		}
	}
}

func TestJournalIsOnlyForTheUser(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permissions work in another way there")
	}
	journal, path := openJournal(t)
	if err := journal.Save(entries()); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", name, info.Mode(), err)
		}
	}
}

func TestJournalMovesADamagedFileAside(t *testing.T) {
	for name, content := range map[string]string{
		"half a file":   `{"version":1,"entries":[{"mode":"live"`,
		"not JSON":      "hello",
		"empty":         "",
		"a newer one":   `{"version":2,"entries":[]}`,
		"no version":    `{"entries":[]}`,
		"another shape": `[1,2]`,
	} {
		t.Run(name, func(t *testing.T) {
			journal, path := openJournal(t)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := journal.Load()
			if err == nil || len(got) != 0 {
				t.Fatalf("got %v, %v", got, err)
			}
			kept, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*damaged*"))
			if len(kept) != 1 || !strings.Contains(err.Error(), filepath.Base(kept[0])) {
				t.Fatalf("kept %v, and the error is %q", kept, err)
			}
			if old, _ := os.ReadFile(kept[0]); string(old) != content {
				t.Errorf("the kept file has %q", old)
			}
			if err := journal.Save(entries()); err != nil {
				t.Errorf("nothing can be saved afterwards: %v", err)
			}
			if got, err := journal.Load(); err != nil || len(got) != 2 {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
}

// A write that fails leaves the old list, and no rubbish.
func TestJournalSurvivesAFailedWrite(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a folder cannot be made read-only here")
	}
	journal, path := openJournal(t)
	if err := journal.Save(entries()); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Dir(path)
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	err := journal.Save(nil)
	if chmod := os.Chmod(folder, 0o700); chmod != nil {
		t.Fatal(chmod)
	}
	if err == nil {
		t.Fatal("the failed write was not reported")
	}
	if got, err := journal.Load(); err != nil || len(got) != 2 {
		t.Errorf("got %v, %v", got, err)
	}
	if files, _ := filepath.Glob(filepath.Join(folder, "*.tmp")); len(files) != 0 {
		t.Errorf("files left: %v", files)
	}
}

// A list that was damaged after the start is not thrown away either.
func TestJournalSaveKeepsADamagedFile(t *testing.T) {
	journal, path := openJournal(t)
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := journal.Save(entries()); err != nil {
		t.Fatal(err)
	}
	if kept, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*damaged*")); len(kept) != 1 {
		t.Errorf("kept %v", kept)
	}
}

func TestOpenJournalFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJournal(filepath.Join(file, "orders.json")); err == nil {
		t.Error("a journal inside a file was opened")
	}
}
