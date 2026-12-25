package ticket

import (
	"encoding/json"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

var (
	put   = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500PE"}
	stock = market.Ref{Exchange: "NSE", Symbol: "ABC"}
	twin  = market.Ref{Exchange: "BSE", Symbol: "ABC"}
	index = market.Ref{Exchange: "NSE_INDEX", Symbol: "NIFTY"}
	perp  = market.Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}
	coin  = market.Ref{Exchange: "CRYPTO", Symbol: "BTCINR"}
	fresh = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624600CE"} // its details are not read yet
	ghost = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2699999CE"} // the server does not know it
)

func d(text string) decimal.Decimal { return decimal.RequireFromString(text) }

func n(text string) decimal.NullDecimal { return decimal.NewNullDecimal(d(text)) }

func instrument(ref market.Ref, kind, lot, tick, freeze string) market.Instrument {
	return market.NewInstrument(market.Row{
		Symbol: ref.Symbol, Exchange: ref.Exchange, Type: kind, LotSize: d(lot), TickSize: d(tick), FreezeQty: d(freeze),
	})
}

// book is a desk in live mode that has read everything: a long call, a short put, a
// coin, two resting orders, one that has ended, two standing orders and three
// strategies.
func book() *desk.Snapshot {
	now := time.Now()
	read := desk.Read{At: now, SentAt: now}
	price := func(last, bid, ask string) desk.Price {
		return desk.Price{Last: d(last), Bid: d(bid), Ask: d(ask), Source: desk.SourceLive, At: now}
	}
	position := func(ref market.Ref, product market.Product, quantity string) desk.Position {
		return desk.Position{Position: trade.Position{Ref: ref, Product: product, Quantity: n(quantity)}}
	}
	perpetual := instrument(perp, "PERPFUT", "1", "0.5", "0")
	perpetual.Multiplier = d("0.001")
	return &desk.Snapshot{
		Seq: 1, At: now,
		Server:  desk.Server{Reach: desk.Up, Mode: trade.ModeLive, ModeAt: now, ModeChanges: 1},
		Markets: map[string]market.MarketState{"NFO": market.MarketOpen, "NSE": market.MarketOpen, "BSE": market.MarketOpen},
		Prices: map[market.Ref]desk.Price{
			contract: price("100", "99.95", "100.05"), put: price("80", "79.95", "80.05"), stock: price("1500", "1499.95", "1500.05"),
			twin: price("1500", "1499.95", "1500.05"), perp: price("95000", "94999.5", "95000.5"), coin: price("8100000", "8099999.9", "8100000.1"),
			index: price("24512.35", "0", "0"),
		},
		Instruments: map[market.Ref]market.Instrument{
			contract: instrument(contract, "CE", "65", "0.05", "1800"), put: instrument(put, "PE", "65", "0.05", "1800"),
			stock: instrument(stock, "EQ", "1", "0.05", "0"), twin: instrument(twin, "EQ", "1", "0.05", "0"),
			index: instrument(index, "INDEX", "0", "0", "0"), perp: perpetual, coin: instrument(coin, "SPOT", "0.00001", "0.1", "0"),
		},
		Unknown: map[market.Ref]string{ghost: "Symbol not found"},
		Positions: desk.Positions{Read: read, Mode: trade.ModeLive, Rows: []desk.Position{
			position(contract, market.ProductNRML, "130"), position(put, market.ProductNRML, "-65"), position(coin, market.ProductCNC, "0.5"),
			position(stock, market.ProductMIS, "0"),
		}},
		Orders: desk.Orders{Read: read, Mode: trade.ModeLive, Rows: []trade.OrderRow{resting(), partly(), ended()}},
		GTTs:   desk.GTTs{Read: read, Mode: trade.ModeLive, Rows: []trade.GTT{single(), pair()}},
		Funds:  desk.Funds{Read: read, Funds: trade.Funds{Book: trade.Book{Mode: trade.ModeLive, At: now}, Available: n("5000")}},
		Strategies: desk.Strategies{Read: read, Rows: []trade.Strategy{
			{ID: 1, Name: "one", LiveAllowed: true, Status: trade.StrategyStopped},
			{ID: 2, Name: "two", Status: trade.StrategyRunning, RunID: 7},
			{ID: 3, Name: "three", Signal: true, LiveAllowed: true, Status: trade.StrategyStopped},
		}},
	}
}

