package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/fatih/color"
	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/config"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/terminal"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/marketcalls/openalgo-cli/internal/useragent"
	"github.com/shopspring/decimal"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var tuiCmd = &cobra.Command{
	Use:   "tui",
	Short: "Open the trading terminal on a full screen",
	Long: `Open a trading terminal on a full screen: watchlists, charts, market depth,
option chains, orders, positions, holdings, funds, standing orders, price alerts
and strategies, all with live prices.

Orders are real when OpenAlgo is in live mode. The screen says LIVE or SANDBOX
at all times. Every order is shown for review first, and only Enter sends it. No
click ever sends one. M switches the whole server between live and sandbox mode,
after a window that asks.

Press ? for all keys and : to search every command. h hides funds, profits and
quantities at once, for when somebody looks at the screen. T opens the color themes.

K opens the keyboard scalper, the program that openalgo scalp starts, with the
selected symbol. Its keys send orders at once, without a review. Those that open a
position have to be turned on first. Those that close always work: x and h close the
selected position or half of it, F6 closes all that was opened there, and F7 cancels
its orders. q there comes back to the terminal.

The terminal runs no stops: a position is protected only by an order you send,
such as SL, SL-M or a good-till-triggered one.

Price alerts work only while the terminal is open, and not while the scalper is.
Only one window on a computer trades an account: when openalgo scalp or another
terminal is open, this one only watches. This command needs a terminal of at least
80 by 24 and cannot be used in scripts.`,
	Example: `  openalgo tui
  openalgo tui --profile test`,
	Args:    cobra.NoArgs,
	GroupID: "trading",
	RunE:    runTUI,
}

func init() { rootCmd.AddCommand(tuiCmd) }

// runTUI shows the terminal, and for as long as the trader goes back and forth, the
// scalper and the terminal by turns. Each of them gives back everything before the other
// begins, the lock of the account included, so that never two of them can trade.
func runTUI(cmd *cobra.Command, _ []string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) || os.Getenv("TERM") == "dumb" {
		return errors.New("openalgo tui is a full-screen program for a person at a terminal; in scripts use the other commands, such as `openalgo order place` and `openalgo stream`")
	}
	signals, stopSignals := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSignals()
	out := &lastWords{w: cmd.ErrOrStderr()}
	between := &pause{file: os.Stdin}
	defer between.close()

	var begin terminalStart
	for {
		left, err := openTerminal(cmd, signals, stopSignals, begin, between)
		if err != nil || !left.Scalper {
			if !left.shown { // it says what is left on its screen, and there was none
				out.say(begin.words)
			}
			return err
		}
		if signals.Err() != nil {
			out.say(left.words)
			return nil
		}
		end, err := openScalper(signals, out, scalper{maxLots: engine.DefaultMaxLots, from: &left.Leaving, between: between, words: left.words, placed: left.placed})
		if end.over || signals.Err() != nil {
			out.say(end.words)
			return err
		}
		between.begin()
		left.release()
		begin = terminalStart{
			kept: left.Kept, lastKey: end.key, notices: slices.Concat(end.notices, left.notices), words: end.words, others: end.orders,
		}
		if err != nil {
			what := "HAS ENDED"
			if !end.shown {
				what = "DID NOT START"
			}
			begin.notices = slices.Insert(begin.notices, 0, scalperFailed(what, err))
			begin.words = err.Error() + "\n" + begin.words
		}
	}
}

// scalperFailed says why the terminal is back. The words of an error can have figures of
// the account in them.
func scalperFailed(what string, err error) terminal.Notice {
	return terminal.Notice{
		Level: ticket.LevelMustAccept, Text: "THE SCALPER " + what + ": " + err.Error(),
		Hidden: "THE SCALPER " + what + ". Show the figures to read why, and check your positions and orders.",
	}
}

// terminalStart is what a terminal begins with that follows the scalper. It is empty at
// the first start.
type terminalStart struct {
	kept    *terminal.Kept
	lastKey string
	notices []terminal.Notice
	words   string // the notices as text, for when no screen can show them
	// others are the orders that the scalper has sent.
	others map[trade.Mode][]string
}

// terminalEnd is how a terminal was left.
type terminalEnd struct {
	terminal.Leaving
	shown   bool              // there was a screen
	words   string            // what to say if no terminal follows any more
	notices []terminal.Notice // for the terminal that follows
	// placed are the orders that this terminal has placed.
	placed map[trade.Mode][]string
	// release ends the time in which a second signal ends the program at once. It is set
	// when the trader goes on to the scalper.
	release func() bool
}

// unsaved takes note of a file that could not be written while the trader goes on to the
// scalper, which does not need it.
func (e *terminalEnd) unsaved(what string, problem error) {
	what += " were not saved"
	e.words += what + ": " + problem.Error() + "\n"
	e.notices = append(e.notices, terminal.Notice{Level: ticket.LevelWarning, Text: what + ": " + problem.Error(), Hidden: what + "."})
}

