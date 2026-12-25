package trade

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/wire"
	"github.com/shopspring/decimal"
)

// quoteFields are the prices of one instrument in a quote reply.
type quoteFields struct {
	Last   wire.Number `json:"ltp"`
	Bid    wire.Number `json:"bid"`
	Ask    wire.Number `json:"ask"`
	Volume wire.Number `json:"volume"`
}

func (f quoteFields) quote(ref market.Ref, at time.Time) Quote {
	return Quote{
		Ref:    ref,
		Last:   f.Last.Positive(),
		Bid:    f.Bid.Positive(),
		Ask:    f.Ask.Positive(),
		Volume: runningTotal(f.Volume),
		At:     at,
	}
}

// runningTotal reads a day's volume. A negative one is a placeholder.
func runningTotal(n wire.Number) decimal.NullDecimal {
	if n.Decimal.IsNegative() {
		return decimal.NullDecimal{}
	}
	return n.NullDecimal
}

func refBody(ref market.Ref) map[string]any {
	return map[string]any{"symbol": ref.Symbol, "exchange": ref.Exchange}
}

// Quote implements Gateway.
func (c *Client) Quote(ctx context.Context, ref market.Ref) (Quote, error) {
	var reply struct {
		Data *quoteFields `json:"data"`
	}
	got, err := c.read(ctx, quickRead, "/quotes", refBody(ref), &reply)
	switch {
	case err != nil:
		return Quote{}, err
	case reply.Data == nil:
		return Quote{}, errBadReply
	}
	return reply.Data.quote(ref, got.at), nil
}

// Quotes implements Gateway.
func (c *Client) Quotes(ctx context.Context, refs []market.Ref) (map[market.Ref]Quote, error) {
	symbols := make([]map[string]any, 0, len(refs))
	for _, ref := range refs {
		symbols = append(symbols, refBody(ref))
	}
	var reply struct {
		Results []json.RawMessage `json:"results"`
	}
	got, err := c.read(ctx, quickRead, "/multiquotes", map[string]any{"symbols": symbols}, &reply)
	if err != nil {
		return nil, err
	}
	quotes := map[market.Ref]Quote{}
	for _, data := range reply.Results {
		// Some brokers put the prices beside the symbol, others inside data.
		var row struct {
			Symbol   wire.Text `json:"symbol"`
			Exchange wire.Text `json:"exchange"`
			quoteFields
			Data *quoteFields `json:"data"`
		}
		if wire.Decode(data, &row) != nil {
			continue
		}
		fields := row.quoteFields
		if row.Data != nil {
			fields = *row.Data
		}
		ref := market.Ref{Exchange: string(row.Exchange), Symbol: string(row.Symbol)}
		quote := fields.quote(ref, got.at)
		if quote.Last.IsPositive() || quote.Bid.IsPositive() || quote.Ask.IsPositive() {
			quotes[ref] = quote
		}
	}
	return quotes, nil
}

// Depth implements Gateway.
func (c *Client) Depth(ctx context.Context, ref market.Ref) (Depth, error) {
	var reply struct {
		Data *struct {
			Last wire.Number   `json:"ltp"`
			Bids []LevelFields `json:"bids"`
			Asks []LevelFields `json:"asks"`
		} `json:"data"`
	}
	got, err := c.read(ctx, quickRead, "/depth", refBody(ref), &reply)
	switch {
	case err != nil:
		return Depth{}, err
	case reply.Data == nil:
		return Depth{}, errBadReply
	}
	return Depth{
		Ref:  ref,
		Last: reply.Data.Last.Positive(),
		Bids: BidLevels(reply.Data.Bids),
		Asks: AskLevels(reply.Data.Asks),
		At:   got.at,
	}, nil
}

// LevelFields is one line of an order book as the server writes it, in a depth
// reply and in a depth frame of the stream.
type LevelFields struct {
	Price    wire.Number `json:"price"`
	Quantity wire.Number `json:"quantity"`
}

// BidLevels leaves out the lines without a price, which only fill up the list,
// and puts the highest price first.
func BidLevels(fields []LevelFields) []Level {
	return levels(fields, func(a, b Level) int { return b.Price.Cmp(a.Price) })
}

// AskLevels does the same with the lowest price first.
func AskLevels(fields []LevelFields) []Level {
	return levels(fields, func(a, b Level) int { return a.Price.Cmp(b.Price) })
}

func levels(fields []LevelFields, order func(a, b Level) int) []Level {
	var out []Level
	for _, f := range fields {
		if price := f.Price.Positive(); price.IsPositive() {
			out = append(out, Level{Price: price, Quantity: f.Quantity.Positive()})
		}
	}
	slices.SortStableFunc(out, order)
	return out
}

