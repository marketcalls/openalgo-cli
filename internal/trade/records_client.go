package trade

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/wire"
	"github.com/shopspring/decimal"
)

var _ Records = (*Client)(nil)

// readBook reads something that belongs to the account of one mode.
func (c *Client) readBook(ctx context.Context, path string, body map[string]any, v any) (Book, answer) {
	sent := time.Now()
	got, err := c.read(ctx, heavyRead, path, body, v)
	return Book{Mode: got.mode, SentAt: sent, At: got.at, Err: err}, got
}

// Funds implements Records.
func (c *Client) Funds(ctx context.Context) Funds {
	var reply struct {
		Data struct {
			Available    wire.Number `json:"availablecash"`
			Collateral   wire.Number `json:"collateral"`
			Used         wire.Number `json:"utiliseddebits"`
			Realized     wire.Number `json:"m2mrealized"`
			Unrealized   wire.Number `json:"m2munrealized"`
			ChargesToday wire.Number `json:"today_charges"`
		} `json:"data"`
	}
	book, _ := c.readBook(ctx, "/funds", nil, &reply)
	data := reply.Data
	funds := Funds{
		Book: book, Available: data.Available.NullDecimal, Collateral: data.Collateral.NullDecimal, Used: data.Used.NullDecimal,
		Realized: data.Realized.NullDecimal, Unrealized: data.Unrealized.NullDecimal, ChargesToday: data.ChargesToday.NullDecimal,
	}
	// Many brokers answer a read that failed with a success that has nothing in it.
	if funds.Err == nil && !funds.Available.Valid && !funds.Used.Valid && !funds.Collateral.Valid {
		funds.Err = &ReadError{Failure: FailureBadReply, Message: "the broker sent no figures"}
	}
	return funds
}

// Holdings implements Records.
func (c *Client) Holdings(ctx context.Context) HoldingBook {
	var reply struct {
		Data struct {
			Rows   json.RawMessage `json:"holdings"`
			Totals struct {
				Value      wire.Number `json:"totalholdingvalue"`
				Invested   wire.Number `json:"totalinvvalue"`
				PnL        wire.Number `json:"totalprofitandloss"`
				PnLPercent wire.Number `json:"totalpnlpercentage"`
			} `json:"statistics"`
		} `json:"data"`
	}
	book, _ := c.readBook(ctx, "/holdings", nil, &reply)
	totals := reply.Data.Totals
	holdings := HoldingBook{
		Book: book, Value: totals.Value.NullDecimal, Invested: totals.Invested.NullDecimal,
		PnL: totals.PnL.NullDecimal, PnLPercent: totals.PnLPercent.NullDecimal,
	}
	if book.Err == nil {
		holdings.Rows, holdings.Err = list(reply.Data.Rows, parseHolding)
	}
	return holdings
}

func parseHolding(data json.RawMessage) (Holding, error) {
	var row struct {
		orderFields
		AveragePrice wire.Number `json:"average_price"`
		LastPrice    wire.Number `json:"ltp"`
		PnL          wire.Number `json:"pnl"`
		PnLPercent   wire.Number `json:"pnlpercent"`
	}
	if err := wire.Decode(data, &row); err != nil {
		return Holding{}, err
	}
	return Holding{
		Ref: row.ref(), Product: row.product(), Quantity: row.Quantity.NullDecimal,
		AveragePrice: row.AveragePrice.Positive(), LastPrice: row.LastPrice.Positive(),
		PnL: row.PnL.NullDecimal, PnLPercent: row.PnLPercent.NullDecimal,
	}, nil
}

