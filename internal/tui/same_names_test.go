package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

func goldOption(exchange, right, lot string) market.Instrument {
	return market.NewInstrument(market.Row{
		Symbol: "GOLD29JAN27125500" + right, Exchange: exchange, Type: right, LotSize: dec(lot), TickSize: dec("0.5"),
	})
}

// sameNamesScene trades one exchange and holds a position in the same symbol on
// another one as well. The chart still shows the one that was open before.
func sameNamesScene() engine.Snapshot {
	s := optionsScene()
	here, there := goldOption("NCO", "CE", "10"), goldOption("MCX", "CE", "100")
	s.Setup.Name, s.Setup.Exchange, s.Setup.Expiry, s.Setup.Lots = "GOLD", "NCO", here.Expiry, 1
	s.Setup.Panels = []engine.Panel{
		{Instrument: here, Quantity: dec("10"), Price: livePrice("3105.5", "3105", "3106")},
		{Instrument: goldOption("NCO", "PE", "10"), Quantity: dec("10"), Price: livePrice("2950", "2949.5", "2950.5")},
	}
	s.Ladder.Reference = market.NewInstrument(market.Row{Symbol: "GOLD05FEB27FUT", Exchange: "NCO", Type: "FUT", TickSize: dec("1")})
	s.Ladder.ReferencePrice, s.Ladder.Strike = livePrice("125650", "0", "0"), dec("125500")
	s.Ladder.Rows = []engine.LadderRow{{Strike: dec("125500"), Call: dec("3105.5"), Put: dec("2950"), AtMoney: true, Selected: true}}
	position := func(in market.Instrument, quantity, entry, last string) engine.Position {
		return engine.Position{
			Key: market.NewKey(in.Ref, "NRML"), Instrument: in, Product: "NRML", Mode: trade.ModeLive,
			Quantity: dec(quantity), Here: dec(quantity), Confirmed: true, ReadAt: sceneTime,
			Entry: dec(entry), Price: livePrice(last, last, last), PnL: engine.PnL{Points: some("5.5")},
			Stop: engine.Stop{State: engine.StopWorking, Protection: protect("10", "", ""), StopPrice: dec(entry).Sub(dec("10"))},
		}
	}
	s.Positions = []engine.Position{position(here, "10", "3100", "3105.5"), position(there, "100", "1000", "1005.5")}
	s.Selected = s.Positions[1].Key
	later := market.NewInstrument(market.Row{Symbol: "GOLD26FEB27125500CE", Exchange: "MCX", Type: "CE", LotSize: dec("100"), TickSize: dec("0.5")})
	s.Positions = append(s.Positions, position(later, "200", "36100.5", "36000.5"))
	s.Positions[2].Stop.Target, s.Positions[2].PnL.Points = dec("36200.5"), some("-1100.5")
	order := func(id string, in market.Instrument, quantity, average string) engine.Order {
		return engine.Order{
			ID: id, Purpose: store.PurposeEntry, Instrument: in, Product: "NRML", Mode: trade.ModeLive, Side: trade.Buy,
			Quantity: dec(quantity), State: engine.OrderFilled, Filled: some(quantity), AveragePrice: dec(average), PressedAt: clock(11, 0, 41),
		}
	}
	s.Orders = []engine.Order{order("1", there, "100", "1000"), order("2", here, "10", "3100")}
	s.Chart.Instrument, s.Chart.Series = there, candles("1005.5")
	return s
}

// Everything that can send an order, or that x would close, says on which
// exchange it is when it is not only the symbol that decides.
func TestTheExchangeIsNamedWhereASymbolIsOnTwo(t *testing.T) {
	line := func(rows []string, parts ...string) bool {
		for _, row := range rows {
			text, all := ansi.Strip(row), true
			for _, part := range parts {
				all = all && strings.Contains(text, part)
			}
			if all {
				return true
			}
		}
		return false
	}
	for name, test := range map[string]struct {
		at   size
		open func(*model)
		want [][]string
	}{
		"the first line":  {sizes[0], nil, [][]string{{"GOLD NCO", "1,25,650"}}},
		"the positions":   {sizes[0], nil, [][]string{{"125500 CE MCX", "+100"}, {"125500 CE ", "+10 "}, {"125500 CE MCX", "+200"}}},
		"the orders":      {sizes[0], nil, [][]string{{"BUY", "100", "125500 CE MCX", "entry", "FILLED", "1,000.0"}}},
		"the chart":       {sizes[1], nil, [][]string{{"CHART 125500 CE MCX"}}},
		"the full chart":  {sizes[0], func(m *model) { m.fullChart = true }, [][]string{{"GOLD NCO 29JAN27"}, {"CHART 125500 CE MCX"}}},
		"turning on":      {sizes[0], func(m *model) { m.popup = &turnOn{} }, [][]string{{"Symbol", "GOLD NCO 29JAN27"}}},
		"the stop window": {sizes[0], func(m *model) { m.popup = newProtectionForm(m.snap) }, [][]string{{"For", "GOLD29JAN27125500CE MCX"}}},
		"a small window":  {size{60, 12}, nil, [][]string{{"Selected", "125500 CE MCX"}}},
	} {
		s := sameNamesScene()
		if name == "turning on" {
			s.Activation = offScene().Activation
		}
		rows := scene{name, s, test.open}.draw(test.at, true, true)
		for _, parts := range test.want {
			if !line(rows, parts...) {
				t.Errorf("%s: no line has %q:\n%s", name, parts, ansi.Strip(strings.Join(rows, "\n")))
			}
		}
	}
}