// History implements Gateway.
func (c *Client) History(ctx context.Context, request HistoryRequest) ([]market.Candle, error) {
	body := refBody(request.Ref)
	body["interval"] = request.Interval.Code
	body["start_date"] = request.From.String()
	body["end_date"] = request.To.String()
	var reply struct {
		Data []json.RawMessage `json:"data"`
	}
	if _, err := c.read(ctx, heavyRead, "/history", body, &reply); err != nil {
		return nil, err
	}
	zone := market.Lookup(request.Exchange).Location
	var candles []market.Candle
	for _, data := range reply.Data {
		var row struct {
			Time   wire.Text   `json:"timestamp"`
			Open   wire.Number `json:"open"`
			High   wire.Number `json:"high"`
			Low    wire.Number `json:"low"`
			Close  wire.Number `json:"close"`
			Volume wire.Number `json:"volume"`
		}
		if wire.Decode(data, &row) != nil {
			continue
		}
		start, ok := parseTime(string(row.Time), zone)
		candle := market.Candle{
			Start: start, Open: row.Open.Positive(), High: row.High.Positive(),
			Low: row.Low.Positive(), Close: row.Close.Positive(), Volume: runningTotal(row.Volume),
		}
		if ok && candle.Open.IsPositive() && candle.High.IsPositive() && candle.Low.IsPositive() && candle.Close.IsPositive() {
			candles = append(candles, candle)
		}
	}
	return candles, nil
}

