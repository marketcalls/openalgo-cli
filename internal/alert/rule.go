package alert

import (
	"slices"
	"unicode/utf8"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/marketcalls/openalgo-cli/internal/wire"
	"github.com/shopspring/decimal"
)

var hundred = decimal.NewFromInt(100)

// alert returns a waiting alert without an id, or why the draft is not complete.
func (d Draft) alert() (Alert, error) {
	a := Alert{
		Ref: d.Ref, Direction: d.Direction, Level: d.Level, Percent: d.Percent, Base: d.Base, Again: d.Again,
		Note: wire.Line(d.Note), Channels: slices.Clone(d.Channels), State: Waiting,
	}
	return a, a.settle()
}

// settle works out Level and says what is wrong with an alert that was typed or
// read from the file.
func (a *Alert) settle() error {
	switch {
	case a.Exchange == "" || a.Symbol == "":
		return ErrNoContract
	case a.Direction != Rises && a.Direction != Falls && a.Direction != Crosses && a.Direction != Moves:
		return ErrNoDirection
	case utf8.RuneCountInString(a.Note) > MaxNote:
		return ErrNote
	case slices.ContainsFunc(a.Channels, func(c trade.Channel) bool { return !slices.Contains(trade.Channels(), c) }):
		return ErrChannel
	}
	if a.Direction == Moves || !a.Percent.IsZero() && a.Direction != Crosses {
		if !a.Percent.IsPositive() || a.Percent.GreaterThanOrEqual(hundred) {
			return ErrPercent
		}
		if !a.Base.IsPositive() {
			return ErrNoBase
		}
		down, up := a.ends()
		switch a.Direction {
		case Rises:
			a.Level = up
		case Falls:
			a.Level = down
		default:
			a.Level = decimal.Zero
		}
	}
	if a.Direction != Moves && !a.Level.IsPositive() {
		return ErrNoLevel
	}
	if a.Again.IsSet() {
		room := a.Level
		if a.Direction == Moves {
			room = a.change()
		} else if a.Again.Points(room).Equal(room) {
			return ErrAgain // a price of zero does not exist
		}
		if a.Again.Points(room).GreaterThan(room) {
			return ErrAgain
		}
	}
	return nil
}

// change is how far Percent is from Base.
func (a *Alert) change() decimal.Decimal { return a.Base.Mul(a.Percent).Shift(-2) }

// ends returns the two prices that are Percent away from Base.
func (a *Alert) ends() (down, up decimal.Decimal) {
	return a.Base.Sub(a.change()), a.Base.Add(a.change())
}

// take handles one live price and reports whether the alert rings. The caller sets
// the time.
func (a *Alert) take(last decimal.Decimal) (rings bool) {
	a.rest(last)
	if a.State != Waiting || !a.reached(last) {
		return false
	}
	a.State, a.RangPrice, a.Heading = Rang, last, ""
	a.Rings++
	a.Seen = false
	a.rest(last) // a gap can lead far enough beyond the level to wait again
	return true
}

// rest lets an alert with Again wait again once the price has gone back, and finds
// the side from which the price comes to a level that it has to cross.
func (a *Alert) rest(last decimal.Decimal) {
	if a.State == Rang && a.Again.IsSet() && a.wentBack(last) {
		a.State = Waiting
	}
	if a.State == Waiting && a.Direction == Crosses && a.Heading == "" {
		a.Heading, _ = DirectionFrom(last, a.Level)
	}
}

func (a *Alert) reached(last decimal.Decimal) bool {
	down, up := a.Level, a.Level
	direction := a.Direction
	switch direction {
	case Crosses:
		direction = a.Heading
	case Moves:
		down, up = a.ends()
	}
	rose, fell := last.GreaterThanOrEqual(up), last.LessThanOrEqual(down)
	switch direction {
	case Rises:
		return rose
	case Falls:
		return fell
	case Moves:
		return rose || fell
	}
	return false
}

// wentBack reports whether the price is Again away from the level at which the
// alert rang, on the side it came from; for Crosses, on either side.
func (a *Alert) wentBack(last decimal.Decimal) bool {
	level, fell := a.Level, a.Direction == Falls
	switch a.Direction {
	case Crosses:
		return last.Sub(level).Abs().GreaterThanOrEqual(a.Again.Points(level))
	case Moves:
		down, up := a.ends()
		if level = up; a.RangPrice.LessThanOrEqual(down) {
			level, fell = down, true
		}
	}
	way := level.Sub(last)
	if fell {
		way = way.Neg()
	}
	return way.GreaterThanOrEqual(a.Again.Points(level))
}

// watches reports whether the alert needs prices.
func (a *Alert) watches() bool { return a.State == Waiting || a.Again.IsSet() }

// Condition says what the alert waits for, such as "rises to 1,550.00", "crosses
// 1,500.00" or "moves 2% from 1,480.00, to 1,450.40 or 1,509.60".
func (a Alert) Condition() string {
	if a.Direction == Crosses {
		return "crosses " + a.price(a.Level)
	}
	to := a.level(a.Level)
	if a.Direction == Moves {
		down, up := a.ends()
		to = a.level(down) + " or " + a.level(up)
	}
	return string(a.Direction) + a.from() + " to " + to
}

// Event says what the price did when the alert rang, such as "NSE:ABC rose to
// 1,550.00." It holds nothing private.
func (a Alert) Event() string {
	level, did := a.Level, "rose"
	switch a.Direction {
	case Falls:
		did = "fell"
	case Crosses:
		return a.Name() + " crossed " + a.price(level) + "."
	case Moves:
		down, up := a.ends()
		if level = up; a.RangPrice.LessThanOrEqual(down) {
			level, did = down, "fell"
		}
	}
	return a.Name() + " " + did + a.from() + " to " + a.level(level) + "."
}

func (a *Alert) from() string {
	if a.Percent.IsZero() {
		return ""
	}
	return " " + a.Percent.String() + "% from " + a.price(a.Base) + ","
}

// level writes a price at which the alert rings. One that comes from a percentage
// has more decimals than any price, so it is written with those of Base.
func (a *Alert) level(price decimal.Decimal) string {
	if !a.Percent.IsZero() {
		price = price.Round(max(2, -a.Base.Exponent()))
	}
	return a.price(price)
}

func (a *Alert) price(price decimal.Decimal) string {
	return market.Instrument{Ref: a.Ref}.FormatPrice(price)
}

// message is what goes out through a messaging service.
func (a Alert) message() string {
	text := "OpenAlgo alert: " + a.Event() + " The last price was " + a.price(a.RangPrice) + " at " + a.RangAt.Local().Format("15:04:05 MST") + "."
	if a.Note != "" {
		text += "\n" + a.Note
	}
	return text
}
