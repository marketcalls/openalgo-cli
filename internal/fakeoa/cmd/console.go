package main

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

const help = `NAME is any part of a symbol; the first instrument that has it counts.

  mode live|sandbox            switch the mode
  semi on|off                  keep orders until they are approved
  pending, approve ID          the orders that wait
  positions, orders            what is really there in the current mode
  trade NAME buy|sell QTY      trade with another program
  walk on|off                  move the prices by themselves
  price NAME LAST              change a price
  bad NAME LAST                send a price that is not true
  plan late TIME               the next order fills late, such as 3s
  plan partly QTY|never|reject the next order
  fault PATH KIND [TIME]       the next request to a path such as placeorder:
                               error-after, error-before, lost-reply, lost-request,
                               unanswered, no-id, rate-limited, slow TIME, late TIME,
                               wrong-key; for analyzer/toggle also switch-busy,
                               switch-failed (after the change), switch-unreadable
  empty on|off                 report an empty position book
  flat-error on|off            answer a close without a position with an error
  updates on|off|early         order updates
  feed drop [CODE]             close the price feed, such as with 1012
  feed ok|silent|refuse|broker the state of the price feed
  unreachable on|off           answer nothing any more, and close the price feed
  hang on|off                  take every request and never answer it
  quit`

// console carries out the commands that are typed in.
type console struct {
	server    *fakeoa.Server
	contracts []fakeoa.Contract
	walking   atomic.Bool
}

// run carries out one line and returns what to print.
func (c *console) run(line string) string {
	words := strings.Fields(line)
	if len(words) == 0 {
		return ""
	}
	command, args := words[0], words[1:]
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch command {
	case "help":
		return help
	case "mode":
		return c.setMode(arg(0))
	case "pending":
		return c.pending()
	case "approve":
		id, err := strconv.Atoi(arg(0))
		if err != nil {
			return "usage: approve ID"
		}
		if !c.server.Approve(id) {
			return fmt.Sprintf("no order %d was placed", id)
		}
		return fmt.Sprintf("order %d was placed", id)
	case "positions":
		return c.positions()
	case "orders":
		return c.orders()
	case "trade", "price", "bad":
		return c.market(command, args)
	case "plan":
		return c.plan(arg(0), arg(1))
	case "fault":
		return c.fault("/"+strings.TrimPrefix(arg(0), "/"), arg(1), arg(2))
	case "feed":
		return c.feed(arg(0), arg(1))
	case "updates":
		if arg(0) == "early" {
			c.server.Behave(func(b *fakeoa.Behavior) { b.Updates = fakeoa.Updates{Early: true} })
			return "updates early"
		}
	}
	return c.toggle(command, arg(0))
}

// toggle carries out the commands that are switched on and off.
func (c *console) toggle(command, value string) string {
	on := value == "on"
	set := map[string]func(){
		"semi":       func() { c.server.SetSemiAuto(on) },
		"walk":       func() { c.walking.Store(on) },
		"empty":      func() { c.server.Behave(func(b *fakeoa.Behavior) { b.EmptyBook = on }) },
		"flat-error": func() { c.server.Behave(func(b *fakeoa.Behavior) { b.FlatIsError = on }) },
		"updates":    func() { c.server.Behave(func(b *fakeoa.Behavior) { b.Updates = fakeoa.Updates{Off: !on} }) },
		"hang":       func() { c.server.Behave(func(b *fakeoa.Behavior) { b.Hangs = on }) },
		"unreachable": func() {
			c.server.Behave(func(b *fakeoa.Behavior) { b.Unreachable = on })
			c.server.DropFeed(0)
		},
	}[command]
	if set == nil {
		return fmt.Sprintf("unknown command %q; type help", command)
	}
	if !on && value != "off" {
		return "say on or off"
	}
	set()
	return command + " " + value
}

// mode is the mode now: a program can have switched it since the last command.
func (c *console) mode() trade.Mode { return c.server.Mode() }

func (c *console) setMode(name string) string {
	if name != "live" && name != "sandbox" {
		return "say live or sandbox"
	}
	c.server.SetMode(trade.Mode(name))
	return "the server is in " + name + " mode"
}

func (c *console) pending() string {
	var lines []string
	for _, order := range c.server.Pending() {
		lines = append(lines, fmt.Sprintf("%d %s %v", order.ID, order.Path, order.Body))
	}
	return listing(lines)
}

func (c *console) positions() string {
	var lines []string
	for _, held := range c.server.Positions(c.mode()) {
		lines = append(lines, fmt.Sprintf("%s %s %s at %s", held.Name(), held.Product, held.Quantity, held.Average))
	}
	return listing(lines)
}

var statuses = map[trade.OrderStatus]string{
	trade.OrderOpen: "open", trade.OrderComplete: "complete", trade.OrderRejected: "rejected", trade.OrderCancelled: "cancelled",
}

func (c *console) orders() string {
	var lines []string
	for _, o := range c.server.Orders(c.mode()) {
		lines = append(lines, fmt.Sprintf("%s %s %s %s %s: %s, %s filled at %s", o.ID, o.Side, o.Quantity, o.Name(), o.PriceType, statuses[o.Status], o.Filled.Decimal, o.AveragePrice))
	}
	return listing(lines)
}

