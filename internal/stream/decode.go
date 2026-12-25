package stream

import (
	"encoding/json"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/marketcalls/openalgo-cli/internal/wire"
	"github.com/shopspring/decimal"
)

// frame is anything the server sends, except an order update, whose fields
// trade.ParseOrder reads.
type frame struct {
	Type          wire.Text       `json:"type"`
	Status        wire.Text       `json:"status"`
	Code          wire.Text       `json:"code"`
	Message       wire.Text       `json:"message"`
	RequestID     wire.Text       `json:"request_id"`
	Mode          wire.Text       `json:"mode"`
	Symbol        wire.Text       `json:"symbol"`
	Exchange      wire.Text       `json:"exchange"`
	Data          json.RawMessage `json:"data"`
	Subscriptions json.RawMessage `json:"subscriptions"`
}

// priceFields are the prices in a frame. Brokers use different names.
type priceFields struct {
	Last         wire.Number     `json:"ltp"`
	Volume       wire.Number     `json:"volume"`
	Time         wire.Number     `json:"timestamp"`
	BidPrice     wire.Number     `json:"bid_price"`
	AskPrice     wire.Number     `json:"ask_price"`
	Bid          wire.Number     `json:"bid"`
	Ask          wire.Number     `json:"ask"`
	BestBidPrice wire.Number     `json:"best_bid_price"`
	BestAskPrice wire.Number     `json:"best_ask_price"`
	Depth        json.RawMessage `json:"depth"`
}

// bookFields are the two sides of a depth frame, inside depth or beside the
// prices.
type bookFields struct {
	Buy  []trade.LevelFields `json:"buy"`
	Sell []trade.LevelFields `json:"sell"`
	Bids []trade.LevelFields `json:"bids"`
	Asks []trade.LevelFields `json:"asks"`
}

// levelNames are the server's numbers for the levels, which it writes in price
// frames.
var levelNames = map[wire.Text]Level{
	"1": ModeLTP, "2": ModeQuote, "3": ModeDepth,
	ModeLTP: ModeLTP, ModeQuote: ModeQuote, ModeDepth: ModeDepth,
}

// tick reads a price frame. ok is false when there is no price in it.
func (f frame) tick(at time.Time) (t Tick, ok bool) {
	var prices priceFields
	if len(f.Data) == 0 || wire.Decode(f.Data, &prices) != nil {
		return Tick{}, false
	}
	t = Tick{
		Ref:        market.Ref{Exchange: string(f.Exchange), Symbol: string(f.Symbol)},
		Level:      levelNames[f.Mode],
		Last:       prices.Last.Positive(),
		Volume:     prices.Volume.NullDecimal,
		ReceivedAt: at,
	}
	if t.Volume.Decimal.IsNegative() {
		t.Volume = decimal.NullDecimal{}
	}
	t.ServerTime, _ = wire.Time(prices.Time)

	var inside, beside bookFields
	_ = wire.Decode(prices.Depth, &inside)
	_ = wire.Decode(f.Data, &beside)
	t.Bids = trade.BidLevels(longest(inside.Buy, inside.Bids, beside.Bids))
	t.Asks = trade.AskLevels(longest(inside.Sell, inside.Asks, beside.Asks))
	if len(t.Bids) > 0 {
		t.Bid = t.Bids[0].Price
	}
	if len(t.Asks) > 0 {
		t.Ask = t.Asks[0].Price
	}
	if len(t.Bids) == 0 && len(t.Asks) == 0 {
		t.Bid = firstPrice(prices.BidPrice, prices.Bid, prices.BestBidPrice)
		t.Ask = firstPrice(prices.AskPrice, prices.Ask, prices.BestAskPrice)
	}
	return t, t.Last.IsPositive() || t.Bid.IsPositive() || t.Ask.IsPositive()
}

func longest(sides ...[]trade.LevelFields) []trade.LevelFields {
	var out []trade.LevelFields
	for _, side := range sides {
		if len(side) > len(out) {
			out = side
		}
	}
	return out
}

func firstPrice(numbers ...wire.Number) decimal.Decimal {
	for _, n := range numbers {
		if price := n.Positive(); price.IsPositive() {
			return price
		}
	}
	return decimal.Zero
}

// result is what became of one instrument in a request to subscribe.
type result struct {
	Symbol   wire.Text `json:"symbol"`
	Exchange wire.Text `json:"exchange"`
	Status   wire.Text `json:"status"`
	Message  wire.Text `json:"message"`
}
