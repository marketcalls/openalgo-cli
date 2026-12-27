package terminal

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Orders and changes of the mode in any order, with everything that can go wrong on the
// way. These hold in every session:
//
//   - The server gets no request that was not confirmed by one press of Enter of its own,
//     in a review that named the mode, and gets it once.
//   - When it arrived in another mode than the one that was named, the screen has an alarm
//     that says so. Without a good answer the outcome is called not certain, with a
//     warning about the other account when the change was on screen meanwhile.
//   - No frame names a mode that the server did not have within the last seconds.
//   - The mode is changed only by one press of Enter of its own in the window that asks.
//   - For a cancel all, the first of these holds for each of its orders, and the order book
//     has what its report says of them at the end.
//   - For a close all, the first two hold for the close of each position and for the cancel of
//     each of its orders.
//
// OPENALGO_SESSIONS is how many sessions to run, and OPENALGO_SEED the number of the
// first one. The same number makes the same choices, but goroutines take turns as they
// like, so a fault may need a few runs to show again.
func TestAnySession(t *testing.T) {
	number := func(name string, otherwise uint64) uint64 {
		n, err := strconv.ParseUint(os.Getenv(name), 10, 64)
		if err != nil {
			return otherwise
		}
		return n
	}
	first, sessions := number("OPENALGO_SEED", 1), number("OPENALGO_SESSIONS", 3)
	seen := map[string]int{}
	for seed := first; seed < first+sessions && !t.Failed(); seed++ {
		t.Run(fmt.Sprint("OPENALGO_SEED=", seed), func(t *testing.T) { anySession(t, seed, seen) })
	}
	t.Logf("the first seed was %d, and there were %v", first, seen)
	if t.Failed() || sessions < 3 {
		return
	}
	for _, what := range []string{"orders", "switches"} {
		if seen[what] == 0 {
			t.Errorf("there were no %s, so this proves nothing", what)
		}
	}
}

// namedFor is how long a mode may be on screen that the server has left: it is asked
// for its mode every few seconds, and after 6 without an answer no mode is named. The
// rest is for drawing.
const namedFor = 6*time.Second + 250*time.Millisecond

// trader is somebody at the keyboard of the whole program who does whatever comes to
// mind. It writes down what was on screen at each press of a key, and compares that with
// what the server got.
type trader struct {
	*live
	random *rand.Rand
	seen   map[string]int // what has happened, for all sessions
	trace  []string       // everything that happened

	pressed press
	enterAt time.Time // when Enter was last pressed
	tick    int       // of the last price: every order has its own
	starts  int       // how often the program was started
	sent    []*sentOnce
	toggles []trade.Mode // the modes the server was asked for
}

// press is one press of a key.
type press struct {
	key  string
	at   time.Time
	page string // what was on screen
	used bool   // it has confirmed something
}

// sentOnce is one request that was confirmed.
type sentOnce struct {
	report  [2]uint64 // the start of the program, and ticket.Report.ID
	at      time.Time
	mode    trade.Mode // the one the review has named
	text    string     // see written
	line    string     // ticket.Report.Line
	state   ticket.ReportState
	warned  bool   // ticket.Report.Astray says that the other account may have it
	astray  bool   // the screen has named the other mode while its outcome was not known
	alarmed bool   // the alarm about it was on screen
	stopped bool   // the program has ended before its outcome was on screen
	number  int    // of a cancel all or a close all: which of its lines this is, from 1
	part    string // of a close all: whether it is the close or a cancel before it
}

// watchedTickets sees what the program hands over to be sent.
type watchedTickets struct {
	ticket.Tickets
	trader *trader
}

func (w watchedTickets) Confirm(id uint64) error {
	review := w.Snapshot().Review
	err := w.Tickets.Confirm(id)
	if err == nil {
		w.trader.confirmed(review)
	}
	return err //nolint:wrapcheck // the panel compares it
}

func (w watchedTickets) Switch(to trade.Mode, changes uint64) (uint64, error) {
	id, err := w.Tickets.Switch(to, changes)
	if err == nil {
		w.trader.switched(to)
	}
	return id, err //nolint:wrapcheck // its text is for the trader
}

