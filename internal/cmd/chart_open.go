package cmd

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/api"
	"github.com/marketcalls/openalgo-cli/internal/cmdutil"
	"github.com/marketcalls/openalgo-cli/internal/config"
	"github.com/spf13/cobra"
)

var chartOpenCmd = &cobra.Command{
	Use:   "open",
	Short: "Open a symbol's chart in the browser",
	Long: `Open the OpenAlgo chart page for a symbol in the default browser and print its
URL. No API key is needed, and the key is never part of the URL; the page asks
you to log in to OpenAlgo if you are not.

With --no-browser the URL is only printed. If no browser can be started, the
URL is still printed and the command succeeds.`,
	Example: `  openalgo chart open --symbol SBIN --exchange NSE
  openalgo chart open --symbol NIFTY --exchange NSE_INDEX --no-browser`,
	Args:        cobra.NoArgs,
	Annotations: map[string]string{"no-auth": boolTrue},
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireFlags(cmd, api.GetQuotesOp); err != nil {
			return err
		}
		exchange := cmdutil.Str(cmd, "exchange")
		for _, f := range api.GetQuotesOp.Flags {
			if f.Name == "exchange" {
				exchange = cmdutil.CanonicalEnum(exchange, f.Completions)
			}
		}

		// OPENALGO_HOST is ignored without a key so that a stored key never
		// goes to another server. With no key at all there is nothing to
		// protect, and the user means this server.
		host := cfg.Host
		if env := os.Getenv("OPENALGO_HOST"); env != "" && !cfg.HasCredentials() {
			host = config.NormalizeHost(env)
		}
		link := chartURL(host, cmdutil.Str(cmd, "symbol"), exchange)
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), link); err != nil {
			return err
		}
		if cmdutil.Bool(cmd, "no-browser") {
			return nil
		}
		if err := openBrowser(link); err != nil && !quietFlag {
			fmt.Fprintf(cmd.ErrOrStderr(), "Note: could not open a browser (%v). Open the URL yourself.\n", err)
		}
		return nil
	},
}

func init() {
	// The same --symbol and --exchange as `data quote`.
	cmdutil.RegisterFlags(chartOpenCmd, api.GetQuotesOp.Flags, "", nil)
	chartOpenCmd.Flags().Bool("no-browser", false, "Only print the URL")
	chartCmd.AddCommand(chartOpenCmd)
}

// chartURL is the OpenAlgo chart page for a symbol. host is the server root,
// without /api/v1.
func chartURL(host, symbol, exchange string) string {
	return host + "/trading?symbol=" + url.QueryEscape(symbol) + "&exchange=" + url.QueryEscape(exchange)
}

// openBrowser opens a URL in the default browser. Swapped out by tests.
var openBrowser = func(link string) error {
	c := browserCommand(runtime.GOOS, link)
	return startProgram(2*time.Second, c[0], c[1:]...)
}

// browserCommand is the program that opens a URL on each OS, and its
// arguments.
func browserCommand(goos, link string) []string {
	switch goos {
	case "darwin":
		return []string{"open", link}
	case goosWindows:
		// Not `cmd /c start`: cmd.exe treats the & in the URL as the end
		// of the command.
		return []string{"rundll32", "url.dll,FileProtocolHandler", link}
	default:
		return []string{"xdg-open", link}
	}
}

// startProgram starts a program and reports an error if it cannot start or
// fails within wait. One that is still running by then is taken to be the
// browser itself and is left alone.
func startProgram(wait time.Duration, name string, args ...string) error {
	c := exec.Command(name, args...)
	apart(c)
	if err := c.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	case <-time.After(wait):
	}
	return nil
}