// OrderRows implements Records.
func (c *Client) OrderRows(ctx context.Context) OrderRows {
	var reply struct {
		Data struct {
			Orders json.RawMessage `json:"orders"`
		} `json:"data"`
	}
	var orders OrderRows
	orders.Book, _ = c.readBook(ctx, "/orderbook", nil, &reply)
	if orders.Err == nil {
		orders.Rows, orders.Err = list(reply.Data.Orders, parseOrderRow)
	}
	orders.Rows = slices.DeleteFunc(orders.Rows, func(o OrderRow) bool { return o.blank() })
	newestFirst(orders.Rows, func(o OrderRow) string { return o.Time })
	return orders
}

func parseOrderRow(data json.RawMessage) (OrderRow, error) {
	order, err := ParseOrder(data)
	if err != nil {
		return OrderRow{}, err
	}
	var row struct {
		Price wire.Number `json:"price"`
		Time  wire.Text   `json:"timestamp"`
	}
	if err := wire.Decode(data, &row); err != nil {
		return OrderRow{}, err
	}
	return OrderRow{Order: order, Price: row.Price.Positive(), Time: wire.Line(string(row.Time))}, nil
}

// TradeRows implements Records.
func (c *Client) TradeRows(ctx context.Context) TradeRows {
	var reply rows
	var trades TradeRows
	trades.Book, _ = c.readBook(ctx, "/tradebook", nil, &reply)
	if trades.Err == nil {
		trades.Rows, trades.Err = list(reply.Data, parseTradeRow)
	}
	newestFirst(trades.Rows, func(t TradeRow) string { return t.Time })
	return trades
}

// parseTradeRow accepts a trade without an order id, which TradeBook cannot: here
// nothing is added up.
func parseTradeRow(data json.RawMessage) (TradeRow, error) {
	var row struct {
		orderFields
		Price wire.Number `json:"average_price"`
		Time  wire.Text   `json:"timestamp"`
	}
	if err := wire.Decode(data, &row); err != nil {
		return TradeRow{}, err
	}
	return TradeRow{
		Trade: Trade{
			OrderID: string(row.OrderID), Ref: row.ref(), Product: row.product(), Side: ParseSide(string(row.Action)),
			Quantity: row.Quantity.Positive(), Price: row.Price.Positive(),
		},
		Time: wire.Line(string(row.Time)),
	}, nil
}

// Ways in which brokers write the time of an order.
var orderTimes = []string{
	time.DateTime, time.RFC3339, "2006-01-02T15:04:05", "02-Jan-2006 15:04:05", "02-01-2006 15:04:05", "15:04:05 02-01-2006",
	"02/01/2006 15:04:05", time.TimeOnly,
}

// newestFirst sorts rows by the server's text for their time. Brokers send them in
// either direction. When the texts of all rows cannot be read in the same way, the
// order of the server stays.
func newestFirst[T any](rows []T, text func(T) string) {
	type timed struct {
		row T
		at  time.Time
	}
	newer := func(a, b timed) int { return b.at.Compare(a.at) }
	for _, layout := range orderTimes {
		sorted := make([]timed, 0, len(rows))
		for _, row := range rows {
			at, err := time.Parse(layout, text(row))
			if err != nil {
				break
			}
			sorted = append(sorted, timed{row, at})
		}
		if len(sorted) < len(rows) {
			continue
		}
		if !slices.IsSortedFunc(sorted, newer) {
			slices.Reverse(sorted) // so that of two in the same second the later row comes first
			slices.SortStableFunc(sorted, newer)
		}
		for i := range rows {
			rows[i] = sorted[i].row
		}
		return
	}
}

// dayFields are the prices of the day in a quote.
type dayFields struct {
	quoteFields
	Open         wire.Number `json:"open"`
	High         wire.Number `json:"high"`
	Low          wire.Number `json:"low"`
	Close        wire.Number `json:"prev_close"`
	OpenInterest wire.Number `json:"oi"`
}

// aboveZero reads a figure for which brokers send 0 when they do not know it.
func aboveZero(n wire.Number) decimal.NullDecimal {
	if !n.Decimal.IsPositive() {
		return decimal.NullDecimal{}
	}
	return n.NullDecimal
}