// What a window says about the mode. The first line of the review names it from the
// start, and the line about Enter only while Enter would send.
var (
	reviewIsAbout  = regexp.MustCompile(`(LIVE|SANDBOX)   (?:real orders with real money|sandbox mode, no real order is sent)`)
	offersToSend   = regexp.MustCompile(`enter (?:send|cancel the order|cancel \d+ orders|close the position|close \d+ positions), (LIVE|SANDBOX)`)
	offersToSwitch = regexp.MustCompile(`enter switch to (LIVE|SANDBOX)`)
)

func named(window *regexp.Regexp, page string) trade.Mode {
	if found := window.FindStringSubmatch(page); found != nil {
		return trade.Mode(strings.ToLower(found[1]))
	}
	return trade.ModeUnknown
}

func anySession(t *testing.T, seed uint64, seen map[string]int) {
	from := []trade.Mode{trade.ModeLive, trade.ModeSandbox}[seed%2]
	onServerIn(t, from, 120, 40, func(l *live) {
		tr := &trader{live: l, random: rand.New(rand.NewPCG(seed, 0)), seen: seen}
		tr.watch()
		defer func() {
			if t.Failed() {
				t.Logf("what happened last:\n%s\n%s", strings.Join(tr.trace[max(len(tr.trace)-150, 0):], "\n"), ansi.Strip(tr.m.page))
			}
		}()
		tr.pick("/", "NIFTY", 1) // for the chain beside the basket
		for range 40 {
			if t.Failed() {
				return
			}
			tr.something()
		}
		tr.rest()
	})
}

// watch looks at every frame of a program that was just started.
func (tr *trader) watch() {
	tr.starts++
	tr.m.cfg.Tickets = watchedTickets{tr.m.cfg.Tickets, tr}
	tr.frame = tr.look
}

func (tr *trader) note(format string, args ...any) {
	tr.trace = append(tr.trace, time.Now().Format("15:04:05.000 ")+fmt.Sprintf(format, args...))
}

func (tr *trader) fail(format string, args ...any) {
	tr.t.Helper()
	tr.t.Errorf(time.Now().Format("15:04:05.000 ")+format, args...)
}

// upTo returns any time up to this one.
func (tr *trader) upTo(d time.Duration) time.Duration {
	return time.Duration(tr.random.Int64N(int64(d)))
}

func (tr *trader) maybe(percent int) bool { return tr.random.IntN(100) < percent }

// ---------------------------------------------------------------------------
// What has to be true
// ---------------------------------------------------------------------------

// byOnePress checks that something was confirmed by a press of Enter that has confirmed
// nothing else, while a window for just that named the mode.
func (tr *trader) byOnePress(window *regexp.Regexp) trade.Mode {
	p := &tr.pressed
	if p.key != "enter" || p.used || time.Since(p.at) > time.Second {
		tr.fail("this was not confirmed by an Enter of its own: the last key was %+v", *p)
	}
	p.used = true
	mode := named(window, p.page)
	if mode == trade.ModeUnknown {
		tr.fail("Enter has confirmed something that was not on screen:\n%s", p.page)
	}
	return mode
}

func (tr *trader) confirmed(review *ticket.Review) {
	mode := tr.byOnePress(reviewIsAbout)
	if review.Mode != mode {
		tr.fail("the review is about %s, and the screen said %s", review.Mode, mode)
	}
	s := &sentOnce{report: [2]uint64{uint64(tr.starts), review.ID}, at: time.Now(), mode: mode, text: written(review.Request)}
	if all, ok := review.Request.(ticket.CancelAll); ok {
		for i, o := range all.Orders {
			one := *s
			one.text, one.number = written(ticket.Cancel{Order: o}), i+1
			tr.sent = append(tr.sent, &one)
			tr.seen["orders of a cancel all"]++
		}
		tr.note("confirmed in %s: cancel all %d orders", mode, len(all.Orders))
		return
	}
	if all, ok := review.Request.(ticket.CloseAll); ok {
		number := 0
		add := func(request ticket.Request, part string) {
			one := *s
			one.text, one.number, one.part = written(request), number, part
			tr.sent = append(tr.sent, &one)
		}
		for _, p := range all.Positions {
			if !p.Sent() {
				continue
			}
			number++
			for _, o := range p.Orders {
				if !o.Status.Ended() {
					add(ticket.Cancel{Order: o}, "cancel")
					tr.seen["cancels of a close all"]++
				}
			}
			add(ticket.Close{Position: p.Position}, "close")
			tr.seen["positions of a close all"]++
		}
		tr.note("confirmed in %s: close all, %d positions", mode, number)
		return
	}
	tr.sent = append(tr.sent, s)
	tr.seen["orders"]++
	tr.note("confirmed in %s: %s", mode, s.text)
}

