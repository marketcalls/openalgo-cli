package main

import (
	"fmt"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// stocks makes up many instruments, to see how a program copes with their prices.
func stocks(count int) []fakeoa.Contract {
	contracts := make([]fakeoa.Contract, count)
	for i := range contracts {
		contracts[i] = fakeoa.Contract{
			Row: market.Row{
				Symbol: fmt.Sprintf("STOCK%03d", i+1), Exchange: fakeoa.Stock.Exchange, Type: "EQ",
				LotSize: decimal.NewFromInt(1), TickSize: decimal.New(5, -2),
			},
			Start: decimal.NewFromInt(int64(100 + 37*i%2400)),
		}
	}
	return contracts
}

// fill gives the server an account to look at: money, holdings, positions, orders,
// standing orders and strategies, and prices of the day.
func fill(server *fakeoa.Server, contracts []fakeoa.Contract) {
	d := decimal.RequireFromString
	call, put, future := "", "", ""
	for i, c := range contracts {
		if !c.Start.IsPositive() {
			continue
		}
		ref := market.Ref{Exchange: c.Exchange, Symbol: c.Symbol}
		// The close before is up to 2% away from the price at the start.
		before := c.Start.Mul(decimal.New(int64(9800+(i*137)%400), -4))
		if c.TickSize.IsPositive() {
			before = before.Div(c.TickSize).Round(0).Mul(c.TickSize)
		}
		day := fakeoa.Day{Open: before, High: decimal.Max(before, c.Start), Low: decimal.Min(before, c.Start), Close: before}
		if c.Expiry != "" {
			day.OpenInterest = decimal.NewFromInt(int64(65 * (400 + (i*7919)%2600)))
		}
		server.SetDay(ref, day)
		switch {
		case call == "" && c.Type == "CE" && c.Strike.Equal(d("24500")):
			call = c.Symbol
		case put == "" && c.Type == "PE" && c.Strike.Equal(d("24500")):
			put = c.Symbol
		case future == "" && c.Type == "FUT" && c.Exchange == fakeoa.Call.Exchange:
			future = c.Symbol
		}
	}
	option := func(symbol string) market.Ref { return market.Ref{Exchange: fakeoa.Call.Exchange, Symbol: symbol} }

	for _, mode := range []trade.Mode{trade.ModeLive, trade.ModeSandbox} {
		server.SetFunds(mode, map[string]string{
			"availablecash": "215300.50", "collateral": "50000.00", "m2munrealized": "1249.00", "m2mrealized": "1020.00", "utiliseddebits": "84120.00",
		})
	}
	known := decimal.NewNullDecimal
	server.SetHoldings(trade.ModeLive,
		trade.Holding{Ref: fakeoa.Stock, Quantity: known(d("40")), AveragePrice: d("1310"), LastPrice: d("1500"), PnLPercent: known(d("14.50"))})
	server.TradeElsewhere(trade.ModeLive, option(call), market.ProductNRML, trade.Buy, "130")
	server.TradeElsewhere(trade.ModeLive, option(put), market.ProductNRML, trade.Sell, "65")
	server.TradeElsewhere(trade.ModeLive, fakeoa.Stock, market.ProductMIS, trade.Buy, "200")
	server.TradeElsewhere(trade.ModeLive, fakeoa.Perpetual, market.ProductNRML, trade.Sell, "5")
	server.TradeElsewhere(trade.ModeLive, option(future), market.ProductNRML, trade.Buy, "65")
	server.TradeElsewhere(trade.ModeLive, option(future), market.ProductNRML, trade.Sell, "65")

	created := time.Now().Add(-26 * time.Hour).Format(time.DateTime)
	server.SetGTTs(trade.ModeLive, trade.GTT{
		ID: "9001", Status: "active", Active: true, Ref: fakeoa.Stock, Kind: trade.GTTSingle, Triggers: []decimal.Decimal{d("1400")}, LastPrice: d("1500"), Created: created,
		Legs: []trade.GTTLeg{{Side: trade.Buy, Quantity: d("40"), Price: d("1401"), PriceType: trade.PriceLimit, Product: market.ProductCNC}},
	}, trade.GTT{
		ID: "9002", Status: "active", Active: true, Ref: option(call), Kind: trade.GTTPair, Triggers: []decimal.Decimal{d("70"), d("140")}, LastPrice: d("112"), Created: created,
		Legs: []trade.GTTLeg{
			{Side: trade.Sell, Quantity: d("130"), Price: d("69.5"), PriceType: trade.PriceLimit, Product: market.ProductNRML},
			{Side: trade.Sell, Quantity: d("130"), Price: d("139.5"), PriceType: trade.PriceLimit, Product: market.ProductNRML},
		},
	})
	server.AddStrategy(trade.Strategy{
		ID: 7, Name: "Morning straddle", Underlying: "NIFTY", Exchange: fakeoa.Index.Exchange, Product: market.ProductNRML,
		EntryTime: "09:20", ExitTime: "15:10", LiveAllowed: true,
	})
	server.AddStrategy(trade.Strategy{ID: 8, Name: "Breakout", Signal: true, Underlying: "NIFTY", Exchange: fakeoa.Index.Exchange, Product: market.ProductNRML})
}