// FullQuotes implements Records.
func (c *Client) FullQuotes(ctx context.Context, refs []market.Ref) (map[market.Ref]FullQuote, error) {
	symbols := make([]map[string]any, 0, len(refs))
	for _, ref := range refs {
		symbols = append(symbols, refBody(ref))
	}
	var reply struct {
		Results []json.RawMessage `json:"results"`
	}
	got, err := c.read(ctx, heavyRead, "/multiquotes", map[string]any{"symbols": symbols}, &reply)
	switch {
	case err != nil:
		return nil, err
	case reply.Results == nil:
		return nil, errBadReply
	}
	quotes := map[market.Ref]FullQuote{}
	for _, data := range reply.Results {
		// Some brokers put the prices beside the symbol, others inside data.
		var row struct {
			Symbol   wire.Text `json:"symbol"`
			Exchange wire.Text `json:"exchange"`
			dayFields
			Data *dayFields `json:"data"`
		}
		if wire.Decode(data, &row) != nil {
			continue
		}
		fields := row.dayFields
		if row.Data != nil {
			fields = *row.Data
		}
		ref := market.Ref{Exchange: string(row.Exchange), Symbol: string(row.Symbol)}
		quote := FullQuote{
			Quote: fields.quote(ref, got.at), Open: fields.Open.Positive(), High: fields.High.Positive(), Low: fields.Low.Positive(),
			Close: fields.Close.Positive(), OpenInterest: aboveZero(fields.OpenInterest),
		}
		if quote.Last.IsPositive() || quote.Bid.IsPositive() || quote.Ask.IsPositive() {
			quotes[ref] = quote
		}
	}
	return quotes, nil
}

// FullDepth implements Records.
func (c *Client) FullDepth(ctx context.Context, ref market.Ref) (FullDepth, error) {
	var reply struct {
		Data *struct {
			Last         wire.Number   `json:"ltp"`
			Bids         []LevelFields `json:"bids"`
			Asks         []LevelFields `json:"asks"`
			TotalBids    wire.Number   `json:"totalbuyqty"`
			TotalAsks    wire.Number   `json:"totalsellqty"`
			OpenInterest wire.Number   `json:"oi"`
			Volume       wire.Number   `json:"volume"`
		} `json:"data"`
	}
	got, err := c.read(ctx, quickRead, "/depth", refBody(ref), &reply)
	switch {
	case err != nil:
		return FullDepth{}, err
	case reply.Data == nil:
		return FullDepth{}, errBadReply
	}
	data := reply.Data
	return FullDepth{
		Depth:     Depth{Ref: ref, Last: data.Last.Positive(), Bids: BidLevels(data.Bids), Asks: AskLevels(data.Asks), At: got.at},
		TotalBids: runningTotal(data.TotalBids), TotalAsks: runningTotal(data.TotalAsks),
		OpenInterest: aboveZero(data.OpenInterest), Volume: runningTotal(data.Volume),
	}, nil
}

// greekFields is one contract of a chain with Greeks.
type greekFields struct {
	Symbol   wire.Text   `json:"symbol"`
	LotSize  wire.Number `json:"lotsize"`
	TickSize wire.Number `json:"tick_size"`
	dayFields
	IV    wire.Number `json:"implied_volatility"`
	Delta wire.Number `json:"delta"`
	Gamma wire.Number `json:"gamma"`
	Theta wire.Number `json:"theta"`
	Vega  wire.Number `json:"vega"`
	Note  wire.Text   `json:"greeks_note"`
}

func (f *greekFields) greeks() Greeks {
	return Greeks{
		OpenInterest: aboveZero(f.OpenInterest), Volume: runningTotal(f.Volume), IV: aboveZero(f.IV),
		Delta: f.Delta.NullDecimal, Gamma: f.Gamma.NullDecimal, Theta: f.Theta.NullDecimal, Vega: f.Vega.NullDecimal,
		Note: wire.Line(string(f.Note)),
	}
}