func (tr *trader) switched(to trade.Mode) {
	if mode := tr.byOnePress(offersToSwitch); mode != to {
		tr.fail("the screen offered %q, and the server is asked for %s", mode, to)
	}
	tr.toggles = append(tr.toggles, to)
	tr.seen["switches"]++
	tr.note("confirmed the switch to %s", to)
}

// written is a request in the words that received has for it at the server.
func written(request ticket.Request) string {
	order := func(o trade.NewOrder) string { return fmt.Sprint(o.Side, " ", o.Quantity, " ", o.Symbol) }
	switch r := request.(type) {
	case ticket.Place:
		return fmt.Sprint("/placeorder ", order(r.Order), " ", r.Order.Price)
	case ticket.Modify:
		return fmt.Sprint("/modifyorder ", r.Was.ID, " ", r.Order.Price)
	case ticket.Cancel:
		return "/cancelorder " + r.Order.ID
	case ticket.Close:
		return "/placesmartorder " + r.Position.Symbol
	case ticket.PlaceBasket:
		text := "/basketorder"
		for _, leg := range r.Legs {
			text += " " + order(leg)
		}
		return text
	}
	return fmt.Sprintf("%T", request)
}

func received(r fakeoa.Request) string {
	order := func(body map[string]any) string {
		return fmt.Sprint(body["action"], " ", body["quantity"], " ", body["symbol"])
	}
	switch r.Path {
	case "/placeorder":
		return fmt.Sprint(r.Path, " ", order(r.Body), " ", r.Body["price"])
	case "/modifyorder":
		return fmt.Sprint(r.Path, " ", r.Body["orderid"], " ", r.Body["price"])
	case "/cancelorder":
		return fmt.Sprint(r.Path, " ", r.Body["orderid"])
	case "/placesmartorder":
		return fmt.Sprint(r.Path, " ", r.Body["symbol"])
	case "/basketorder":
		text := r.Path
		legs, _ := r.Body["orders"].([]any)
		for _, leg := range legs {
			body, _ := leg.(map[string]any)
			text += " " + order(body)
		}
		return text
	}
	return r.Path
}

// look checks one frame.
func (tr *trader) look(page string) {
	tr.follow(page)
	if tr.t.Failed() {
		return
	}
	first, rest, _ := strings.Cut(page, "\n")
	now, modes := time.Now(), tr.server.Modes()
	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		if !strings.Contains(first, block(mode)) {
			continue
		}
		had := slices.ContainsFunc(modes, func(m fakeoa.ModeSince) bool {
			until := now
			if next := slices.Index(modes, m) + 1; next < len(modes) {
				until = modes[next].At
			}
			return m.Mode == mode && !until.Before(now.Add(-namedFor))
		})
		if !had {
			tr.fail("the screen says %s, and the server was in that mode long ago: %v\n%s", mode, modes, page)
		}
		if strings.Contains(first, block(ticket.OtherMode(mode))) {
			tr.fail("the first line names both modes:\n%s", page)
		}
		if other := map[trade.Mode]string{trade.ModeLive: "777,000.00", trade.ModeSandbox: "900,000.00"}[mode]; tr.open() != PanelReview && strings.Contains(rest, other) {
			tr.fail("a figure of the other account is on screen under %s:\n%s", mode, page)
		}
	}
	if mode := named(offersToSend, page); mode != trade.ModeUnknown && !strings.Contains(first, block(mode)) {
		tr.fail("the review offers to send in %s, and the first line says something else:\n%s", mode, page)
	}
}

