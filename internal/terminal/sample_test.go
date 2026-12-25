package terminal

import (
	"hash/fnv"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/alert"
	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// secrets are the figures and texts of the account in sampleFrame. While the
// privacy switch is on, none may be on screen in any form.
var secrets = []string{"7531", "7,531", "secret"}

var (
	secretAmount = decimal.RequireFromString("7531.75")
	secretNull   = decimal.NewNullDecimal(secretAmount)

	sampleStock = market.Ref{Exchange: "NSE", Symbol: "ABC"}
	sampleIndex = market.Ref{Exchange: "NSE_INDEX", Symbol: "NIFTY"}
	sampleCall  = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE"}
	samplePut   = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500PE"}
	sampleCoin  = market.Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}
	sampleTime  = time.Date(2026, time.December, 24, 6, 0, 0, 0, time.UTC)
)

// sampleFrame is a frame with something in every section: a session in live mode
// with prices, a chain, positions, orders, a review and an alert. Every figure of
// the account is one of secrets. Tests of panels start from it. With private set
// it is what the shell passes on while the privacy switch is on.
func sampleFrame(width, height int, private bool) Frame {
	d, null := decimal.RequireFromString, func(s string) decimal.NullDecimal {
		return decimal.NewNullDecimal(decimal.RequireFromString(s))
	}
	expiry := market.Date{Year: 2026, Month: time.December, Day: 29}
	option := func(ref market.Ref, right market.Right) market.Instrument {
		return market.NewInstrument(market.Row{
			Symbol: ref.Symbol, Exchange: ref.Exchange, Type: string(right), Expiry: expiry.Dashed(), Strike: d("24500"),
			LotSize: d("65"), TickSize: d("0.05"), FreezeQty: d("1800"),
		})
	}
	instruments := map[market.Ref]market.Instrument{
		sampleStock: market.NewInstrument(market.Row{Symbol: sampleStock.Symbol, Exchange: sampleStock.Exchange, Type: "EQ", LotSize: d("1"), TickSize: d("0.05")}),
		sampleIndex: market.NewInstrument(market.Row{Symbol: sampleIndex.Symbol, Exchange: sampleIndex.Exchange, Type: "INDEX"}),
		sampleCall:  option(sampleCall, market.Call),
		samplePut:   option(samplePut, market.Put),
		sampleCoin:  market.NewInstrument(market.Row{Symbol: sampleCoin.Symbol, Exchange: sampleCoin.Exchange, Type: "PERPFUT", LotSize: d("1"), TickSize: d("0.5")}),
	}
	live := func(last, bid, ask, before string) desk.Price {
		return desk.Price{
			Last: d(last), Bid: d(bid), Ask: d(ask), Close: d(before), Open: d(before), High: d(last), Low: d(before),
			Volume: null("120000"), Source: desk.SourceLive, At: sampleTime,
		}
	}
	interval := market.Interval{Code: "5m", Length: 5 * time.Minute}
	var candles []market.Candle
	for i := range 200 {
		open := d("1490").Add(decimal.NewFromInt(int64(i % 17)))
		candles = append(candles, market.Candle{
			Start: sampleTime.Add(time.Duration(i-199) * interval.Length), Open: open, Close: open.Add(d("1.5")),
			High: open.Add(d("3")), Low: open.Sub(d("2")), Volume: null("4200"),
		})
	}
	series := chart.Series{Interval: interval, Candles: candles, Live: true}
	read := desk.Read{At: sampleTime}
	broken := desk.Read{At: sampleTime.Add(-time.Minute), Problem: "secret problem"}
	greeks := trade.Greeks{OpenInterest: null("150000"), IV: null("12.4"), Delta: null("0.52"), Gamma: null("0.0011"), Theta: null("-8.2"), Vega: null("14.1")}
	row := trade.OrderRow{
		Order: trade.Order{
			ID: "secret-order", Ref: sampleCall, Product: market.ProductNRML, Side: trade.Buy, PriceType: trade.PriceLimit, Status: trade.OrderOpen,
			StatusText: "open", Quantity: secretAmount, Filled: secretNull, AveragePrice: secretAmount, Reason: "secret reason",
		},
		Price: d("99.50"), Time: "11:29:10",
	}
	strategy := trade.Strategy{ID: 7, Name: "Morning straddle", Underlying: "NIFTY", Exchange: "NSE_INDEX", Status: trade.StrategyRunning, RunID: 42, LiveAllowed: true, LastPnL: secretNull}

	account := &desk.Snapshot{
		Seq: 1, At: sampleTime,
		Server:  desk.Server{Reach: desk.Up, Since: sampleTime, Broker: "secret-broker", Mode: trade.ModeLive, ModeAt: sampleTime},
		Feed:    desk.Feed{Status: stream.Connected, Since: sampleTime},
		Markets: map[string]market.MarketState{"NSE": market.MarketOpen, "NFO": market.MarketOpen, "CRYPTO": market.MarketOpen},
		Prices: map[market.Ref]desk.Price{
			sampleStock: live("1500", "1499.95", "1500.05", "1480"), sampleIndex: live("24512.35", "0", "0", "24600"),
			sampleCall: live("101.50", "101.45", "101.55", "90"), samplePut: live("88", "87.95", "88.05", "95"),
			sampleCoin: {Last: d("95000"), Source: desk.SourceQuote, At: sampleTime.Add(-time.Minute), Stale: true, Problem: "secret problem"},
		},
		Depth: map[market.Ref]desk.Depth{sampleStock: {
			Read: read, Source: desk.SourceLive, TotalBids: null("5000"), TotalAsks: null("6100"),
			Bids: []trade.Level{{Price: d("1499.95"), Quantity: d("200")}, {Price: d("1499.90"), Quantity: d("50")}},
			Asks: []trade.Level{{Price: d("1500.05"), Quantity: d("120")}},
		}},
		Charts: map[desk.ChartKey]desk.Chart{
			{Ref: sampleStock, Interval: "5m"}: {Read: read, Series: series}, {Ref: sampleIndex, Interval: "5m"}: {Read: read, Series: series},
			{Ref: sampleCall, Interval: "5m"}: {Read: broken},
		},
		Chain: &desk.Chain{
			Read: read, Need: desk.ChainNeed{Underlying: market.Ref{Exchange: "NFO", Symbol: "NIFTY"}, Strikes: 10}, Expiry: expiry,
			Expiries: []market.Date{expiry, expiry.AddDays(7)}, Underlying: "NIFTY", Reference: sampleIndex, AtTheMoney: d("24500"),
			Rows: []desk.ChainRow{
				{Strike: d("24450"), Put: &desk.ChainLeg{Instrument: instruments[samplePut], Greeks: trade.Greeks{Note: "no price"}}},
				{Strike: d("24500"), Call: &desk.ChainLeg{Instrument: instruments[sampleCall], Greeks: greeks}, Put: &desk.ChainLeg{Instrument: instruments[samplePut], Greeks: greeks}},
			},
		},
		Instruments: instruments,
		Intervals:   desk.Intervals{Read: read, List: []market.Interval{interval, {Code: "15m", Length: 15 * time.Minute}}},
		Positions: desk.Positions{
			Read: read, Mode: trade.ModeLive, Totals: []desk.Total{{Currency: "INR", Amount: secretAmount, Complete: true}},
			Rows: []desk.Position{{
				Position:   trade.Position{Ref: sampleCall, Product: market.ProductNRML, Quantity: secretNull, AveragePrice: secretAmount, LastPrice: d("101"), PnL: secretNull},
				Instrument: instruments[sampleCall], Profit: secretNull, Live: true,
			}},
		},
		Orders: desk.Orders{Read: broken, Mode: trade.ModeLive, Rows: []trade.OrderRow{row}},
		Trades: desk.Trades{Read: read, Mode: trade.ModeLive, Rows: []trade.TradeRow{{
			Trade: trade.Trade{OrderID: "secret-order", Ref: sampleCall, Product: market.ProductNRML, Side: trade.Buy, Quantity: secretAmount, Price: secretAmount}, Time: "11:29:11",
		}}},
		Holdings: desk.Holdings{Read: read, Book: trade.HoldingBook{
			Value: secretNull, Invested: secretNull, PnL: secretNull, PnLPercent: secretNull,
			Rows: []trade.Holding{{Ref: sampleStock, Product: market.ProductCNC, Quantity: secretNull, AveragePrice: secretAmount, LastPrice: d("1500"), PnL: secretNull, PnLPercent: secretNull}},
		}},
		Funds: desk.Funds{Read: read, Funds: trade.Funds{Available: secretNull, Collateral: secretNull, Used: secretNull, Realized: secretNull, Unrealized: secretNull, ChargesToday: secretNull}},
		GTTs: desk.GTTs{Read: read, Mode: trade.ModeLive, Rows: []trade.GTT{{
			ID: "secret-trigger", Status: "active", Active: true, Ref: sampleStock, Kind: trade.GTTSingle, Triggers: []decimal.Decimal{d("1400")}, LastPrice: d("1500"),
			Legs: []trade.GTTLeg{{Side: trade.Buy, Quantity: secretAmount, Price: d("1401"), PriceType: trade.PriceLimit, Product: market.ProductCNC}},
		}}},
		Strategies: desk.Strategies{
			Read: read, RunsRead: read, Rows: []trade.Strategy{strategy}, Selected: 7,
			Runs:   []trade.StrategyRun{{ID: 42, StrategyID: 7, Mode: trade.RunSandbox, StartedAt: sampleTime, Realized: secretNull}},
			Events: []trade.StrategyEvent{{ID: 1, At: sampleTime, Severity: "info", Message: "secret event"}},
		},
	}
	order := trade.NewOrder{Ref: sampleCall, Product: market.ProductNRML, Side: trade.Buy, PriceType: trade.PriceLimit, Quantity: d("130"), Price: d("101.50"), Mode: trade.ModeLive}
	tickets := &ticket.Snapshot{
		Seq: 1,
		Review: &ticket.Review{
			ID: 3, Request: ticket.Place{Order: order}, Mode: trade.ModeLive, State: ticket.Ready, ChangedAt: sampleTime,
			Cost: ticket.Cost{Value: []ticket.Value{{Currency: "INR", Buy: d("13195")}}, Margin: trade.Margin{Required: null("13195")}, Available: secretNull},
			Warnings: []ticket.Warning{
				{Kind: ticket.WarnFunds, Level: ticket.LevelWarning, Text: "secret: more than you have", Private: true},
				{Kind: ticket.WarnClosed, Level: ticket.LevelWarning, Text: "The market is closed."},
			},
		},
		Reports: []ticket.Report{{
			ID: 2, Request: ticket.Place{Order: order}, Line: "secret BUY 7531", Mode: trade.ModeLive, State: ticket.Looking, Text: "secret text",
			Result: trade.OrderResult{Message: "secret message", SentAt: sampleTime.Add(-time.Second), EndedAt: sampleTime},
		}},
	}
	alerts := &alert.Snapshot{Seq: 1, Alerts: []alert.Alert{
		{ID: "a1", Ref: sampleStock, Direction: alert.Rises, Level: d("1550"), State: alert.Waiting, CreatedAt: sampleTime, Channels: []trade.Channel{trade.Telegram}},
		{ID: "a2", Ref: sampleCoin, Direction: alert.Falls, Level: d("96000"), State: alert.Rang, RangAt: sampleTime, RangPrice: d("95000"), Note: "look at the chart"},
	}}
	settings := prefs.Default()
	settings.Symbol, settings.Private, settings.TelegramUser = sampleStock, private, "secret-user"
	settings.Chain.Underlying = market.Ref{Exchange: "NFO", Symbol: "NIFTY"}
	settings.Chart.Indicators = []indicator.Spec{indicator.Default(indicator.SMA), indicator.Default(indicator.RSI)}
	settings.Watchlists[0].Symbols = []market.Ref{sampleStock, sampleIndex, sampleCoin}

	numbered(account)

	theme := themed(ThemeStandard, true, true)
	f := Frame{
		Width: width, Height: height, Focused: true, Now: sampleTime, Theme: &theme, Private: private,
		Desk: account, Tickets: tickets, Alerts: alerts, Prefs: settings, Symbol: sampleStock,
	}
	if private {
		return redacted(f)
	}
	return f
}

// numbered gives the rows of an account the keys that the desk gives them.
func numbered(s *desk.Snapshot) {
	key := func(id string) uint64 {
		h := fnv.New64a()
		_, _ = h.Write([]byte(id))
		return h.Sum64()
	}
	s.Orders.Keys, s.GTTs.Keys = nil, nil
	for _, row := range s.Orders.Rows {
		s.Orders.Keys = append(s.Orders.Keys, key(row.ID))
	}
	for _, row := range s.GTTs.Rows {
		s.GTTs.Keys = append(s.GTTs.Keys, key(row.ID))
	}
}