// GreekChain implements Records.
func (c *Client) GreekChain(ctx context.Context, request ChainRequest) (GreekChain, error) {
	body := map[string]any{
		"underlying": request.Underlying, "exchange": request.Exchange, "expiry_date": request.Expiry.Compact(), "with_greeks": true,
	}
	if request.Strikes > 0 {
		body["strike_count"] = request.Strikes
	}
	var reply struct {
		Underlying        wire.Text   `json:"underlying"`
		ReferenceSymbol   wire.Text   `json:"underlying_symbol"`
		ReferenceExchange wire.Text   `json:"underlying_exchange"`
		ReferencePrice    wire.Number `json:"underlying_ltp"`
		Forward           wire.Number `json:"forward_price"`
		Chain             []struct {
			Strike wire.Number  `json:"strike"`
			Call   *greekFields `json:"ce"`
			Put    *greekFields `json:"pe"`
		} `json:"chain"`
	}
	got, err := c.read(ctx, chainRead, "/optionchain", body, &reply)
	switch {
	case err != nil:
		return GreekChain{}, err
	case reply.Chain == nil:
		return GreekChain{}, errBadReply
	}
	chain := GreekChain{
		OptionChain: OptionChain{
			Underlying:     cmp.Or(string(reply.Underlying), request.Underlying),
			Expiry:         request.Expiry,
			Reference:      market.Ref{Exchange: string(reply.ReferenceExchange), Symbol: string(reply.ReferenceSymbol)},
			ReferencePrice: reply.ReferencePrice.Positive(),
		},
		Forward: reply.Forward.Positive(), Greeks: map[market.Ref]Greeks{}, At: got.at,
	}
	leg := func(f *greekFields, right market.Right, strike decimal.Decimal) *ChainLeg {
		if f == nil || f.Symbol == "" {
			return nil
		}
		out := &ChainLeg{
			Instrument: market.NewInstrument(market.Row{
				Symbol: string(f.Symbol), Exchange: request.Exchange, Type: string(right), Expiry: request.Expiry.Compact(),
				Strike: strike, LotSize: f.LotSize.Positive(), TickSize: f.TickSize.Positive(),
			}),
			Last: f.Last.Positive(), Bid: f.Bid.Positive(), Ask: f.Ask.Positive(),
		}
		if greeks := f.greeks(); greeks != (Greeks{}) {
			chain.Greeks[out.Instrument.Ref] = greeks
		}
		return out
	}
	for _, row := range reply.Chain {
		if strike := row.Strike.Positive(); strike.IsPositive() {
			chain.Rows = append(chain.Rows, ChainRow{Strike: strike, Call: leg(row.Call, market.Call, strike), Put: leg(row.Put, market.Put, strike)})
		}
	}
	slices.SortStableFunc(chain.Rows, func(a, b ChainRow) int { return a.Strike.Cmp(b.Strike) })
	return chain, nil
}

// GTTs implements Records.
func (c *Client) GTTs(ctx context.Context) GTTBook {
	var reply rows
	var book GTTBook
	var got answer
	book.Book, got = c.readBook(ctx, "/gttorderbook", map[string]any{"status": "all"}, &reply)
	book.Unsupported = got.status == http.StatusNotImplemented
	if book.Err == nil {
		book.Rows, book.Err = list(reply.Data, parseGTT)
	}
	return book
}

