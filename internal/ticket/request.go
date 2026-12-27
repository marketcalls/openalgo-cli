package ticket

import (
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Request is one thing a trader can ask for. The types below are all there are.
// Leave every Mode in them empty: Review fills in the mode it shows.
type Request interface{ request() }

// Place is one new order.
type Place struct{ Order trade.NewOrder }

// Modify changes a resting order. Only price, trigger, quantity and price type may
// differ from Was. The quantity must stay while part of the order is filled, or
// while Was.Filled is not known and the order is not new: brokers disagree on
// whether it then means the whole or the rest. It is refused once the order at the
// server is not like Was any more.
type Modify struct {
	Was   trade.OrderRow
	Order trade.NewOrder
}

// Cancel cancels a resting order.
type Cancel struct{ Order trade.OrderRow }

// MaxCancels is how many orders one CancelAll cancels.
const MaxCancels = 50

// CancelAll cancels the open orders of the order book, one request for each. Leave it
// empty: Review fills it from the first order book that was asked for after it began,
// whatever is in it before. From then on no order is added to it, and only the figures
// of its rows change.
type CancelAll struct {
	// Orders are the orders in the order in which they are cancelled. One that has ended
	// since is still listed, and nothing is sent for it.
	Orders []trade.OrderRow
	// More is how many open orders there were above MaxCancels.
	More int
}

// MaxCloses is how many positions one CloseAll lists.
const MaxCloses = 25

// CloseAll closes the open positions at the market, one after the other. The open orders of
// a position are cancelled first, and it is closed once they are known to have ended. Leave
// it empty: Review fills it from the first books that were asked for after it began, whatever
// is in it before. From then on nothing is added to it, and only the figures change.
type CloseAll struct {
	// Positions are in the order in which they are closed: the short ones first, and among
	// those of one side the ones without orders of their own.
	Positions []SweepPosition
	// More is how many open positions there were above MaxCloses.
	More int
}

// SweepPosition is one position of a CloseAll.
type SweepPosition struct {
	trade.Position
	// Orders are its own open orders. Each is cancelled before the position is closed. One
	// that has ended since is still listed, and nothing is sent for it.
	Orders []trade.OrderRow
	// Closed is true once the position is flat. Its orders are cancelled all the same, since
	// they could open a new one.
	Closed bool
	// Stays is why the position is left as it is, with its orders, or "". It can change while
	// the review is open.
	Stays string
	// Changes counts how often the position turned around, or moved to those that stay or
	// back. The trader has to look at it again after each.
	Changes int
}

// Sent reports whether anything is sent for the position.
func (p SweepPosition) Sent() bool {
	return p.Stays == "" && (!p.Closed || slices.ContainsFunc(p.Orders, func(o trade.OrderRow) bool { return !o.Status.Ended() }))
}

// Close closes a whole position at the market. The server reads the position and
// sends its opposite, so it cannot open a new one. It has no quantity on purpose. One
// that is larger than a single order may be is refused: use ClosePieces for it. For a
// coin it sells the whole free balance, so call it "Sell all" there.
type Close struct{ Position trade.Position }

// PlaceBasket sends several orders together, such as the legs of an options
// strategy. Each names its exact contract: the server is never asked to choose a
// strike, because the review could then not show what is bought.
type PlaceBasket struct{ Legs []trade.NewOrder }

// PlaceSplit sends one order in pieces, for a quantity above the freeze limit.
type PlaceSplit struct {
	Order trade.NewOrder
	Piece decimal.Decimal
}

// PlaceGTT leaves a standing order at the broker.
type PlaceGTT struct{ Order trade.NewGTT }

// ModifyGTT replaces prices and quantity of a standing order. Contract, side,
// product and kind must be those of Was. It is refused like Modify, and for an Uneven one.
type ModifyGTT struct {
	Was   trade.GTT
	Order trade.NewGTT
}

// CancelGTT cancels a standing order.
type CancelGTT struct{ Was trade.GTT }

// StartStrategy starts a run. Mode has no default: the trader chooses it in the
// form, and trade.RunLive sends real orders whatever the mode of the server is.
type StartStrategy struct {
	Strategy trade.Strategy
	Mode     trade.RunMode
}

// StopStrategy closes every open leg of a run at the market. Run is the run on
// screen; when another one is running by the time of the review, it is blocked.
type StopStrategy struct {
	Strategy trade.Strategy
	Run      trade.StrategyRun
}

// Guard is how long the review of a request has to be on screen before it can be confirmed.
func Guard(request Request) time.Duration {
	if sweeps(request) {
		return SweepGuardTime
	}
	return GuardTime
}

// sweeps reports whether a request is about many orders or positions, each with requests of
// its own.
func sweeps(request Request) bool {
	switch request.(type) {
	case CancelAll, CloseAll:
		return true
	}
	return false
}

// ModeOf is the mode in which a request takes effect. A run of a strategy has its
// own, and everything else follows the server.
func ModeOf(request Request, server trade.Mode) trade.Mode {
	switch r := request.(type) {
	case StartStrategy:
		return RunMode(r.Mode)
	case StopStrategy:
		return RunMode(r.Run.Mode)
	}
	return server
}

// RunMode is the mode of the orders that a run sends.
func RunMode(run trade.RunMode) trade.Mode {
	switch run {
	case trade.RunLive:
		return trade.ModeLive
	case trade.RunSandbox:
		return trade.ModeSandbox
	}
	return trade.ModeUnknown
}

func (Place) request()         {}
func (Modify) request()        {}
func (Cancel) request()        {}
func (CancelAll) request()     {}
func (Close) request()         {}
func (CloseAll) request()      {}
func (PlaceBasket) request()   {}
func (PlaceSplit) request()    {}
func (PlaceGTT) request()      {}
func (ModifyGTT) request()     {}
func (CancelGTT) request()     {}
func (StartStrategy) request() {}
func (StopStrategy) request()  {}

// Contracts lists the instruments a request is about, in the order of its legs. A
// ticket names them in desk.Needs.Details and Prices. It is empty for a strategy.
func Contracts(request Request) []market.Ref {
	switch r := request.(type) {
	case Place:
		return []market.Ref{r.Order.Ref}
	case Modify:
		return []market.Ref{r.Was.Ref}
	case Cancel:
		return []market.Ref{r.Order.Ref}
	case CancelAll:
		refs := make([]market.Ref, len(r.Orders))
		for i, o := range r.Orders {
			refs[i] = o.Ref
		}
		return refs
	case CloseAll:
		refs := make([]market.Ref, len(r.Positions))
		for i, p := range r.Positions {
			refs[i] = p.Ref
		}
		return refs
	case Close:
		return []market.Ref{r.Position.Ref}
	case PlaceBasket:
		refs := make([]market.Ref, len(r.Legs))
		for i, leg := range r.Legs {
			refs[i] = leg.Ref
		}
		return refs
	case PlaceSplit:
		return []market.Ref{r.Order.Ref}
	case PlaceGTT:
		return []market.Ref{r.Order.Ref}
	case ModifyGTT:
		return []market.Ref{r.Was.Ref}
	case CancelGTT:
		return []market.Ref{r.Was.Ref}
	}
	return nil
}

// Field is one input of a ticket.
type Field uint8

// The fields a Problem can belong to.
const (
	FieldNone Field = iota // the request as a whole
	FieldContract
	FieldSide
	FieldProduct
	FieldPriceType
	FieldQuantity
	FieldPrice
	FieldTrigger
	FieldDisclosed
	FieldPiece
	FieldBelow // the lower trigger of a standing order, or its limit
	FieldAbove
	FieldRunMode
)

// Problem is why a request may not be sent. The form marks Field and shows Text.
//
// Text may hold a figure of the account, or a text of the server. Private is then set,
// and Hidden is what to show in its place while the privacy switch is on.
//
// Check finds at least these: no contract, or one that cannot be traded; a product
// the exchange does not have; a quantity that is not above zero, not whole lots,
// above the freeze limit (say "split it"), or a fraction in sandbox mode, in a
// split or in a disclosed quantity; a price or trigger that is missing, not wanted
// by the price type, or no multiple of the tick; a stop whose limit is on the wrong
// side of its trigger; a disclosed quantity above the quantity; a basket that is
// empty, too long, or names a symbol twice, even on two exchanges; more pieces than
// allowed; a standing order with MIS, or with triggers on the wrong side of the last
// price or of each other; a change that changes nothing, or
// something that cannot be changed, which in sandbox mode includes the price type; a
// change of something that is not as in Was any more; an order that has ended; a row
// that is from the other mode; a strategy that runs already, that starts by a signal,
// or that has no permission for live runs.
//
// A detail that is not known yet, such as the lot size, is no problem while the
// form is open. Review blocks when it is still missing after DetailsTime.
type Problem struct {
	// Leg is the index in PlaceBasket.Legs, and 0 for every other request.
	Leg     int
	Field   Field
	Text    string
	Private bool
	Hidden  string
}