// openTerminal runs the terminal until it is left, and gives back everything that it has
// used. When the trader goes on to the scalper, between begins as soon as the screen is
// closed.
func openTerminal(cmd *cobra.Command, signals context.Context, stopSignals func(), begin terminalStart, between *pause) (left terminalEnd, err error) {
	// The scalper and the terminal share one lock, so that only one of them trades.
	account := store.AccountID(cfg.Host, cfg.APIKey)
	state, err := openState(filepath.Join(config.Dir(), "scalp"))
	if err != nil {
		return left, fmt.Errorf("the lock of the account cannot be opened: %w", err)
	}
	defer func() { _ = state.Close() }()

	dir := filepath.Join(config.Dir(), "terminal")
	logs, err := openTUILog(dir)
	if err != nil {
		return left, fmt.Errorf("the log cannot be opened: %w", err)
	}
	defer func() { _ = logs.Close() }()
	log := slog.New(slog.NewTextHandler(withoutKey{logs, cfg.APIKey}, nil))

	settings, err := prefs.Open(filepath.Join(dir, "prefs.json"))
	if err != nil {
		return left, fmt.Errorf("the settings cannot be opened: %w", err)
	}
	defer func() {
		problem := settings.Close()
		if problem != nil && err == nil && left.Scalper {
			left.unsaved("The settings", problem)
			return
		}
		err = errors.Join(err, problem)
	}()

	agent := useragent.Build(client.Version)
	server := trade.New(trade.Config{BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Strategy: "openalgo-tui", UserAgent: agent})
	defer server.CloseIdle()
	pace := desk.NewPacer()
	feed := stream.Open(stream.SessionConfig{URL: cfg.WSURL, APIKey: cfg.APIKey, UserAgent: agent, Log: log})
	defer closeFeed(feed)

	journal, err := ticket.OpenJournal(filepath.Join(dir, account+"-orders.json"))
	if err != nil {
		return left, fmt.Errorf("the list of open orders cannot be opened: %w", err)
	}
	// The desk passes prices to the alerts, and the alerts ask the desk whether a
	// market is open. Neither does so before it runs.
	var book desk.Desk
	alerts := alert.Open(alert.Config{
		File: filepath.Join(dir, "alerts.json"), Notifier: server, Pace: pace, Deliver: state.HeldBy() == nil, Log: log,
		Username: func() string { return settings.Get().TelegramUser },
		Market:   func(exchange string) market.MarketState { return book.Snapshot().Markets[exchange] },
	})
	book = desk.New(desk.Config{
		Gateway: server, Records: server, Feed: feed, Pace: pace, Log: log,
		OnPrice: func(ref market.Ref, last decimal.Decimal, at time.Time) { alerts.Price(ref, last, at) },
	})
	tickets := ticket.New(ticket.Config{
		Server: server, Records: server, Desk: book, Pace: pace, Journal: journal, HeldBy: state.HeldBy(), Log: log,
		Modes: server, Others: begin.others,
	})

	screen, closeScreen := context.WithCancelCause(signals)
	defer closeScreen(nil)
	// In the order in which they end: the tickets need the others until the last
	// answer is there.
	var parts []*part
	for _, p := range []struct {
		name string
		run  func(context.Context) error
	}{{"the order desk", tickets.Run}, {alertsPart, alerts.Run}, {"the reading of the server", book.Run}} {
		parts = append(parts, startPart(p.name, p.run, closeScreen, log))
	}

	notices := begin.notices
	for _, text := range tuiNotices(state, log) {
		notices = append(notices, terminal.Notice{Level: ticket.LevelNote, Text: text})
	}
	if signals.Err() == nil { // or else it would show itself for a moment
		left.shown = true
		between.end()
		left.Leaving, err = terminal.Run(terminal.Config{
			Desk: book, Tickets: tickets, Alerts: alerts, Prefs: settings, Log: log, NoColor: color.NoColor,
			Notices: notices, Kept: begin.kept, LastKey: begin.lastKey,
			Done: screen.Done(), Env: os.Environ(), Input: os.Stdin, Output: os.Stdout,
		})
	}
	if err != nil {
		log.Error("the screen ended", "error", err)
	}
	leftAt := time.Now()
	if left.Scalper {
		between.begin()
		left.release = context.AfterFunc(signals, func() { between.close(); stopSignals() })
	} else {
		stopSignals() // from here on Ctrl+C ends the program at once
	}
	if state := tickets.Snapshot(); state.Waiting() && !left.Scalper {
		fmt.Fprintln(cmd.ErrOrStderr(), waitingText(state))
	}
	switching := tickets.Snapshot().Switch.Running()
	if switching {
		fmt.Fprintln(cmd.ErrOrStderr(), "Waiting for OpenAlgo to say which mode it is in. Ctrl+C ends this, and the switch goes on.")
	}
	for _, p := range parts {
		problem := p.end()
		if problem != nil && err == nil && left.Scalper && p.name == alertsPart {
			left.unsaved("The alerts", errors.Unwrap(problem))
			continue
		}
		err = errors.Join(err, problem)
	}
	var words strings.Builder
	sayOpenOrders(&words, tickets.Snapshot(), settings.Get().Private, leftAt)
	if switching {
		sayModeSwitch(&words, tickets.Snapshot().Switch)
	}
	left.words, left.placed = words.String()+left.words, tickets.Snapshot().Placed
	if !left.Scalper || err != nil {
		fmt.Fprint(cmd.ErrOrStderr(), left.words)
		left.words = ""
	}
	return left, err
}

