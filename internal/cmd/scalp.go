package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/cmdutil"
	"github.com/marketcalls/openalgo-cli/internal/config"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/terminal"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/marketcalls/openalgo-cli/internal/tui"
	"github.com/marketcalls/openalgo-cli/internal/useragent"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var scalpCmd = &cobra.Command{
	Use:   "scalp",
	Short: "Trade from the keyboard on a full screen",
	Long: `Trade options, futures, stocks and crypto from the keyboard, on a full screen
with live prices, a chart, and stops that run by themselves.

Orders are real when OpenAlgo is in live mode. The screen says LIVE or SANDBOX
at all times. No key opens a position until you press a and then Enter. From then
on the arrow keys buy and sell at once, without a question. Esc turns that off, and
so does choosing another symbol. The keys that get you out always work at once: x
and h close the selected position or half of it, F6 closes all that was opened
here, and F7 cancels the orders placed here. Press ? for all keys.

Entries are market orders. With n, while scalping is off, they become limit orders
that fill at most a cap such as 2% beyond the best price. What has not filled after
2 seconds is cancelled. Closing, stops and targets always go to the market.

While scalping is off, T opens the color themes, and M or F8 switches the server
between LIVE and SANDBOX, after a question. It is a switch for every program that
uses the server.

Stops, targets and trailing stops run inside this program, and only while it is
open. They do not run after you close it, while the computer sleeps, or without
a connection. A stop set in the web scalper for the same contract runs as well,
so use only one of the two.

With l you set a loss limit of the day. When what you lost here reaches it, no
position is opened until the next day. It closes nothing by itself.

--sl, --target and --trail take 10 for points or 5% for percent. When you give
any of them, the ones you leave out are off. Without --symbol the last symbol
opens again.

Only one window on a computer trades an account: while openalgo tui or another
scalper is open, this one only watches. This command needs a terminal of at least
80 by 24 and cannot be used in scripts.`,
	Example: `  openalgo scalp
  openalgo scalp --symbol NIFTY --exchange NFO --lots 2 --sl 10 --target 20 --trail 5
  openalgo scalp --symbol RELIANCE --exchange NSE --product MIS --sl 0.5%
  openalgo scalp --symbol BTCUSDFUT --exchange CRYPTO --no-chart`,
	Args:    cobra.NoArgs,
	GroupID: "trading",
	RunE:    runScalp,
}

func init() {
	f := scalpCmd.Flags()
	f.String("symbol", "", "underlying with options (NIFTY) or an exact symbol (RELIANCE); use with --exchange")
	f.String("exchange", "", "exchange of --symbol, such as NFO, NSE, MCX or CRYPTO")
	f.String("expiry", "", "option expiry, such as 29DEC26 (default: the nearest)")
	f.Int("lots", 0, "lots for each key press (default: as last set with + and -, or 1)")
	f.String("product", "", "MIS, NRML or CNC (default: what fits the exchange)")
	f.String("sl", "", "stop for new positions: 10 points or 5%")
	f.String("target", "", "target for new positions: 20 points or 10%")
	f.String("trail", "", "trailing stop for new positions: 5 points or 2%")
	f.Int("max-lots", engine.DefaultMaxLots, "largest position in one contract, in lots")
	f.Bool("no-chart", false, "start without a chart (c shows it)")
	rootCmd.AddCommand(scalpCmd)
}

func runScalp(cmd *cobra.Command, _ []string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) || os.Getenv("TERM") == "dumb" {
		return errors.New("openalgo scalp is a full-screen program for a person at a terminal; in scripts use `openalgo order place` and `openalgo stream`")
	}
	start, err := scalpStart(cmd)
	if err != nil {
		return err
	}
	maxLots := cmdutil.Int(cmd, "max-lots")
	if maxLots < 1 {
		return errors.New("--max-lots must be at least 1")
	}

	out := &lastWords{w: cmd.ErrOrStderr()}
	_, err = openScalper(commandContext(cmd), out, scalper{start: start, maxLots: maxLots, hideChart: cmdutil.Bool(cmd, "no-chart")})
	return err
}

// commandContext is the context of a command, which is nil in some tests.
func commandContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// scalper is how to open the scalper.
type scalper struct {
	start     engine.Start
	maxLots   int
	hideChart bool
	// from is how the trading terminal was left for it, or nil when it was started by
	// itself. What was selected there then takes the place of start.
	from *terminal.Leaving
	// between is then the time without a screen. It is under way, ends when the screen
	// opens and begins again when that has closed.
	between *pause
	// words is what the terminal had to say when it was left.
	words string
	// placed are the orders that the terminal has placed.
	placed map[trade.Mode][]string
}