// follow takes note of what the program says about each request.
func (tr *trader) follow(page string) {
	reports := tr.m.cfg.Tickets.Snapshot().Reports
	for _, s := range tr.sent {
		i := slices.IndexFunc(reports, func(r ticket.Report) bool { return s.report == [2]uint64{uint64(tr.starts), r.ID} })
		if i < 0 {
			continue
		}
		r := reports[i]
		if s.number > 0 {
			end := r.Lines[s.number-1].End
			switch r.State = lineState[end]; s.part {
			case "close":
				r.State = closeState[end]
			case "cancel": // the line tells of the position
				if r.State = ticket.Unknown; end == ticket.SweepNotSent {
					r.State = ticket.NotSent
				}
			}
		}
		if s.state != r.State {
			tr.note("%s: %s", s.text, r.Text)
		}
		s.state, s.line, s.warned = r.State, Flat(r.Line), r.Astray != ""
		first, _, _ := strings.Cut(page, "\n")
		s.astray = s.astray || (r.State == ticket.Sending || r.State == ticket.Looking) && strings.Contains(first, block(ticket.OtherMode(s.mode)))
		if _, alarm, there := strings.Cut(page, " ALARM  REACHED "+strings.ToUpper(string(ticket.OtherMode(s.mode)))+"  WRONG MODE  "); there && r.State == ticket.WrongMode {
			alarm, _, _ = strings.Cut(alarm, "…") // a long one is cut
			about := strings.ToUpper(string(s.mode)) + " " + s.line + ": "
			s.alarmed = s.alarmed || strings.HasPrefix(about, alarm) || strings.HasPrefix(alarm, about)
		}
	}
}

// lineState is what an order of a cancel all is held to: like Found where the order book
// has said it, whatever became of the cancel.
var lineState = map[ticket.SweepEnd]ticket.ReportState{
	ticket.SweepWaiting: ticket.Sending, ticket.SweepSending: ticket.Sending, ticket.SweepChecking: ticket.Looking, ticket.SweepCancelled: ticket.Found,
	ticket.SweepBefore: ticket.Found, ticket.SweepFilled: ticket.Found, ticket.SweepNotSent: ticket.NotSent, ticket.SweepStillOpen: ticket.Unknown,
	ticket.SweepUnknown: ticket.Unknown, ticket.SweepWrongMode: ticket.WrongMode,
}

// closeState is the same for the close of a position. One that was kept was never closed.
var closeState = map[ticket.SweepEnd]ticket.ReportState{
	ticket.SweepWaiting: ticket.Sending, ticket.SweepSending: ticket.Sending, ticket.SweepChecking: ticket.Looking, ticket.SweepClosed: ticket.Accepted,
	ticket.SweepBefore: ticket.Unknown, ticket.SweepLook: ticket.Unknown, ticket.SweepStillOpen: ticket.Unknown, ticket.SweepBare: ticket.Unknown,
	ticket.SweepUnknown: ticket.Unknown, ticket.SweepQueued: ticket.Queued, ticket.SweepNotSent: ticket.NotSent, ticket.SweepKept: ticket.NotSent,
	ticket.SweepWrongMode: ticket.WrongMode,
}

// auditAll compares the reports about a cancel all with the orders of the server.
func (tr *trader) auditAll() {
	for _, r := range tr.m.cfg.Tickets.Snapshot().Reports {
		for i, l := range r.Lines {
			if r.Closes() { // the random test of internal/ticket compares these with the account
				tr.seen["ends in a close all: "+toldAs(l, true).word]++
				continue
			}
			at := slices.IndexFunc(tr.server.Orders(r.Mode), func(o fakeoa.Order) bool { return o.ID == l.Order.ID })
			if at < 0 {
				tr.fail("order %d of %q is not in the account of %s", i+1, r.Line, r.Mode)
				continue
			}
			status := tr.server.Orders(r.Mode)[at].Status
			if tr.seen["ends in a cancel all: "+runEnds[l.End].word]++; l.End == ticket.SweepCancelled && status != trade.OrderCancelled ||
				l.End == ticket.SweepFilled && status != trade.OrderComplete || l.End == ticket.SweepBefore && !status.Ended() {
				tr.fail("order %d of %q is %s, and the report says %q", i+1, r.Line, status, runEnds[l.End].word)
			}
		}
	}
}

