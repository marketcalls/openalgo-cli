package cmd

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/config"
)

// No test may open a real browser. Tests that expect one to be opened swap
// in their own function.
func init() {
	openBrowser = func(string) error { return errors.New("no browser in tests") }
}

// recordBrowser makes openBrowser record the URLs it is given and return err.
func recordBrowser(t *testing.T, err error) *[]string {
	t.Helper()
	var opened []string
	old := openBrowser
	openBrowser = func(url string) error {
		opened = append(opened, url)
		return err
	}
	t.Cleanup(func() { openBrowser = old })
	return &opened
}

func TestChartURL(t *testing.T) {
	cases := []struct{ host, symbol, exchange, want string }{
		{"http://127.0.0.1:5000", "SBIN", "NSE", "http://127.0.0.1:5000/trading?symbol=SBIN&exchange=NSE"},
		{"https://openalgo.example.com", "M&M", "NSE", "https://openalgo.example.com/trading?symbol=M%26M&exchange=NSE"},
		{"https://openalgo.example.com/algo", "NIFTY 50", "NSE_INDEX", "https://openalgo.example.com/algo/trading?symbol=NIFTY+50&exchange=NSE_INDEX"},
	}
	for _, c := range cases {
		if got := chartURL(c.host, c.symbol, c.exchange); got != c.want {
			t.Errorf("chartURL(%q, %q, %q) = %q, want %q", c.host, c.symbol, c.exchange, got, c.want)
		}
	}
}

func TestBrowserCommand(t *testing.T) {
	const url = "http://127.0.0.1:5000/trading?symbol=SBIN&exchange=NSE"
	cases := map[string][]string{
		"darwin":  {"open", url},
		"linux":   {"xdg-open", url},
		"freebsd": {"xdg-open", url},
		// Not through cmd.exe, which would cut the URL at the "&".
		"windows": {"rundll32", "url.dll,FileProtocolHandler", url},
	}
	for goos, want := range cases {
		if got := browserCommand(goos, url); !slices.Equal(got, want) {
			t.Errorf("browserCommand(%s) = %v, want %v", goos, got, want)
		}
	}
}

func TestStartProgram(t *testing.T) {
	if err := startProgram(5*time.Second, "openalgo-test-no-such-program"); err == nil {
		t.Error("a missing program should be an error")
	}
	// The test binary exits with a non-zero code on an unknown flag.
	if err := startProgram(30*time.Second, os.Args[0], "-no-such-flag"); err == nil {
		t.Error("a program that fails should be an error")
	}
	if err := startProgram(30*time.Second, os.Args[0], "-test.run=^$"); err != nil {
		t.Errorf("a program that succeeds should not be an error: %v", err)
	}
}

func TestChartOpen(t *testing.T) {
	const host = "https://openalgo.example.com"
	const url = host + "/trading?symbol=SBIN&exchange=NSE"

	t.Run("opens and prints the URL", func(t *testing.T) {
		isolateConfig(t)
		t.Setenv("OPENALGO_API_KEY", "chart-key")
		t.Setenv("OPENALGO_HOST", host+"/api/v1/")
		opened := recordBrowser(t, nil)
		out, errOut, err := runOperational(t, "chart", "open", "--symbol", "SBIN", "--exchange", "nse")
		if err != nil {
			t.Fatal(err)
		}
		if out != url+"\n" || errOut != "" {
			t.Errorf("stdout = %q, stderr = %q; want the URL and nothing else", out, errOut)
		}
		if !slices.Equal(*opened, []string{url}) {
			t.Errorf("opened %v, want %s once", *opened, url)
		}
	})

	t.Run("no key needed, --no-browser only prints", func(t *testing.T) {
		isolateConfig(t)
		opened := recordBrowser(t, nil)
		out, _, err := runOperational(t, "chart", "open", "--symbol", "SBIN", "--exchange", "NSE", "--no-browser")
		if err != nil {
			t.Fatal(err)
		}
		if out != "http://127.0.0.1:5000/trading?symbol=SBIN&exchange=NSE\n" {
			t.Errorf("stdout = %q", out)
		}
		if len(*opened) != 0 {
			t.Errorf("--no-browser opened %v", *opened)
		}
	})

	t.Run("OPENALGO_HOST without a key", func(t *testing.T) {
		isolateConfig(t)
		t.Setenv("OPENALGO_HOST", host+"/api/v1/")
		args := []string{"chart", "open", "--symbol", "SBIN", "--exchange", "NSE", "--no-browser"}
		if out := mustRun(t, args...); out != url+"\n" {
			t.Errorf("stdout = %q, want %s", out, url)
		}
		// With a stored key the host comes from the profile, as everywhere.
		if err := config.SaveProfile("default", &config.Profile{Host: "http://127.0.0.1:5001", APIKey: "chart-key"}); err != nil {
			t.Fatal(err)
		}
		if out := mustRun(t, args...); !strings.HasPrefix(out, "http://127.0.0.1:5001/trading?") {
			t.Errorf("stdout = %q, want the profile's host", out)
		}
	})

	t.Run("no browser is a note, not a failure", func(t *testing.T) {
		isolateConfig(t)
		recordBrowser(t, errors.New("no display"))
		out, errOut, err := runOperational(t, "chart", "open", "--symbol", "SBIN", "--exchange", "NSE")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(out, "/trading?symbol=SBIN&exchange=NSE\n") || !strings.Contains(errOut, "no display") {
			t.Errorf("stdout = %q, stderr = %q", out, errOut)
		}
		if _, errOut, _ := runOperational(t, "chart", "open", "--symbol", "SBIN", "--exchange", "NSE", "--quiet"); errOut != "" {
			t.Errorf("--quiet should suppress the note, got %q", errOut)
		}
	})

	t.Run("an unknown exchange is passed on", func(t *testing.T) {
		isolateConfig(t)
		out, _, err := runOperational(t, "chart", "open", "--symbol", "ABC", "--exchange", "NEWX", "--no-browser")
		if err != nil || !strings.HasSuffix(out, "?symbol=ABC&exchange=NEWX\n") {
			t.Errorf("stdout = %q, err = %v", out, err)
		}
	})

	t.Run("both flags are required", func(t *testing.T) {
		isolateConfig(t)
		opened := recordBrowser(t, nil)
		if _, _, err := runOperational(t, "chart", "open", "--symbol", "SBIN"); err == nil || !strings.Contains(err.Error(), "--exchange") {
			t.Errorf("err = %v, want --exchange required", err)
		}
		if len(*opened) != 0 {
			t.Errorf("opened %v", *opened)
		}
	})
}