func parseGTT(data json.RawMessage) (GTT, error) {
	var row struct {
		ID        wire.Text     `json:"trigger_id"`
		Kind      wire.Text     `json:"trigger_type"`
		Status    wire.Text     `json:"status"`
		Symbol    wire.Text     `json:"symbol"`
		Exchange  wire.Text     `json:"exchange"`
		Triggers  []wire.Number `json:"trigger_prices"`
		LastPrice wire.Number   `json:"last_price"`
		Legs      []struct {
			orderFields
			Price     wire.Number `json:"price"`
			PriceType wire.Text   `json:"pricetype"`
			Placed    wire.Text   `json:"triggered_order_id"`
			Reason    wire.Text   `json:"rejection_reason"`
		} `json:"legs"`
		Created wire.Text `json:"created_at"`
		Expires wire.Text `json:"expires_at"`
	}
	if err := wire.Decode(data, &row); err != nil {
		return GTT{}, err
	}
	order := GTT{
		ID: string(row.ID), Status: wire.Line(string(row.Status)), Active: strings.EqualFold(string(row.Status), "active"),
		Ref:       market.Ref{Exchange: string(row.Exchange), Symbol: string(row.Symbol)},
		LastPrice: row.LastPrice.Positive(), Created: wire.Line(string(row.Created)), Expires: wire.Line(string(row.Expires)),
	}
	for _, trigger := range row.Triggers {
		order.Triggers = append(order.Triggers, trigger.Positive())
	}
	for _, leg := range row.Legs {
		order.Legs = append(order.Legs, GTTLeg{
			Side: ParseSide(string(leg.Action)), Quantity: leg.Quantity.Positive(), Price: leg.Price.Positive(),
			PriceType: parsePriceType(string(leg.PriceType)), Product: leg.product(),
			OrderID: string(leg.Placed), Reason: wire.Line(string(leg.Reason)),
		})
	}
	// The kinds have several names, so what counts is how many triggers there are.
	order.Kind = GTTSingle
	if len(order.Triggers) > 1 {
		order.Kind = GTTPair
	}
	if len(order.Triggers) == 2 && order.Triggers[1].LessThan(order.Triggers[0]) {
		slices.Reverse(order.Triggers)
		if len(order.Legs) == 2 {
			slices.Reverse(order.Legs)
		}
	}
	if len(order.Triggers) == 2 && len(order.Legs) == 2 {
		pairLimits(order.Triggers, order.Legs)
	}
	return order, nil
}

// pairLimits puts the legs of a pair in the order of its triggers. One broker sorts
// the triggers and leaves the legs with the target first, and says nothing about it.
// A limit belongs to the trigger it is close to. Where both limits are on the same
// side of both triggers there is no telling, and then neither is given: a stop with
// the limit of the target could never trade.
func pairLimits(triggers []decimal.Decimal, legs []GTTLeg) {
	first, second := legs[0].Price, legs[1].Price
	if !first.IsPositive() || !second.IsPositive() || first.Equal(second) {
		return
	}
	apart := func(first, second decimal.Decimal) decimal.Decimal {
		return triggers[0].Sub(first).Abs().Add(triggers[1].Sub(second).Abs())
	}
	switch apart(second, first).Cmp(apart(first, second)) {
	case -1:
		slices.Reverse(legs)
	case 0:
		legs[0].Price, legs[1].Price = decimal.Zero, decimal.Zero
	}
}

// Strategies implements Records.
func (c *Client) Strategies(ctx context.Context) ([]Strategy, error) {
	var reply rows
	if _, err := c.read(ctx, quickRead, "/strategy/list", nil, &reply); err != nil {
		return nil, err
	}
	return list(reply.Data, parseStrategy)
}