func listing(lines []string) string {
	if len(lines) == 0 {
		return "none"
	}
	return strings.Join(lines, "\n")
}

// market carries out the commands about one instrument.
func (c *console) market(command string, args []string) string {
	count := 2
	if command == "trade" {
		count = 3
	}
	if len(args) != count {
		return "usage: " + command + " NAME ...; type help"
	}
	var ref market.Ref
	for _, contract := range c.contracts {
		if strings.Contains(contract.Symbol, strings.ToUpper(args[0])) {
			ref = market.Ref{Exchange: contract.Exchange, Symbol: contract.Symbol}
			break
		}
	}
	if ref.Symbol == "" {
		return "no instrument has " + args[0] + " in its name"
	}
	number, err := decimal.NewFromString(args[count-1])
	if err != nil || !number.IsPositive() {
		return args[count-1] + " is not a number above zero"
	}
	switch command {
	case "price":
		c.server.Move(ref, number.String())
	case "bad":
		c.server.SendPrice(ref, fakeoa.Price{Last: number, Bid: number, Ask: number})
	default:
		side := trade.Side(strings.ToUpper(args[1]))
		if side != trade.Buy && side != trade.Sell {
			return "say buy or sell"
		}
		c.server.TradeElsewhere(c.mode(), ref, market.ProductNRML, side, number.String())
	}
	return fmt.Sprintf("%s %s", ref.Name(), number)
}

// late is the word for a fill or a request that is handled later.
const late = "late"

func (c *console) plan(kind, value string) string {
	switch kind {
	case "never":
		c.server.Plan(fakeoa.NeverFilled())
	case "reject":
		c.server.Plan(fakeoa.Plan{Reject: "Insufficient funds"})
	case "partly":
		quantity, err := decimal.NewFromString(value)
		if err != nil || !quantity.IsPositive() {
			return "usage: plan partly QTY"
		}
		c.server.Plan(fakeoa.PartlyFilled(quantity.String()))
	case late:
		delay, err := time.ParseDuration(value)
		if err != nil {
			return "usage: plan late TIME, such as 3s"
		}
		c.server.Plan(fakeoa.Plan{Delay: delay})
	default:
		return "usage: plan late TIME, partly QTY, never or reject"
	}
	return "the next order: " + strings.TrimSpace(kind+" "+value)
}

func (c *console) fault(path, kind, value string) string {
	fault, known := map[string]fakeoa.Fault{
		"error-after":  fakeoa.ErrorAfter(),
		"error-before": fakeoa.ErrorBefore(),
		"lost-reply":   fakeoa.LostReply(),
		"lost-request": fakeoa.LostRequest(),
		"unanswered":   fakeoa.Unanswered(),
		"no-id":        {NoOrderID: true},
		"rate-limited": fakeoa.RateLimited(),
		"wrong-key":    fakeoa.WrongKey(),

		"switch-busy":       fakeoa.SwitchBusy(5 * time.Second),
		"switch-failed":     fakeoa.SwitchFailed(),
		"switch-unreadable": fakeoa.SwitchUnreadable(),
	}[kind]
	if kind == "slow" || kind == late {
		wait, err := time.ParseDuration(value)
		if err != nil {
			return "give a time such as 5s"
		}
		fault, known = fakeoa.Slow(wait), true
		if kind == late {
			fault = fakeoa.Late(wait)
		}
	}
	if !known {
		return fmt.Sprintf("unknown fault %q; type help", kind)
	}
	c.server.Inject(path, fault)
	return "the next request to " + path + ": " + strings.TrimSpace(kind+" "+value)
}

func (c *console) feed(state, code string) string {
	feeds := map[string]fakeoa.Feed{"ok": {}, "silent": {Silent: true}, "refuse": {RefuseKey: true}, "broker": {BrokerDown: true}}
	if state == "drop" {
		number, err := strconv.Atoi("0" + code)
		if err == nil {
			c.server.DropFeed(number)
			return "feed drop"
		}
	}
	feed, known := feeds[state]
	if !known {
		return "usage: feed drop [CODE], ok, silent, refuse or broker"
	}
	c.server.Behave(func(b *fakeoa.Behavior) { b.Feed = feed })
	return "feed " + state
}

// step moves every price a little. Options go half as far as their index.
func (c *console) step() {
	move := decimal.New(rand.Int64N(601)-300, -2) // up to 3 points
	for _, contract := range c.contracts {
		ref := market.Ref{Exchange: contract.Exchange, Symbol: contract.Symbol}
		tick := contract.TickSize
		var change decimal.Decimal
		switch market.Right(contract.Type) {
		case market.Call:
			change = move.Div(decimal.NewFromInt(2))
		case market.Put:
			change = move.Div(decimal.NewFromInt(-2))
		default:
			change = move
			if tick.IsPositive() && ref != fakeoa.Index {
				change = tick.Mul(decimal.NewFromInt(rand.Int64N(7) - 3))
			}
		}
		last := c.server.Price(ref).Last.Add(change)
		if tick.IsPositive() {
			last = decimal.Max(last.Div(tick).Round(0).Mul(tick), tick)
		}
		c.server.Move(ref, last.String())
	}
}
