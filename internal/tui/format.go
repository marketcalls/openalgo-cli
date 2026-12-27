package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/shopspring/decimal"
)

// unknown stands for every value that is not known. It is never written as 0.
const (
	unknown = "--"
	none    = "none"
)

// price writes a price, or "--" when it is zero, which means not known.
func price(in market.Instrument, p decimal.Decimal) string {
	if p.IsZero() {
		return unknown
	}
	return in.FormatPrice(p)
}

// quantity writes a signed quantity.
func quantity(q decimal.Decimal) string { return plus(q) + q.String() }

func plus(d decimal.Decimal) string {
	if d.IsPositive() {
		return "+"
	}
	return ""
}

// profit writes the open profit of a position the way the exchange's country
// does: money when the multiplier is known, else points. When it does not fit,
// the decimals go first.
func profit(p engine.Position, width int) string {
	whole := market.Lookup(p.Key.Exchange).FormatNumber
	switch money, points := p.PnL.Money.Decimal, p.PnL.Points.Decimal; {
	case p.PnL.Money.Valid:
		text := plus(money) + whole(money, 2)
		if len(text) > width {
			text = plus(money) + whole(money, 0)
		}
		return text
	case p.PnL.Points.Valid:
		text := plus(points) + p.Instrument.FormatPrice(points) + " pts"
		if len(text) > width {
			text = plus(points) + whole(points, 0) + " pts"
		}
		return text
	}
	return unknown
}

// label is the short name of an instrument beside a setup: what the two share is
// left out. The same symbol on another exchange is another contract.
func label(in market.Instrument, setup engine.Setup) string {
	name, expiry := in.Symbol, ""
	switch in.Kind {
	case market.KindOption:
		if in.Strike.IsZero() {
			break
		}
		name = in.Strike.String() + " " + string(in.Right)
		if in.Underlying != setup.Name {
			name = in.Underlying + " " + name
		}
		if in.Expiry != setup.Expiry {
			expiry = " " + in.Expiry.Compact()
		}
	case market.KindFuture:
		if in.Underlying != "" && !in.Expiry.IsZero() {
			name, expiry = in.Underlying+" FUT", " "+in.Expiry.Compact()
		}
	}
	if in.Exchange != setup.Exchange {
		name += " " + in.Exchange // before the expiry, which is cut off first
	}
	return flat(name + expiry)
}

// setupLabel names what is open: NIFTY NFO 29DEC26, or RELIANCE NSE.
func setupLabel(s engine.Setup) string {
	switch s.Kind {
	case engine.SetupOptions:
		return flat(s.Name+" "+s.Exchange) + " " + s.Expiry.Compact()
	case engine.SetupSingle:
		return flat(s.Name + " " + s.Exchange)
	}
	return "nothing open"
}

// lotsLabel writes the lots and the quantity of one press: 2 lots = 130. The
// quantity is left out when it is not known.
func lotsLabel(s engine.Setup) string {
	text := fmt.Sprintf("%d lots", s.Lots)
	if s.Lots == 1 {
		text = "1 lot"
	}
	for _, p := range s.Panels {
		if p.Quantity.IsPositive() {
			return text + " = " + p.Quantity.String()
		}
	}
	return text + ", quantity not known"
}

func protectionLabel(p market.Protection) string {
	if !p.IsSet() {
		return none
	}
	var parts []string
	for _, o := range []struct {
		name   string
		offset market.Offset
	}{{"SL", p.Stop}, {"TGT", p.Target}, {"trail", p.Trail}} {
		if o.offset.IsSet() {
			parts = append(parts, o.name+" "+o.offset.String())
		}
	}
	return strings.Join(parts, "   ")
}

// stateWords are the states of an order in few letters.
var stateWords = map[engine.OrderState]string{
	engine.OrderWaiting: "waiting", engine.OrderSending: "sending", engine.OrderWorking: "working",
	engine.OrderPartial: "PARTLY FILLED", engine.OrderFilled: "FILLED", engine.OrderCancelled: "CANCELLED",
	engine.OrderRejected: "REJECTED", engine.OrderNotSent: "NOT SENT", engine.OrderNothing: "NO POSITION",
	engine.OrderQueued: "NOT APPROVED", engine.OrderUnknown: "UNKNOWN", engine.OrderNotPlaced: "NOT PLACED",
}

var purposeWords = map[store.Purpose]string{
	store.PurposeEntry: "entry", store.PurposeClose: "close", store.PurposeStop: "stop",
	store.PurposeTarget: "target", store.PurposeHalf: "half", store.PurposePiece: "part",
	store.PurposeReverse: "reverse", store.PurposeReentry: "reverse", store.PurposeBrokerStop: "broker",
}

// age writes how old something is, in at most four cells below a day.
func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(max(d, 0).Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

// latency writes how long the server took to accept an order.
func latency(d time.Duration) string {
	switch {
	case d <= 0:
		return ""
	case d < time.Second:
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}