// scalperEnd is what the scalper leaves behind.
type scalperEnd struct {
	words   string                  // what was not written to the window yet: what is still open
	notices []terminal.Notice       // that of the scalper for the trading terminal
	key     string                  // the newest key, here or before
	orders  map[trade.Mode][]string // the numbers of the orders that it has sent
	shown   bool                    // there was a screen
	// over is true when no trading terminal may follow: the trader has ended everything,
	// the window is gone, or the engine may still be at work.
	over bool
}

// openScalper runs the scalper until it has ended, and gives back everything that it
// has used. out gets what the trader has to know before that.
func openScalper(parent context.Context, out *lastWords, o scalper) (end scalperEnd, err error) {
	end.words = o.words
	if o.from != nil {
		end.key = o.from.Key
	}
	dir := filepath.Join(config.Dir(), "scalp")
	state, err := openState(dir)
	if err != nil {
		return end, fmt.Errorf("the saved stops cannot be opened: %w", err)
	}
	defer func() { _ = state.Close() }()
	logs, err := openScalpLog(dir)
	if err != nil {
		return end, err
	}
	defer func() { _ = logs.Close() }()
	log := slog.New(slog.NewTextHandler(withoutKey{logs, cfg.APIKey}, nil))

	agent := useragent.Build(client.Version)
	feed := stream.Open(stream.SessionConfig{URL: cfg.WSURL, APIKey: cfg.APIKey, UserAgent: agent, Log: log})
	defer closeFeed(feed)

	gateway := trade.New(trade.Config{BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Strategy: "openalgo-scalp", UserAgent: agent})
	defer gateway.CloseIdle()
	note := ""
	if o.from != nil {
		o.start, note = scalpSelected(*o.from, state.Settings().Last)
		setApart(state, o.placed, log)
	}
	eng, err := engine.New(engine.Config{
		Gateway: gateway, Feed: feed, Store: state, Log: log,
		Start: o.start, MaxLots: o.maxLots, HideChart: o.hideChart,
	})
	if err != nil {
		return end, err
	}
	if o.from != nil { // some of these keys do something harmless in the terminal
		eng.Send(engine.Report{Text: "x, h, F6 and F7 close and cancel at once in here, also while scalping is off"})
	}
	if note != "" {
		eng.Send(engine.Report{Text: note})
	}

	if parent.Err() != nil { // or else it would show itself for a moment
		end.over = true
		return end, nil
	}
	ctx, stop := context.WithCancel(parent)
	defer stop()
	ran := make(chan error, 1)
	go func() {
		err := runEngine(ctx, eng, log)
		// No stop runs from here on, whatever becomes of the screen, so another terminal
		// may take the account over. A disk that hangs does not keep the last lines back.
		free := make(chan struct{})
		go func() {
			defer close(free)
			_ = state.Close()
		}()
		select {
		case <-free:
		case <-time.After(wordsWait):
		}
		ran <- err
	}()

	settings := filepath.Join(config.Dir(), "terminal", "prefs.json")
	saved, problem := prefs.Read(settings)
	if problem != "" { // only the colors depend on it
		eng.Send(engine.Report{Text: problem})
	}
	o.between.end()
	end.shown = true
	left, err := tui.Run(tui.Config{
		Engine: eng, Timings: state, Log: log, HideChart: o.hideChart, NoColor: color.NoColor,
		Prefs: saved, SaveTheme: func(name string) error { return prefs.SaveTheme(settings, name) },
		FromTerminal: o.from != nil, LastKey: end.key,
		OpenChart: func(ref market.Ref) error { return openBrowser(chartURL(cfg.Host, ref.Symbol, ref.Exchange)) },
		Env:       os.Environ(), Input: os.Stdin, Output: os.Stdout,
	})
	if left.Key != "" {
		end.key = left.Key
	}
	if end.over = left.Everything; !end.over {
		o.between.begin()
	}
	if err != nil {
		log.Error("the screen ended", "error", err)
		if errors.Is(err, tui.ErrClosed) {
			stop() // nobody can see or use it any more
			end.over = end.over || !errors.Is(err, tui.ErrNoAnswer)
			fmt.Fprintln(out, "Saving the stops and ending. This can take a few seconds.")
		} else {
			// The stops are worth more than the screen.
			eng.Send(engine.TurnOff{Reason: engine.OffByTrader})
			if o.from == nil || !quits(eng) {
				end.over = true
				fmt.Fprintf(out, "%v\nStops keep running without a screen while this window is open. Press Ctrl+C to end them.\n", err)
			}
		}
	}
	var words strings.Builder
	late := endScalp(ctx, &words, eng, ran)
	end.words, end.over = end.words+words.String(), end.over || errors.Is(late, errEngineLate)
	if o.from == nil || end.over || parent.Err() != nil {
		out.say(end.words) // now, because a disk that hangs would keep it back
		end.words = ""
	}
	last := eng.Snapshot()
	for _, left := range leftOvers(last) {
		end.notices = append(end.notices, left.notice)
	}
	end.orders = map[trade.Mode][]string{}
	for _, order := range last.Orders {
		if order.OrderID != "" {
			end.orders[order.Mode] = append(end.orders[order.Mode], order.OrderID)
		}
	}
	return end, errors.Join(err, late)
}