func resting() trade.OrderRow {
	return trade.OrderRow{Price: d("90"), Order: trade.Order{
		ID: "11", Ref: contract, Product: market.ProductNRML, Side: trade.Buy, PriceType: trade.PriceLimit, Status: trade.OrderOpen,
		Quantity: d("130"), Filled: n("0"),
	}}
}

// partly is a sell stop of which one lot is filled.
func partly() trade.OrderRow {
	return trade.OrderRow{Price: d("70"), Order: trade.Order{
		ID: "12", Ref: put, Product: market.ProductNRML, Side: trade.Sell, PriceType: trade.PriceStopLimit, Status: trade.OrderOpen,
		Quantity: d("130"), Filled: n("65"), Trigger: d("71"),
	}}
}

func ended() trade.OrderRow {
	row := resting()
	row.ID, row.Status = "13", trade.OrderComplete
	return row
}

func single() trade.GTT {
	return trade.GTT{ID: "21", Status: "active", Active: true, Ref: contract, Kind: trade.GTTSingle, Triggers: []decimal.Decimal{d("90")}, Legs: []trade.GTTLeg{
		{Side: trade.Sell, Quantity: d("65"), Price: d("89"), PriceType: trade.PriceLimit, Product: market.ProductNRML},
	}}
}

func pair() trade.GTT {
	leg := trade.GTTLeg{Side: trade.Buy, Quantity: d("65"), Price: d("70.5"), PriceType: trade.PriceLimit, Product: market.ProductNRML}
	above := leg
	above.Price = d("90.5")
	return trade.GTT{ID: "22", Status: "active", Active: true, Ref: put, Kind: trade.GTTPair, Triggers: []decimal.Decimal{d("70"), d("90")}, Legs: []trade.GTTLeg{leg, above}}
}

// buying is a limit order for two lots of the call that has nothing wrong.
func buying(changes ...func(*trade.NewOrder)) trade.NewOrder {
	order := trade.NewOrder{
		Ref: contract, Product: market.ProductNRML, Side: trade.Buy, PriceType: trade.PriceLimit, Quantity: d("130"), Price: d("99.5"),
	}
	for _, change := range changes {
		change(&order)
	}
	return order
}

func on(ref market.Ref, product market.Product, quantity string) func(*trade.NewOrder) {
	return func(o *trade.NewOrder) { o.Ref, o.Product, o.Quantity = ref, product, d(quantity) }
}

func atMarket(o *trade.NewOrder) {
	o.PriceType, o.Price, o.Trigger = trade.PriceMarket, decimal.Zero, decimal.Zero
}

func selling(o *trade.NewOrder) { o.Side = trade.Sell }

func priced(kind trade.PriceType, price, trigger string) func(*trade.NewOrder) {
	return func(o *trade.NewOrder) { o.PriceType, o.Price, o.Trigger = kind, d(price), d(trigger) }
}

// standing is a sell order for one lot of the call when it falls to 90.
func standing(changes ...func(*trade.NewGTT)) trade.NewGTT {
	order := trade.NewGTT{
		Ref: contract, Kind: trade.GTTSingle, Product: market.ProductNRML, Side: trade.Sell, Quantity: d("65"), PriceType: trade.PriceLimit,
		Below: trade.GTTTrigger{Trigger: d("90"), Limit: d("89.5")},
	}
	for _, change := range changes {
		change(&order)
	}
	return order
}

func held(ref market.Ref, product market.Product, quantity string) trade.Position {
	return trade.Position{Ref: ref, Product: product, Quantity: n(quantity)}
}

// jsonNumber is a number as the server in memory received it.
func jsonNumber(text string) json.Number { return json.Number(text) }