// parseTime reads the time of a candle: seconds or milliseconds since 1970, or
// a text. A text without a time zone is in the exchange's.
func parseTime(text string, zone *time.Location) (time.Time, bool) {
	if number, err := decimal.NewFromString(text); err == nil {
		return wire.Time(wire.Number{NullDecimal: decimal.NewNullDecimal(number)})
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", time.DateTime, "2006-01-02 15:04", time.DateOnly} {
		if t, err := time.ParseInLocation(layout, text, zone); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Intervals implements Gateway.
func (c *Client) Intervals(ctx context.Context) ([]market.Interval, error) {
	var reply struct {
		Data map[string][]wire.Text `json:"data"`
	}
	if _, err := c.read(ctx, quickRead, "/intervals", nil, &reply); err != nil {
		return nil, err
	}
	var intervals []market.Interval
	for _, codes := range reply.Data {
		for _, code := range codes {
			if interval, ok := market.ParseInterval(string(code)); ok {
				intervals = append(intervals, interval)
			}
		}
	}
	// A day and longer have no length. They come last, in calendar order.
	calendar := []string{"D", "W", "M", "Q", "Y"}
	slices.SortFunc(intervals, func(a, b market.Interval) int {
		if a.Intraday() != b.Intraday() {
			if a.Intraday() {
				return -1
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(a.Length, b.Length),
			cmp.Compare(slices.Index(calendar, a.Code), slices.Index(calendar, b.Code)),
			cmp.Compare(a.Code, b.Code),
		)
	})
	return slices.Compact(intervals), nil
}

// Expiries implements Gateway.
func (c *Client) Expiries(ctx context.Context, underlying market.Ref, kind market.Kind) ([]market.Date, error) {
	body := refBody(underlying)
	body["instrumenttype"] = "options"
	if kind == market.KindFuture {
		body["instrumenttype"] = "futures"
	}
	var reply struct {
		Data []wire.Text `json:"data"`
	}
	if _, err := c.read(ctx, quickRead, "/expiry", body, &reply); err != nil {
		return nil, err
	}
	var expiries []market.Date
	for _, text := range reply.Data {
		if expiry, err := market.ParseExpiry(string(text)); err == nil {
			expiries = append(expiries, expiry)
		}
	}
	slices.SortFunc(expiries, compareDates)
	return slices.Compact(expiries), nil
}

func compareDates(a, b market.Date) int {
	switch {
	case a.Before(b):
		return -1
	case b.Before(a):
		return 1
	}
	return 0
}

// OptionChain implements Gateway.
func (c *Client) OptionChain(ctx context.Context, request ChainRequest) (OptionChain, error) {
	body := map[string]any{
		"underlying":  request.Underlying,
		"exchange":    request.Exchange,
		"expiry_date": request.Expiry.Compact(),
	}
	if request.Strikes > 0 {
		body["strike_count"] = request.Strikes
	}
	type leg struct {
		Symbol   wire.Text   `json:"symbol"`
		LotSize  wire.Number `json:"lotsize"`
		TickSize wire.Number `json:"tick_size"`
		quoteFields
	}
	var reply struct {
		Underlying        wire.Text   `json:"underlying"`
		ReferenceSymbol   wire.Text   `json:"underlying_symbol"`
		ReferenceExchange wire.Text   `json:"underlying_exchange"`
		ReferencePrice    wire.Number `json:"underlying_ltp"`
		Chain             []struct {
			Strike wire.Number `json:"strike"`
			Call   *leg        `json:"ce"`
			Put    *leg        `json:"pe"`
		} `json:"chain"`
	}
	if _, err := c.read(ctx, chainRead, "/optionchain", body, &reply); err != nil {
		return OptionChain{}, err
	}

	chain := OptionChain{
		Underlying:     cmp.Or(string(reply.Underlying), request.Underlying),
		Expiry:         request.Expiry,
		Reference:      market.Ref{Exchange: string(reply.ReferenceExchange), Symbol: string(reply.ReferenceSymbol)},
		ReferencePrice: reply.ReferencePrice.Positive(),
	}
	convert := func(l *leg, right market.Right, strike decimal.Decimal) *ChainLeg {
		if l == nil || l.Symbol == "" {
			return nil
		}
		return &ChainLeg{
			Instrument: market.NewInstrument(market.Row{
				Symbol: string(l.Symbol), Exchange: request.Exchange, Type: string(right),
				Expiry: request.Expiry.Compact(), Strike: strike,
				LotSize: l.LotSize.Positive(), TickSize: l.TickSize.Positive(),
			}),
			Last: l.Last.Positive(), Bid: l.Bid.Positive(), Ask: l.Ask.Positive(),
		}
	}
	for _, row := range reply.Chain {
		strike := row.Strike.Positive()
		if !strike.IsPositive() {
			continue
		}
		chain.Rows = append(chain.Rows, ChainRow{
			Strike: strike,
			Call:   convert(row.Call, market.Call, strike),
			Put:    convert(row.Put, market.Put, strike),
		})
	}
	slices.SortStableFunc(chain.Rows, func(a, b ChainRow) int { return a.Strike.Cmp(b.Strike) })
	return chain, nil
}

// instrumentFields is one row of a search, or the answer about one symbol.
type instrumentFields struct {
	Symbol    wire.Text   `json:"symbol"`
	Exchange  wire.Text   `json:"exchange"`
	Type      wire.Text   `json:"instrumenttype"`
	Expiry    wire.Text   `json:"expiry"`
	Strike    wire.Number `json:"strike"`
	LotSize   wire.Number `json:"lotsize"`
	TickSize  wire.Number `json:"tick_size"`
	FreezeQty wire.Number `json:"freeze_qty"`
}

func (f instrumentFields) instrument() market.Instrument {
	return market.NewInstrument(market.Row{
		Symbol: string(f.Symbol), Exchange: string(f.Exchange), Type: string(f.Type), Expiry: string(f.Expiry),
		Strike: f.Strike.Positive(), LotSize: f.LotSize.Positive(), TickSize: f.TickSize.Positive(), FreezeQty: f.FreezeQty.Positive(),
	})
}

// Search implements Gateway.
func (c *Client) Search(ctx context.Context, text, exchange string) ([]market.Instrument, error) {
	body := map[string]any{"query": text}
	if exchange != "" {
		body["exchange"] = exchange
	}
	var reply struct {
		Data []json.RawMessage `json:"data"`
	}
	if _, err := c.read(ctx, heavyRead, "/search", body, &reply); err != nil {
		return nil, err
	}
	var found []market.Instrument
	for _, data := range reply.Data {
		var row instrumentFields
		if wire.Decode(data, &row) == nil && row.Symbol != "" && row.Exchange != "" {
			found = append(found, row.instrument())
		}
	}
	return found, nil
}

// Instrument implements Gateway.
func (c *Client) Instrument(ctx context.Context, ref market.Ref) (market.Instrument, error) {
	var reply struct {
		Data instrumentFields `json:"data"`
	}
	if _, err := c.read(ctx, quickRead, "/symbol", refBody(ref), &reply); err != nil {
		return market.Instrument{}, err
	}
	// An order names the contract on screen, so the details must be of that one.
	if string(reply.Data.Symbol) != ref.Symbol || string(reply.Data.Exchange) != ref.Exchange {
		return market.Instrument{}, errBadReply
	}
	return reply.Data.instrument(), nil
}

// Timings implements Gateway.
func (c *Client) Timings(ctx context.Context, date market.Date) ([]market.Session, error) {
	var reply struct {
		Data []struct {
			Exchange wire.Text   `json:"exchange"`
			Start    wire.Number `json:"start_time"`
			End      wire.Number `json:"end_time"`
		} `json:"data"`
	}
	if _, err := c.read(ctx, quickRead, "/market/timings", map[string]any{"date": date.String()}, &reply); err != nil {
		return nil, err
	}
	var sessions []market.Session
	for _, row := range reply.Data {
		opens, ok1 := wire.Time(row.Start)
		closes, ok2 := wire.Time(row.End)
		if row.Exchange != "" && ok1 && ok2 && closes.After(opens) {
			sessions = append(sessions, market.Session{Exchange: string(row.Exchange), Open: opens, Close: closes})
		}
	}
	return sessions, nil
}