// quits asks an engine without a screen to end, and reports whether it does. It does not
// while a position has a stop: it then asks what to do about that, and nobody can answer.
func quits(eng engine.Engine) bool {
	eng.Send(engine.Quit{})
	patience := time.After(quitWait)
	for {
		select {
		case <-eng.Done():
			return true
		case <-eng.Changed():
			if len(eng.Snapshot().Questions) > 0 {
				return false
			}
		case <-patience:
			return false
		}
	}
}

// quitWait is more than the engine needs to end when nothing is open.
const quitWait = 5 * time.Second

// wordsWait is how long the terminal gets to take the last lines.
const wordsWait = time.Second

// lastWords writes to a terminal that may take nothing any more, such as that of a
// remote connection that has dropped. Writing to one does not return, so once a line
// took too long no other is tried.
type lastWords struct {
	w     io.Writer
	stuck bool
}

func (l *lastWords) Write(p []byte) (int, error) {
	if l.stuck {
		return 0, os.ErrDeadlineExceeded
	}
	text := bytes.Clone(p)
	written := make(chan error, 1)
	go func() {
		_, err := l.w.Write(text)
		written <- err
	}()
	select {
	case err := <-written:
		return len(p), err
	case <-time.After(wordsWait):
		l.stuck = true
		return 0, os.ErrDeadlineExceeded
	}
}

func (l *lastWords) say(text string) {
	if text != "" {
		_, _ = io.WriteString(l, text)
	}
}

// scalpStart reads what to open from the flags.
func scalpStart(cmd *cobra.Command) (start engine.Start, err error) {
	start = engine.Start{
		Symbol:   strings.ToUpper(strings.TrimSpace(cmdutil.Str(cmd, "symbol"))),
		Exchange: strings.ToUpper(strings.TrimSpace(cmdutil.Str(cmd, "exchange"))),
		Product:  market.Product(strings.ToUpper(strings.TrimSpace(cmdutil.Str(cmd, "product")))),
		Lots:     cmdutil.Int(cmd, "lots"),
	}
	if (start.Symbol == "") != (start.Exchange == "") {
		return start, errors.New("--symbol and --exchange belong together: --symbol NIFTY --exchange NFO")
	}
	if cmd.Flags().Changed("lots") && start.Lots < 1 {
		return start, errors.New("--lots must be at least 1")
	}
	if limit := cmdutil.Int(cmd, "max-lots"); start.Lots > limit {
		return start, fmt.Errorf("--lots %d is more than the limit of %d, which --max-lots sets", start.Lots, limit)
	}
	switch start.Product {
	case "", market.ProductMIS, market.ProductNRML, market.ProductCNC:
	default:
		return start, fmt.Errorf("--product must be MIS, NRML or CNC, got %q", start.Product)
	}
	if text := strings.TrimSpace(cmdutil.Str(cmd, "expiry")); text != "" {
		if start.Symbol == "" {
			return start, errors.New("--expiry needs --symbol and --exchange")
		}
		if start.Expiry, err = market.ParseExpiry(text); err != nil {
			return start, fmt.Errorf("--expiry: %w", err)
		}
	}

	var protection market.Protection
	for _, f := range []struct {
		name   string
		offset *market.Offset
	}{{"sl", &protection.Stop}, {"target", &protection.Target}, {"trail", &protection.Trail}} {
		if !cmd.Flags().Changed(f.name) {
			continue
		}
		if *f.offset, err = market.ParseOffset(cmdutil.Str(cmd, f.name)); err != nil {
			return start, fmt.Errorf("--%s: %w", f.name, err)
		}
		start.Protection = &protection
	}
	return start, protection.Validate()
}

// runEngine runs the engine. A panic must still give the terminal back, and be
// written down.
func runEngine(ctx context.Context, eng engine.Engine, log *slog.Logger) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("the engine failed", "reason", fmt.Sprint(r), "stack", string(debug.Stack()))
			err = fmt.Errorf("the engine failed: %v; check your positions and orders at your broker", r)
		}
	}()
	return eng.Run(ctx)
}

// endWait is more than the engine needs to save its state and end.
const endWait = 15 * time.Second

var errEngineLate = errors.New("the engine did not end; check your positions and orders at your broker")

// endScalp waits for the engine and says what is left. After ctx has ended it
// does not wait for ever.
func endScalp(ctx context.Context, w io.Writer, eng engine.Engine, ran <-chan error) error {
	var err error
	select {
	case err = <-ran:
	case <-ctx.Done():
		select {
		case err = <-ran:
		case <-time.After(endWait):
			return errEngineLate
		}
	}
	for _, left := range leftOvers(eng.Snapshot()) {
		fmt.Fprintln(w, left.words)
	}
	return err
}