// closeFeed ends the live prices. A server that takes a connection and then says nothing
// can hold that up for 15 seconds, in which there is no screen. So the rest of it goes on
// by itself after a moment. No order depends on it.
func closeFeed(feed stream.Session) {
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = feed.Close()
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
	}
}

// alertsPart is the one part whose end the scalper does not depend on: all that can be
// lost there is what was not saved.
const alertsPart = "the alerts"

// part is a piece of the program that runs beside the screen.
type part struct {
	name  string
	stop  context.CancelFunc
	ended chan error
}

// startPart runs a piece until end. When it ends by itself, the screen has nothing
// to show any more and is closed. A panic must still give the terminal back, and be
// written down.
func startPart(name string, run func(context.Context) error, closeScreen context.CancelCauseFunc, log *slog.Logger) *part {
	ctx, stop := context.WithCancel(context.Background())
	p := &part{name: name, stop: stop, ended: make(chan error, 1)}
	go func() {
		err := func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					log.Error(name+" failed", "reason", fmt.Sprint(r), "stack", string(debug.Stack()))
					err = fmt.Errorf("%v", r)
				}
			}()
			return run(ctx)
		}()
		if err == nil && ctx.Err() == nil {
			err = errors.New("it ended by itself")
		}
		if err != nil {
			err = fmt.Errorf("%s failed: %w; check your positions and orders at your broker", name, err)
			closeScreen(err)
		}
		p.ended <- err
	}()
	return p
}

// end stops a piece and waits for it. Each one limits what it waits for itself.
func (p *part) end() error {
	p.stop()
	return <-p.ended
}

// sayOpenOrders names the orders whose outcome is not known when the program ends, and says
// how a cancel all or a close all ended after the trader had left the screen, at leftAt.
func sayOpenOrders(w io.Writer, s *ticket.Snapshot, private bool, leftAt time.Time) {
	if private {
		s = s.Redacted()
	}
	for _, r := range s.Reports {
		switch what := terminal.WaitingFor(r); {
		case !r.State.Ended():
			fmt.Fprintf(w, "It is not known what became of: %s. Look at the order book at your broker. The next start looks for it again.\n", what)
		case r.Lines != nil && r.Result.EndedAt.After(leftAt):
			text := strings.ToUpper(what[:1]) + what[1:] + ": " + terminal.Flat(r.Text)
			switch {
			case r.State == ticket.Accepted:
			case r.Closes():
				text += " Look at your positions and orders."
			default:
				text += " Look at your orders."
			}
			fmt.Fprintln(w, text)
		}
	}
}

// tuiNotices is what the trader should know at the start.
func tuiNotices(state store.Store, log *slog.Logger) (notices []string) {
	if holder := state.HeldBy(); holder != nil {
		who := "Another window on this computer"
		if holder.PID != 0 {
			who += fmt.Sprintf(" (process %d, since %s)", holder.PID, holder.StartedAt.Local().Format("15:04"))
		}
		return []string{who + " trades this account. This one only watches: close the other and start again to trade here."}
	}
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		name := strings.ToUpper(string(mode))
		saved, err := state.Load(mode)
		if err != nil {
			log.Warn("the saved stops of the scalper", "mode", mode, "error", err)
			notices = append(notices, name+": the saved stops of openalgo scalp cannot be read. Start it to see why.")
			continue
		}
		if slices.ContainsFunc(saved.Positions, func(p store.Position) bool { return p.Stop != nil && p.Stop.Broker == nil }) {
			notices = append(notices, name+": openalgo scalp has saved stops. They do not run in here, only while openalgo scalp is open. K opens it.")
		}
	}
	return notices
}

// maxTUILog is the size at which a new log is started. The one before is kept.
const maxTUILog = 10 << 20

func openTUILog(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "tui.log")
	if info, err := os.Stat(path); err == nil && info.Size() > maxTUILog {
		_ = os.Rename(path, path+".old") // when this fails, the log just grows
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// waitingText says what the program still does after the screen has closed.
func waitingText(state *ticket.Snapshot) string {
	for _, r := range state.Reports {
		if r.Closes() && r.Running() {
			return "Closing the position that has begun. Its stop may be cancelled already, so Ctrl+C can leave it open without one."
		}
	}
	return "Waiting for the answer to an order. Ctrl+C ends this; the next start looks for the order again."
}