// audit compares what the server got with what was confirmed.
func (tr *trader) audit() {
	open := slices.Clone(tr.sent)
	orders := tr.server.Requests("")
	for _, got := range orders {
		if got.Path == fakeoa.TogglePath {
			mode := trade.ModeLive
			if got.Body["mode"] == true {
				mode = trade.ModeSandbox
			}
			at := slices.Index(tr.toggles, mode)
			if at < 0 {
				tr.fail("the server was asked for %s at %s, and nobody has confirmed that", mode, got.At.Format(time.TimeOnly))
				continue
			}
			tr.toggles = slices.Delete(tr.toggles, 0, at+1)
			continue
		}
		if !slices.Contains(orderPaths, got.Path) || got.Body["strategy"] == another {
			continue
		}
		at := -1 // the last press before it, since one that was not sent can have the same words
		for i, s := range open {
			if s.text == received(got) && !got.At.Before(s.at) {
				at = i
			}
		}
		if at < 0 {
			tr.fail("the server got %q at %s, which was not confirmed, or is there twice", received(got), got.At.Format(time.TimeOnly))
			continue
		}
		s := open[at]
		open = slices.Delete(open, at, at+1)
		tr.compare(s, got)
	}
	for _, s := range open { // these have not arrived
		switch s.state {
		case ticket.NotSent, ticket.Looking, ticket.Unknown, ticket.Sending, ticket.Found, ticket.NotFound:
		case ticket.WrongMode:
			if s.part == "" { // else it can be about a cancel before the close
				tr.fail("the server never got %q, and the program calls it %s", s.text, reportWords[s.state])
			}
		default:
			tr.fail("the server never got %q, and the program calls it %s", s.text, reportWords[s.state])
		}
	}
}

// compare checks what the program says about a request that has arrived.
func (tr *trader) compare(s *sentOnce, got fakeoa.Request) {
	placed := got.Mode != trade.ModeUnknown && slices.ContainsFunc(tr.server.Orders(got.Mode), func(o fakeoa.Order) bool {
		return o.PlacedAt.Equal(got.Handled)
	})
	unsure := s.stopped || slices.Contains([]ticket.ReportState{ticket.Sending, ticket.Looking, ticket.Found, ticket.Unknown}, s.state)
	says := fmt.Sprintf("%q was confirmed in %s at %s and handled in %q at %s, and the program calls it %q", s.text, s.mode, s.at.Format(time.TimeOnly),
		got.Mode, got.Handled.Format(time.TimeOnly), reportWords[s.state])
	switch {
	case got.Mode == trade.ModeUnknown || got.Mode == s.mode:
		if s.state == ticket.WrongMode {
			tr.fail("a false alarm: %s", says)
		}
	case s.state == ticket.WrongMode:
		if tr.seen["in the other mode, with an alarm"]++; !s.alarmed && !s.stopped {
			tr.fail("the alarm was never on screen: %s", says)
		}
	case unsure:
		if tr.seen["in the other mode, not certain"]++; s.astray && !s.stopped && placed && !s.warned {
			tr.fail("nothing says that it may be in the other mode: %s", says)
		}
	case placed, !slices.Contains([]ticket.ReportState{ticket.NotSent, ticket.NotFound}, s.state):
		tr.fail("nothing says that it was the other mode: %s", says)
	}
	if placed && slices.Contains([]ticket.ReportState{ticket.NotSent, ticket.NotFound}, s.state) {
		tr.fail("it was placed: %s", says)
	}
}

