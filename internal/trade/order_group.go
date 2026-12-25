package trade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/marketcalls/openalgo-cli/internal/wire"
	"github.com/shopspring/decimal"
)

// PlaceBasket implements Tickets.
func (c *Client) PlaceBasket(ctx context.Context, basket Basket) GroupResult {
	if err := basket.check(); err != nil {
		return GroupResult{OrderResult: notSent(err)}
	}
	legs := make([]LegResult, len(basket.Legs))
	orders := make([]map[string]any, len(basket.Legs))
	bySymbol := map[string]int{}
	for i, order := range basket.Legs {
		legs[i] = LegResult{Ref: order.Ref, Quantity: order.Quantity}
		orders[i] = order.body()
		bySymbol[order.Symbol] = i
	}
	return c.sendGroup(ctx, "/basketorder", map[string]any{"orders": orders}, basket.Mode, legs, func(row groupRow) (int, bool) {
		i, ok := bySymbol[string(row.Symbol)]
		return i, ok
	})
}

func (b Basket) check() error {
	switch {
	case !b.Mode.known():
		return errNoMode
	case len(b.Legs) == 0:
		return errors.New("the basket is empty")
	case len(b.Legs) > MaxBasketLegs:
		return fmt.Errorf("the basket has more than %d orders", MaxBasketLegs)
	}
	symbols := map[string]bool{}
	for i, order := range b.Legs {
		if err := order.check(); err != nil {
			return fmt.Errorf("order %d: %w", i+1, err)
		}
		if order.Mode != b.Mode {
			return errors.New("the orders of the basket are for different modes")
		}
		if symbols[order.Symbol] {
			return fmt.Errorf("%s is in the basket twice, and the reply could not tell them apart", order.Symbol)
		}
		symbols[order.Symbol] = true
	}
	return nil
}

// PlaceSplit implements Tickets.
func (c *Client) PlaceSplit(ctx context.Context, split Split) GroupResult {
	pieces, err := split.pieces()
	if err != nil {
		return GroupResult{OrderResult: notSent(err)}
	}
	legs := make([]LegResult, len(pieces))
	for i, quantity := range pieces {
		legs[i] = LegResult{Ref: split.Ref, Quantity: quantity}
	}
	body := split.body()
	body["splitsize"] = number(split.Piece)
	return c.sendGroup(ctx, "/splitorder", body, split.Mode, legs, func(row groupRow) (int, bool) {
		number := row.Number.Positive()
		if !number.IsInteger() || !number.IsPositive() || number.GreaterThan(decimal.NewFromInt(int64(len(legs)))) {
			return 0, false
		}
		return int(number.IntPart()) - 1, true
	})
}

// pieces returns the quantity of each order the server makes of the split: as many
// whole pieces as there are, and then the rest.
func (s Split) pieces() ([]decimal.Decimal, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	switch {
	case !s.Quantity.IsInteger() || !s.Piece.IsInteger():
		return nil, errors.New("only whole quantities can be split")
	case !s.Piece.IsPositive():
		return nil, errors.New("the size of the pieces is not set")
	case !s.Disclosed.IsZero():
		return nil, errors.New("an order that is split cannot hide a part of its quantity")
	}
	count, rest := s.Quantity.QuoRem(s.Piece, 0)
	if count.GreaterThan(decimal.NewFromInt(MaxPieces)) || count.Equal(decimal.NewFromInt(MaxPieces)) && rest.IsPositive() {
		return nil, fmt.Errorf("that makes more than %d pieces", MaxPieces)
	}
	pieces := slices.Repeat([]decimal.Decimal{s.Piece}, int(count.IntPart()))
	if rest.IsPositive() {
		pieces = append(pieces, rest)
	}
	return pieces, nil
}

// statusError is the status field of an answer that is an error.
const statusError = "error"

// groupRow is what the server says about one order of a group.
type groupRow struct {
	Symbol  wire.Text   `json:"symbol"`    // of a basket
	Number  wire.Number `json:"order_num"` // of a split, from 1
	Status  wire.Text   `json:"status"`
	OrderID wire.Text   `json:"orderid"`
	Message wire.Text   `json:"message"`
}

// sendGroup sends a request that makes several orders. legs has them in the order of
// the result, and find says which of them a row of the reply is about.
func (c *Client) sendGroup(ctx context.Context, path string, body map[string]any, asked Mode, legs []LegResult, find func(groupRow) (int, bool)) GroupResult {
	body["strategy"] = c.strategy
	result, reply := c.post(ctx, groupTimeout, path, body)
	group := GroupResult{OrderResult: result, Legs: legs}
	for i := range legs {
		legs[i].Message = "OpenAlgo did not say what became of this order"
	}
	if reply == nil {
		if result.Outcome == OutcomeNotSent {
			group.Legs = nil
		}
		return group
	}

	// The rows count only when the reply names a mode this program knows.
	var answers []groupRow
	if reply.success && !reply.queued && reply.mode.known() && json.Unmarshal(reply.fields["results"], &answers) != nil {
		answers = nil
	}
	switch outcome := reply.outcomeOfTicket(asked); {
	case len(answers) > 0 && reply.mode == asked:
		group.Outcome = OutcomeAccepted
	case len(answers) > 0:
		group.Outcome = OutcomeWrongMode
	case outcome == OutcomeQueued:
		group.Outcome, group.PendingID, group.Legs = OutcomeQueued, reply.pendingID, nil
	case outcome == OutcomeNotSent:
		group.Outcome, group.Legs = OutcomeNotSent, nil
	}
	if group.Message == "" && group.Outcome != OutcomeAccepted {
		group.Message = reply.explainGroup(group.Outcome)
	}

	named := make([]int, len(legs))
	for _, row := range answers {
		i, ok := find(row)
		if !ok {
			continue
		}
		named[i]++
		legs[i].Outcome, legs[i].Refused = row.outcome(reply.mode)
		legs[i].OrderID, legs[i].Message = "", c.clean(string(row.Message))
		if legs[i].Outcome == OutcomeAccepted {
			legs[i].OrderID = string(row.OrderID)
		} else if legs[i].Message == "" {
			legs[i].Message = "OpenAlgo gave no reason"
		}
	}
	for i, times := range named {
		if times > 1 {
			legs[i] = LegResult{Ref: legs[i].Ref, Quantity: legs[i].Quantity, Message: "OpenAlgo gave more than one answer for this order"}
		}
	}
	return group
}

func (r *ticketReply) explainGroup(outcome Outcome) string {
	if r.success && outcome == OutcomeUnknown {
		return "the server reported success but not what became of the orders"
	}
	return r.explain(outcome)
}

// legRefusals are the texts that prove for one order of a group that it was not
// placed. There is no HTTP status to go with them.
var legRefusals = regexp.MustCompile(`^OpenAlgo is pacing requests to stay within your broker's rate limit, and this one would have had to wait too long for its turn\.` +
	`|OpenAlgo has already used that allowance for now\. This order was not sent\.` +
	`|^Missing mandatory field\(s\): ` +
	`|^Invalid (?:exchange|action|price type|product type)\. Must be one of: `)

func (r groupRow) outcome(mode Mode) (outcome Outcome, refused bool) {
	switch {
	case r.Status == statusSuccess && r.OrderID != "":
		return OutcomeAccepted, false
	case r.Status == statusError && (mode == ModeSandbox || legRefusals.MatchString(string(r.Message))):
		return OutcomeNotSent, false
	}
	return OutcomeUnknown, r.Status == statusError && !noReason.MatchString(string(r.Message))
}