// leftOver is one thing that is still open when the scalper has ended: in words for the
// window it ran in, and as a notice for the trading terminal. The notice begins with what
// matters most, because the end of a long line is cut.
type leftOver struct {
	words  string
	notice terminal.Notice
}

func leftOvers(s *engine.Snapshot) (list []leftOver) {
	add := func(level ticket.Level, words, notice, hidden string) {
		list = append(list, leftOver{words, terminal.Notice{Level: level, Text: notice, Hidden: hidden}})
	}
	if s.Switch.Running {
		to := strings.ToUpper(string(s.Switch.To))
		add(ticket.LevelWarning, "The server was asked to switch to "+to+" and has not confirmed it. Look at the mode in OpenAlgo before you trade.",
			"The scalper asked the server to switch to "+to+", which it has not confirmed. Look at the mode before you trade.", "")
	}
	if s.HolderEnded {
		add(ticket.LevelMustAccept, "The terminal that traded this account has ended, so no stop runs. Start openalgo scalp again: it takes the open positions and their stops over.",
			"NO STOP RUNS: the window that traded this account has ended. Press K, and the scalper takes the open positions and their stops over.", "")
		return list
	}
	if s.HeldBy != nil {
		return list // the other terminal looks after them
	}
	for _, p := range s.Positions {
		if p.Here.IsZero() {
			continue
		}
		where := fmt.Sprintf("%s on %s (%s)", p.Key.Symbol, p.Key.Exchange, strings.ToUpper(string(p.Mode)))
		stop, level, notice, end := "It has no stop.", ticket.LevelWarning, "NO STOP is set for "+where, "."
		switch {
		case p.Stop.State == engine.StopAtBroker:
			stop, level, notice = "A stop order at the broker stays.", ticket.LevelNote, "A stop order at the broker stays for "+where
		case p.Stop.Protection.IsSet():
			stop, level = "Its stop does not run until you start openalgo scalp again.", ticket.LevelMustAccept
			notice, end = "NO STOP RUNS for "+where, ". Its stop runs only in the scalper: press K."
		}
		add(level, fmt.Sprintf("Still open: %s %s. %s", p.Quantity, where, stop),
			fmt.Sprintf("%s, %s still open%s", notice, p.Quantity, end), notice+", still open"+end)
	}
	for _, o := range s.Orders {
		entry := o.Purpose == store.PurposeEntry || o.Purpose == store.PurposeReentry
		where := fmt.Sprintf("%s on %s (%s)", o.Instrument.Symbol, o.Instrument.Exchange, strings.ToUpper(string(o.Mode)))
		begin := "Not finished: "
		switch o.State {
		case engine.OrderSending, engine.OrderWorking, engine.OrderPartial, engine.OrderQueued, engine.OrderUnknown:
			const later = "hat it opens has no stop while openalgo scalp is not running."
			switch {
			case entry && o.Limit.IsPositive():
				where += fmt.Sprintf(", %s, can fill %s. Cancel it at your broker: w%s", o.State, o.Reach(), later)
			case entry:
				where += fmt.Sprintf(", %s. W%s", o.State, later)
			default:
				where += fmt.Sprintf(", %s. Look it up at your broker.", o.State)
			}
		case engine.OrderCancelled:
			begin = ""
			switch {
			case entry && !o.Filled.Valid:
				where += " was cancelled, and it is not known how much of it filled. Look at your positions: what it opened has no stop."
			case entry && o.MayGrow:
				where += " was cancelled a moment ago, and the books can still show that more of it filled. Look at your positions: that part has no stop."
			default:
				continue
			}
		default:
			continue
		}
		words := fmt.Sprintf("%s%s %s %s", begin, o.Side, o.Quantity, where)
		add(ticket.LevelWarning, words, words, fmt.Sprintf("%s%s %s", begin, o.Side, where))
	}
	return list
}

// maxScalpLog is the size at which a new log is started. The one before is kept.
const maxScalpLog = 10 << 20

func openScalpLog(dir string) (*os.File, error) {
	path := filepath.Join(dir, "scalp.log")
	if info, err := os.Stat(path); err == nil && info.Size() > maxScalpLog {
		_ = os.Rename(path, path+".old") // when this fails, the log just grows
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// withoutKey keeps the API key out of the log, whatever is written to it.
type withoutKey struct {
	w   io.Writer
	key string
}

func (r withoutKey) Write(p []byte) (int, error) {
	if _, err := r.w.Write(bytes.ReplaceAll(p, []byte(r.key), []byte("[REDACTED]"))); err != nil {
		return 0, err
	}
	return len(p), nil
}