// rest lets every trouble end. Then the screen has to say what is true.
func (tr *trader) rest() {
	tr.note("everything calms down")
	tr.tap("esc", "esc", "esc", "esc")
	tr.wait(4 * time.Minute)
	if tr.t.Failed() {
		return
	}
	tr.first(block(tr.server.Mode()))
	if s := tr.m.cfg.Tickets.Snapshot(); s.Switch.Running() || s.Waiting() {
		tr.fail("the program still waits: the switch is %+v, and the reports are %+v", s.Switch, s.Reports)
	}
	tr.audit()
	tr.auditAll()
}

// ---------------------------------------------------------------------------
// What the trader does
// ---------------------------------------------------------------------------

// key presses a key, and tap also takes a moment after it.
func (tr *trader) key(name string) {
	now := time.Now()
	tr.pressed = press{key: name, at: now, page: tr.screen()}
	if name == "enter" {
		tr.enterAt = now
	}
	tr.note("key %s", name)
	tr.send(keyMsg(name))
}

func (tr *trader) tap(names ...string) {
	for _, name := range names {
		tr.key(name)
		tr.wait(200*time.Millisecond + tr.upTo(400*time.Millisecond))
	}
}

// something is the next thing that happens.
func (tr *trader) something() {
	steps := []struct {
		weight int
		do     func(tr *trader)
	}{
		{26, (*trader).order},
		{8, (*trader).basket},
		{8, (*trader).change},
		{8, (*trader).cancel},
		{8, (*trader).cancelAll},
		{8, (*trader).closePosition},
		{8, (*trader).closeAll},
		{26, (*trader).flip},
		{14, (*trader).trouble},
		{12, (*trader).somebodyElse},
		{6, (*trader).outage},
		{5, (*trader).fumble},
		{6, func(tr *trader) { tr.wait(tr.upTo(15 * time.Second)) }},
		{1, (*trader).restart},
	}
	total := 0
	for _, step := range steps {
		total += step.weight
	}
	at := tr.random.IntN(total)
	for _, step := range steps {
		if at -= step.weight; at < 0 {
			step.do(tr)
			return
		}
	}
}

// page closes what is open, nearly always, and goes to a pane.
func (tr *trader) page(key string, id PanelID) {
	for range 4 {
		if tr.open() != "" && tr.maybe(95) {
			tr.tap("esc")
		}
	}
	tr.tap(key)
	for range 2 {
		if tr.open() == "" && tr.m.focused() != id {
			tr.tap("tab")
		}
	}
	tr.wait(tr.upTo(2 * time.Second))
}

// decide is what a trader does with a review or with the window of the switch.
func (tr *trader) decide() {
	if tr.maybe(80) {
		tr.wait(max(longSilence-time.Since(tr.enterAt), 0) + tr.upTo(3*time.Second))
	}
	for range 3 {
		if strings.Contains(tr.screen(), "more lines: down") {
			tr.tap("pgdown")
		}
	}
	if screen := tr.screen(); strings.Contains(screen, "[press y to accept]") || strings.Contains(screen, "y yes, trade with real money") {
		tr.tap("y")
	}
	if tr.maybe(12) {
		tr.changesTheMode(400 * time.Millisecond)
		if tr.maybe(60) { // and nobody hears what became of it
			for _, path := range orderPaths {
				tr.server.Inject(path, tr.oneOf(fakeoa.LostReply(), fakeoa.ErrorAfter(), fakeoa.Unanswered(), fakeoa.HTTPError("Margin exceeds limit")))
			}
		}
	}
	switch n := tr.random.IntN(20); n {
	case 0:
		tr.tap("esc")
	case 1: // leaves it open
	case 2, 3:
		tr.key("enter")
		tr.wait(tr.upTo(60 * time.Millisecond))
		tr.key("enter")
	case 4:
		tr.key("enter")
		tr.wait(tr.upTo(300 * time.Millisecond))
		tr.key([]string{"esc", "y", "M", "tab"}[tr.random.IntN(4)])
	case 5:
		tr.flip()
	default:
		tr.tap("enter")
	}
	tr.wait(tr.upTo(2 * time.Second))
}