func parseStrategy(data json.RawMessage) (Strategy, error) {
	var row struct {
		ID         wire.Number `json:"id"`
		Name       wire.Text   `json:"name"`
		Kind       wire.Text   `json:"strategy_kind"`
		Underlying wire.Text   `json:"underlying"`
		Exchange   wire.Text   `json:"underlying_exchange"`
		Product    wire.Text   `json:"product"`
		EntryTime  wire.Text   `json:"entry_time"`
		ExitTime   wire.Text   `json:"exit_time"`
		Live       bool        `json:"live_enabled"`
		Status     wire.Text   `json:"status"`
		RunID      wire.Number `json:"current_run_id"`
		LastRun    struct {
			ID       wire.Number `json:"id"`
			Realized wire.Number `json:"pnl_realized"`
		} `json:"last_finalized_run"`
	}
	if err := wire.Decode(data, &row); err != nil {
		return Strategy{}, err
	}
	if !row.ID.Decimal.IsPositive() {
		return Strategy{}, errBadReply // starting the wrong one would trade
	}
	return Strategy{
		ID: row.ID.Decimal.IntPart(), Name: wire.Line(string(row.Name)), Signal: row.Kind == "signal",
		Underlying: string(row.Underlying), Exchange: string(row.Exchange), Product: market.Product(strings.ToUpper(string(row.Product))),
		EntryTime: wire.Line(string(row.EntryTime)), ExitTime: wire.Line(string(row.ExitTime)), LiveAllowed: row.Live,
		Status: StrategyStatus(wire.Line(string(row.Status))), RunID: row.RunID.Decimal.IntPart(),
		LastRunID: row.LastRun.ID.Decimal.IntPart(), LastPnL: row.LastRun.Realized.NullDecimal,
	}, nil
}

// StrategyRuns implements Records.
func (c *Client) StrategyRuns(ctx context.Context, strategyID int64, limit int) ([]StrategyRun, error) {
	var reply rows
	if _, err := c.read(ctx, quickRead, "/strategy/runs", map[string]any{"strategy_id": strategyID, "limit": limit}, &reply); err != nil {
		return nil, err
	}
	return list(reply.Data, parseRun)
}

func parseRun(data json.RawMessage) (StrategyRun, error) {
	var row struct {
		ID         wire.Number `json:"id"`
		StrategyID wire.Number `json:"strategy_id"`
		Mode       wire.Text   `json:"mode"`
		Started    wire.Text   `json:"started_at"`
		Stopped    wire.Text   `json:"stopped_at"`
		Reason     wire.Text   `json:"stop_reason"`
		StopAsked  wire.Text   `json:"stop_requested_at"`
		Realized   wire.Number `json:"pnl_realized"`
	}
	if err := wire.Decode(data, &row); err != nil {
		return StrategyRun{}, err
	}
	run := StrategyRun{
		ID: row.ID.Decimal.IntPart(), StrategyID: row.StrategyID.Decimal.IntPart(), StopReason: wire.Line(string(row.Reason)),
		Stopping: row.StopAsked != "" && row.Stopped == "",
	}
	if mode := RunMode(row.Mode); mode == RunLive || mode == RunSandbox {
		run.Mode = mode
	}
	run.StartedAt, _ = parseTime(string(row.Started), time.UTC)
	run.StoppedAt, _ = parseTime(string(row.Stopped), time.UTC)
	if row.Stopped != "" {
		run.Realized = row.Realized.NullDecimal
	}
	return run, nil
}

// StrategyEvents implements Records.
func (c *Client) StrategyEvents(ctx context.Context, strategyID, runID int64, limit int) ([]StrategyEvent, error) {
	var reply rows
	body := map[string]any{"strategy_id": strategyID, "run_id": runID, "limit": limit}
	if _, err := c.read(ctx, quickRead, "/strategy/events", body, &reply); err != nil {
		return nil, err
	}
	return list(reply.Data, func(data json.RawMessage) (StrategyEvent, error) {
		var row struct {
			ID       wire.Number `json:"id"`
			At       wire.Text   `json:"ts"`
			Severity wire.Text   `json:"severity"`
			Message  wire.Text   `json:"message"`
		}
		if err := wire.Decode(data, &row); err != nil {
			return StrategyEvent{}, err
		}
		at, _ := parseTime(string(row.At), time.UTC)
		return StrategyEvent{ID: row.ID.Decimal.IntPart(), At: at, Severity: wire.Line(string(row.Severity)), Message: wire.Line(string(row.Message))}, nil
	})
}
