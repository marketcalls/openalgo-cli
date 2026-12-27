package ticket

import (
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Review is a request on its way to being sent.
type Review struct {
	ID uint64
	// Request is exactly what Confirm sends, with its mode filled in. Show all of
	// it: contract, side, quantity with lots, price type, prices and product, for
	// every leg.
	Request Request
	// Mode is the mode of the server when the review began. Show it as a block that
	// says LIVE or SANDBOX. For a strategy show the block of its run instead, and
	// say that it does not follow the mode of the server.
	Mode  trade.Mode
	State ReviewState
	// Problems is why it is blocked.
	Problems []Problem
	Cost     Cost
	// Warnings has the gravest first.
	Warnings []Warning
	// ChangedAt is when State last changed or a warning above LevelNote was added.
	// Enter counts only from GuardTime after it.
	ChangedAt time.Time
}

// ReviewState is how far a review is.
type ReviewState uint8

const (
	// Checking: details, cost or the order book are still being read. A cancel or a
	// full close is Ready at once, since nothing about them has to be looked up. Only a
	// close that follows another order from here waits until the position book shows
	// what that one did.
	Checking ReviewState = iota
	// Ready: Confirm works, once every warning that must be accepted is.
	Ready
	// Blocked: this review can never be confirmed. Problems says why: the request
	// is not valid, its mode is over, or another window holds the account.
	Blocked
)

// Cost is what a request costs, as far as it is known. It is asked for once for
// each review and never again by a timer.
type Cost struct {
	// Busy is true while margin or charges are on their way.
	Busy bool
	// Value has quantity times price times multiplier for each currency, buys and
	// sells apart. A market order counts at the price it would trade at now: the ask
	// for a buy, the bid for a sell. It is empty when a price or a multiplier is not
	// known.
	Value []Value
	// Margin is what the broker would block. For a change it is that of the whole
	// changed order. The server asks the live broker in sandbox mode too, so say "at
	// the live broker" there. MarginProblem is why it is not known.
	Margin        trade.Margin
	MarginProblem string
	// Charges is an estimate from the plan saved in OpenAlgo: say so. For a group it
	// is the sum of all orders, and not Valid when one is missing. A basket asks for
	// at most five.
	Charges        trade.Charges
	ChargesProblem string
	// Available is the money the desk last read. It is private.
	Available decimal.NullDecimal
}

// Value is an amount of money in one currency. An order whose currency is not known
// has a Value of its own, so that nothing is added to it.
type Value struct {
	Currency string // "" when not known
	Buy      decimal.Decimal
	Sell     decimal.Decimal
}

// Level is how much attention a warning needs.
type Level uint8

const (
	// LevelNote is worth knowing.
	LevelNote Level = iota
	// LevelWarning is probably a mistake.
	LevelWarning
	// LevelMustAccept can do something else than the words of the order say. The
	// trader presses y before Enter works.
	LevelMustAccept
)

// Warning is one thing to know before sending. Show Text; decide nothing by it.
type Warning struct {
	Kind  WarningKind
	Level Level
	Text  string
	// Private is true when Text holds a figure of the account. Hidden is then what to
	// show in its place while the privacy switch is on.
	Private bool
	Hidden  string
	// Accepted is set by Tickets.Accept.
	Accepted bool
}

// WarningKind names a warning. A review has at most one of each.
type WarningKind string

const (
	// WarnClosed (warning): the exchange is closed, so the order may be refused or
	// wait until it opens.
	WarnClosed WarningKind = "market_closed"
	// WarnNoPrice (warning): there is no live price to compare with.
	WarnNoPrice WarningKind = "no_price"
	// WarnFarPrice (warning): a limit buy more than 5% above the last price, or a
	// limit sell more than 5% below it. It would trade at once at a bad price.
	WarnFarPrice WarningKind = "far_price"
	// WarnTriggerPassed (warning): the trigger of a stop order is already reached.
	WarnTriggerPassed WarningKind = "trigger_passed"
	// WarnFunds (warning, private): the margin is more than the money available.
	WarnFunds WarningKind = "funds"
	// WarnCostUnknown (note): margin, charges or value could not be worked out.
	WarnCostUnknown WarningKind = "cost_unknown"
	// WarnMoreThanHeld (warning, private): it sells more than is held, or buys back
	// more than was sold, and so opens a position the other way.
	WarnMoreThanHeld WarningKind = "more_than_held"
	// WarnOtherProduct (warning, private): what it could close is held in another
	// product, so it opens a second position.
	WarnOtherProduct WarningKind = "other_product"
	// WarnSimilar (warning): an order for the same contract, side and quantity was
	// sent from here in the last 10 seconds.
	WarnSimilar WarningKind = "similar"
	// WarnUnknownBefore (must accept, for a new order or run): an earlier one for the
	// same contract and side has no certain outcome yet, or waits for approval. Sending
	// again can double it.
	WarnUnknownBefore WarningKind = "unknown_before"
	// WarnNotTogether (note, for a basket): the server sends buys first, but up to
	// ten at once. A leg can fail while the others are placed.
	WarnNotTogether WarningKind = "not_together"
	// WarnPieces (note, for a split): the pieces are separate orders, and some can
	// fail.
	WarnPieces WarningKind = "pieces"
	// WarnPartFilled (note, private, for a change): how much of the order is filled
	// already. The change is about the rest, and the cost about all of it.
	WarnPartFilled WarningKind = "part_filled"
	// WarnOldBook (warning, for a change of an order): the order book could not be read
	// since the review began, or for a while. A change of the quantity is then blocked.
	WarnOldBook WarningKind = "old_book"
	// WarnDisclosed (note, for a change): the order book does not say whether part
	// of the quantity was hidden. The change shows all of it.
	WarnDisclosed WarningKind = "disclosed"
	// WarnPair (must accept in live mode, for a standing order with two triggers):
	// depending on the broker, it may first open the position at the market, and one
	// side may stay when the other has traded. The server does not say which applies.
	WarnPair WarningKind = "pair"
	// WarnLimitSide (must accept, for a stop with a limit): the limit is on the side of the
	// trigger where it does not trade at once. That can be meant, but it is no stop.
	WarnLimitSide WarningKind = "limit_side"
	// WarnStandingMarket (must accept, for a standing order at the market): some brokers
	// make it a limit order whose limit comes from the price of now, so a stop may not
	// trade when its trigger is reached. The server does not say which applies.
	WarnStandingMarket WarningKind = "standing_market"
	// WarnRunMode (must accept, for a live run): the run sends real orders at once,
	// also while the server is in sandbox mode.
	WarnRunMode WarningKind = "run_mode"
	// WarnStopMarket (note, for stopping a strategy): every open leg is closed at
	// the market.
	WarnStopMarket WarningKind = "stop_market"
	// WarnOrdersLeft (warning, for a full close): other orders on the contract stay
	// open and can open a new position.
	WarnOrdersLeft WarningKind = "orders_left"
	// WarnOvershoot (must accept, for a split that closes a position): the pieces are
	// plain orders, which open a position the other way if this one changes first.
	WarnOvershoot WarningKind = "overshoot"
	// WarnStopsGo (must accept, for cancelling all): some of the orders are stops of open
	// positions, which have none then.
	WarnStopsGo WarningKind = "stops_go"
	// WarnStrategies (warning for cancelling all, must accept for closing all): strategies
	// are running. Their orders can be in the list, and they can send new ones: an exit that
	// comes after its position was closed opens another.
	WarnStrategies WarningKind = "strategies"
	// WarnAppeared (warning, for cancelling or closing all): what came after the list was
	// made stays open.
	WarnAppeared WarningKind = "appeared"
	// WarnMore (warning, for cancelling or closing all): there is more than one list holds,
	// or something that cannot be cancelled or closed from here.
	WarnMore WarningKind = "more"
	// WarnNotRead (warning, for cancelling or closing all): the positions, the standing
	// orders or the strategies could not be read, so what they would say is not known.
	WarnNotRead WarningKind = "not_read"
	// WarnStanding (note, for cancelling all): standing orders stay.
	WarnStanding WarningKind = "standing"
	// WarnGap (warning, for closing all): positions have open orders of their own, which are
	// cancelled first.
	WarnGap WarningKind = "gap"
	// WarnOthersOpen (warning, for closing all): open orders on other contracts, or on another
	// product of the same one, stay and can
	// open a new position.
	WarnOthersOpen WarningKind = "others_open"
	// WarnEmptyBook (warning, for closing all): the order book lists nothing at all, which
	// many brokers also answer when it could not be read.
	WarnEmptyBook WarningKind = "empty_book"
	// WarnSellAll (must accept, for closing a coin): it sells the whole free balance.
	WarnSellAll WarningKind = "sell_all"
	// WarnApproval (must accept, for a new order): the server kept an earlier one for
	// approval, so this one will not be placed at once either.
	WarnApproval WarningKind = "approval"
)