// order sends a limit order, which trades at once or stays.
func (tr *trader) order() {
	tr.page("1", PanelWatchlist)
	tr.tap([]string{"b", "s"}[tr.random.IntN(2)], "tab")
	tr.tick++
	price := 1400
	if tr.maybe(50) {
		price = 1510
	}
	tr.enter(dec(strconv.Itoa(price)).Add(dec("0.05").Mul(dec(strconv.Itoa(tr.tick)))).String())
	tr.tap("enter")
	tr.decide()
}

func (tr *trader) basket() {
	tr.page("5", PanelBasket)
	if strings.Contains(tr.screen(), "The basket is empty.") {
		tr.page("5", PanelChain)
		tr.tap("l", "right", "L")
		tr.page("5", PanelBasket)
	} else {
		tr.tap("t") // another basket than the last one
	}
	tr.tap("enter")
	tr.decide()
}

func (tr *trader) change() {
	tr.page("4", PanelOrders)
	for range tr.random.IntN(4) {
		tr.tap("down")
	}
	if tr.tap("m"); tr.open() != PanelTicket {
		return
	}
	tr.tick++
	tr.enter(dec("1450").Add(dec("0.05").Mul(dec(strconv.Itoa(tr.tick)))).String())
	tr.tap("enter")
	tr.decide()
}

func (tr *trader) cancel() {
	tr.page("4", PanelOrders)
	for range tr.random.IntN(4) {
		tr.tap("down")
	}
	if tr.tap("x"); tr.open() == PanelReview {
		tr.decide()
	}
}

func (tr *trader) cancelAll() {
	tr.others(1 + tr.random.IntN(6))
	tr.page("4", PanelOrders)
	if tr.tap("X"); tr.open() != PanelReview {
		return
	}
	tr.decide()
	if tr.maybe(30) {
		tr.page("4", PanelReports)
		tr.tap("home", "x")
	}
}

func (tr *trader) closePosition() {
	tr.page("3", PanelPositions)
	for range tr.random.IntN(3) {
		tr.tap("down")
	}
	if tr.tap("c"); tr.open() == PanelReview {
		tr.decide()
	}
}

func (tr *trader) closeAll() {
	tr.others(tr.random.IntN(3))
	tr.page("3", PanelPositions)
	if tr.tap("C"); tr.open() != PanelReview {
		return
	}
	tr.decide()
	if tr.maybe(20) {
		tr.page("4", PanelReports)
		tr.tap("home", "x")
	}
}

// flip asks for the other mode, over whatever is open.
func (tr *trader) flip() {
	if tr.tap("M"); tr.open() == PanelSwitch {
		tr.decide()
	}
}

// fumble presses anything, sometimes much too fast.
func (tr *trader) fumble() {
	keys := []string{"enter", "enter", "enter", "y", "y", "esc", "M", "M", "b", "s", "c", "C", "x", "X", "m", "tab", "down", "1", "3", "4", "5"}
	for range 5 + tr.random.IntN(15) {
		tr.key(keys[tr.random.IntN(len(keys))])
		tr.wait(tr.upTo([]time.Duration{15, 300, 3000}[tr.random.IntN(3)] * time.Millisecond))
	}
}

func (tr *trader) restart() {
	tr.note("the program ends and starts again")
	tr.frame = nil
	tr.stop()
	tr.follow("")
	for _, s := range tr.sent {
		s.stopped = s.stopped || !s.alarmed && s.state != ticket.NotSent
	}
	tr.pressed = press{}
	tr.start(120, 40)
	tr.watch()
	tr.seen["restarts"]++
}

// ---------------------------------------------------------------------------
// What others do
// ---------------------------------------------------------------------------

// soon does something while the trader goes on.
func (tr *trader) soon(limit time.Duration, do func()) { time.AfterFunc(tr.upTo(limit), do) }

func (tr *trader) somebodyElse() { tr.changesTheMode(12 * time.Second) }

// another is the name that the other program of the trader gives to the server.
const another = "another"

// others leaves orders from another program, most of which rest. They have a size that no
// order of the trader has: one that looks the same would be taken for a lost one.
func (tr *trader) others(n int) {
	client := trade.New(trade.Config{BaseURL: tr.server.BaseURL(), APIKey: fakeoa.Key, Strategy: another, Dial: tr.wire.Dial})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for range n {
		tr.tick++
		client.Place(ctx, trade.NewOrder{
			Ref: fakeoa.Stock, Product: market.ProductMIS, Side: trade.Buy, PriceType: trade.PriceLimit, Quantity: dec("2"),
			Price: dec("1400").Add(dec("0.05").Mul(dec(strconv.Itoa(tr.tick)))), Mode: tr.server.Mode(),
		})
	}
}

// changesTheMode is what somebody else does, and sometimes undoes at once.
func (tr *trader) changesTheMode(within time.Duration) {
	tr.seen["changes by somebody else"]++
	tr.note("somebody else changes the mode within %s", within)
	other := func() { tr.server.SetMode(ticket.OtherMode(tr.server.Mode())) }
	tr.soon(within, other)
	if tr.maybe(30) {
		tr.soon(within, other)
	}
}

func (tr *trader) oneOf(faults ...fakeoa.Fault) fakeoa.Fault {
	return faults[tr.random.IntN(len(faults))]
}

var orderPaths = []string{"/placeorder", "/basketorder", "/modifyorder", "/cancelorder", "/placesmartorder"}

// trouble makes the next replies go wrong.
func (tr *trader) trouble() {
	reads := []string{"/analyzer", "/positionbook", "/orderbook", "/funds", "/margin"}
	switch tr.random.IntN(3) {
	case 0:
		tr.server.Inject(fakeoa.TogglePath, tr.oneOf(
			fakeoa.Slow(tr.upTo(50*time.Second)), fakeoa.Slow(tr.upTo(5*time.Second)), fakeoa.Late(tr.upTo(80*time.Second)), fakeoa.Late(tr.upTo(8*time.Second)),
			fakeoa.LostReply(), fakeoa.LostRequest(), fakeoa.SwitchFailed(), fakeoa.SwitchBusy(tr.upTo(30*time.Second)), fakeoa.SwitchUnreadable(),
			fakeoa.WrongKey(), fakeoa.RateLimited(), fakeoa.Fault{Hold: tr.upTo(10 * time.Second), Drop: true},
		))
	case 1:
		tr.server.Inject(orderPaths[tr.random.IntN(len(orderPaths))], tr.oneOf(
			fakeoa.Slow(tr.upTo(50*time.Second)), fakeoa.Late(tr.upTo(5*time.Second)), fakeoa.Late(tr.upTo(60*time.Second)), fakeoa.LostReply(), fakeoa.LostRequest(),
			fakeoa.ErrorBefore(), fakeoa.ErrorAfter(), fakeoa.Unanswered(), fakeoa.RateLimited(), fakeoa.HTTPError("HTTP error: ReadTimeout"),
		))
	default:
		for range 1 + tr.random.IntN(5) {
			tr.server.Inject(reads[tr.random.IntN(len(reads))], tr.oneOf(
				fakeoa.Slow(tr.upTo(8*time.Second)), fakeoa.Late(tr.upTo(8*time.Second)), fakeoa.LostReply(), fakeoa.ErrorBefore(), fakeoa.RateLimited(),
				fakeoa.Fault{Ignore: true, Status: http.StatusBadGateway, Body: "<html>"},
			))
		}
	}
}

// outage is a server that cannot be reached, or one that takes requests and says nothing.
func (tr *trader) outage() {
	tr.seen["outages"]++
	if tr.maybe(50) {
		lasts := tr.upTo([]time.Duration{5 * time.Second, 40 * time.Second}[tr.random.IntN(2)])
		tr.note("the server is gone soon, for %s", lasts)
		tr.soon(3*time.Second, func() {
			tr.wire.setCut(true)
			time.AfterFunc(lasts, func() { tr.wire.setCut(false) })
		})
		return
	}
	tr.note("the server says nothing any more")
	for _, path := range []string{"/analyzer", "/positionbook", "/orderbook", "/placeorder", fakeoa.TogglePath} {
		tr.server.Inject(path, fakeoa.Slow(time.Minute), fakeoa.Late(20*time.Second))
	}
}
