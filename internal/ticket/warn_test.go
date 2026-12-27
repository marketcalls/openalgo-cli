package ticket

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func TestLine(t *testing.T) {
	strategy := book().Strategies.Rows[1]
	for want, request := range map[string]Request{
		"BUY 130 NFO:NIFTY29DEC2624500CE at 99.50":                                        Place{buying()},
		"SELL 130 NFO:NIFTY29DEC2624500CE at market":                                      Place{buying(atMarket, selling)},
		"BUY 130 NFO:NIFTY29DEC2624500CE at trigger 110.00, limit 111.00":                 Place{buying(priced(trade.PriceStopLimit, "111", "110"))},
		"BUY 130 NFO:NIFTY29DEC2624500CE at trigger 110.00, then market":                  Place{buying(priced(trade.PriceStopMarket, "0", "110"))},
		"change order 11 to BUY 130 NFO:NIFTY29DEC2624500CE at 91.00":                     change(resting(), func(o *trade.NewOrder) { o.Price = d("91") }),
		"cancel order 11, BUY 130 NFO:NIFTY29DEC2624500CE":                                Cancel{resting()},
		"close NFO:NIFTY29DEC2624500CE NRML":                                              Close{held(contract, market.ProductNRML, "130")},
		"basket of 2: BUY 130 NFO:NIFTY29DEC2624500CE at 99.50, SELL 1 NSE:ABC at market": PlaceBasket{[]trade.NewOrder{buying(), buying(on(stock, market.ProductMIS, "1"), atMarket, selling)}},
		"BUY 3575 NFO:NIFTY29DEC2624500CE at 99.50, in 3 pieces of up to 1755":            PlaceSplit{buying(func(o *trade.NewOrder) { o.Quantity = d("3575") }), d("1755")},
		"standing order: SELL 65 NFO:NIFTY29DEC2624500CE when it falls to 90.00 at 89.50": PlaceGTT{standing()},
		"standing order: SELL 65 NFO:NIFTY29DEC2624500CE when it rises to 120.00 at market": PlaceGTT{standing(func(o *trade.NewGTT) {
			o.PriceType, o.Below, o.Above = trade.PriceMarket, trade.GTTTrigger{}, trade.GTTTrigger{Trigger: d("120")}
		})},
		"standing order: SELL 65 NFO:NIFTY29DEC2624500CE when it falls to 90.00 at 89.50 or rises to 120.00 at 119.00": PlaceGTT{standing(func(o *trade.NewGTT) {
			o.Kind, o.Above = trade.GTTPair, trade.GTTTrigger{Trigger: d("120"), Limit: d("119")}
		})},
		"change standing order 21 to SELL 65 NFO:NIFTY29DEC2624500CE when it falls to 90.00 at 89.50": ModifyGTT{single(), standing()},
		"cancel standing order 21 on NFO:NIFTY29DEC2624500CE":                                         CancelGTT{single()},
		"start strategy two, a live run":                                                              StartStrategy{strategy, trade.RunLive},
		"start strategy two, a sandbox run":                                                           StartStrategy{strategy, trade.RunSandbox},
		"stop strategy two, run 7":                                                                    StopStrategy{strategy, trade.StrategyRun{ID: 7}},
	} {
		if got := line(request, book()); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

func TestValue(t *testing.T) {
	for name, tt := range map[string]struct {
		request Request
		desk    func(*desk.Snapshot)
		want    string
	}{
		"a limit buy":                {Place{buying()}, nil, "INR 12935 0"},
		"a market buy at the ask":    {Place{buying(atMarket)}, nil, "INR 13006.5 0"},
		"a market sell at the bid":   {Place{buying(atMarket, selling)}, nil, "INR 0 12993.5"},
		"a market order at the last": {Place{buying(atMarket)}, func(s *desk.Snapshot) { s.Prices[contract] = desk.Price{Last: d("100")} }, "INR 13000 0"},
		"a stop at its trigger":      {Place{buying(priced(trade.PriceStopMarket, "0", "110"))}, nil, "INR 14300 0"},
		"no price":                   {Place{buying(atMarket)}, func(s *desk.Snapshot) { s.Prices = nil }, ""},
		"no details":                 {Place{buying(on(fresh, market.ProductNRML, "65"))}, nil, ""},
		"no multiplier":              {Place{buying(on(coin, market.ProductNRML, "0.5"), func(o *trade.NewOrder) { o.Price = d("100") })}, nil, ""},
		"both sides of a basket":     {PlaceBasket{[]trade.NewOrder{buying(), buying(on(stock, market.ProductMIS, "2"), atMarket, selling)}}, nil, "INR 12935 2999.9"},
		"a leg without a price":      {PlaceBasket{[]trade.NewOrder{buying(), buying(on(fresh, market.ProductNRML, "65"), atMarket)}}, nil, ""},
		"unknown currencies are apart": {PlaceBasket{[]trade.NewOrder{
			buying(on(perp, market.ProductNRML, "2"), atMarket), buying(on(perp, market.ProductNRML, "2"), atMarket), buying(),
		}}, nil, " 190.001 0, 190.001 0,INR 12935 0"},
		"a split":          {PlaceSplit{buying(func(o *trade.NewOrder) { o.Quantity = d("3510") }), d("1755")}, nil, "INR 349245 0"},
		"a standing order": {PlaceGTT{standing()}, nil, "INR 0 5817.5"},
		"the dearer side of a pair": {PlaceGTT{standing(func(o *trade.NewGTT) {
			o.Kind, o.Above = trade.GTTPair, trade.GTTTrigger{Trigger: d("120"), Limit: d("119")}
		})}, nil, "INR 0 7735"},
		"a standing market order": {PlaceGTT{standing(func(o *trade.NewGTT) { o.PriceType, o.Below.Limit = trade.PriceMarket, decimal.Zero })}, nil, "INR 0 5850"},
		"a change":                {change(resting(), func(o *trade.NewOrder) { o.Price = d("91") }), nil, "INR 11830 0"},
		"a close":                 {Close{held(contract, market.ProductNRML, "130")}, nil, "INR 0 12993.5"},
		"a cancel":                {Cancel{resting()}, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := book()
			if tt.desk != nil {
				tt.desk(s)
			}
			var got []string
			for _, v := range value(costed(tt.request, s), s) {
				got = append(got, v.Currency+" "+v.Buy.String()+" "+v.Sell.String())
			}
			if text := strings.Join(got, ","); text != tt.want {
				t.Errorf("got %q, want %q", text, tt.want)
			}
		})
	}
}

// earlier is an order for two lots of the call that was sent from here.
func earlier(state ReportState, changes ...func(*sentOrder)) *sentOrder {
	o := &sentOrder{
		Sought: Sought{Ref: contract, Side: trade.Buy, Product: market.ProductNRML, Quantity: d("130")},
		mode:   trade.ModeLive, state: state, line: "BUY 130 " + contract.Symbol + " at market", sentAt: time.Now().Add(-time.Minute),
	}
	for _, change := range changes {
		change(o)
	}
	return o
}

func TestWarnings(t *testing.T) {
	limit := func(price string) func(*trade.NewOrder) { return func(o *trade.NewOrder) { o.Price = d(price) } }
	lots := func(quantity string) func(*trade.NewOrder) {
		return func(o *trade.NewOrder) { o.Quantity = d(quantity) }
	}
	sold := func(o *sentOrder) { o.Side = trade.Sell }
	justNow := func(o *sentOrder) { o.sentAt = time.Now().Add(-9 * time.Second) }
	costKnown := func(f *situation) {
		f.cost.Margin.Required, f.cost.Charges.Total, f.cost.Value = n("100"), n("20"), []Value{{Currency: "INR"}}
	}
	atTrigger := func(o *trade.NewGTT) { o.PriceType, o.Below.Limit = trade.PriceMarket, decimal.Zero }
	closing := Close{held(contract, market.ProductNRML, "130")}
	strategies := book().Strategies.Rows
	pieces := func(quantity string) PlaceSplit {
		return PlaceSplit{buying(atMarket, selling, lots(quantity)), d("65")}
	}

	for name, tt := range map[string]struct {
		request Request
		desk    func(*desk.Snapshot)
		change  func(*situation)
		want    string // the kinds, the gravest first
		text    map[WarningKind]string
	}{
		"nothing to say":       {request: Place{buying()}, change: costKnown},
		"a closed market":      {request: Place{buying()}, change: costKnown, desk: func(s *desk.Snapshot) { s.Markets["NFO"] = market.MarketClosed }, want: "market_closed", text: map[WarningKind]string{WarnClosed: "NFO is closed now. The order may be refused, or wait until it opens."}},
		"a closed market, GTT": {request: PlaceGTT{standing()}, change: costKnown, desk: func(s *desk.Snapshot) { s.Markets["NFO"] = market.MarketClosed }},
		"no price":             {request: Place{buying()}, change: costKnown, desk: func(s *desk.Snapshot) { s.Prices = nil }, want: "no_price"},
		"a stale price":        {request: Place{buying()}, change: costKnown, desk: func(s *desk.Snapshot) { s.Prices[contract] = desk.Price{Last: d("100"), Stale: true} }, want: "no_price"},
		"a dear buy":           {request: Place{buying(limit("105.05"))}, change: costKnown, want: "far_price"},
		"a buy at the edge":    {request: Place{buying(limit("105"))}, change: costKnown},
		"a cheap buy":          {request: Place{buying(limit("50"))}, change: costKnown},
		"a cheap sell":         {request: Place{buying(limit("94.95"), selling)}, change: costKnown, want: "far_price"},
		"a dear sell":          {request: Place{buying(limit("150"), selling)}, change: costKnown},
		"a wide stop limit":    {request: Place{buying(priced(trade.PriceStopLimit, "120", "110"))}, change: costKnown, want: "far_price"},
		"a wide standing one":  {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Below.Limit = d("80") })}, change: costKnown, want: "far_price"},
		"a buy stop reached":   {request: Place{buying(priced(trade.PriceStopMarket, "0", "100"))}, change: costKnown, want: "trigger_passed"},
		"a sell stop reached":  {request: Place{buying(selling, priced(trade.PriceStopLimit, "100", "100"))}, change: costKnown, want: "trigger_passed"},
		"a sell stop waiting":  {request: Place{buying(selling, priced(trade.PriceStopMarket, "0", "99"))}, change: costKnown},
		"too little money": {
			request: Place{buying()}, change: func(f *situation) { costKnown(f); f.cost.Margin.Required, f.cost.Available = n("12935"), n("5000") },
			want: "funds", text: map[WarningKind]string{WarnFunds: "It needs 12,935.00, and 5,000.00 is available."},
		},
		"just enough money": {request: Place{buying()}, change: func(f *situation) { costKnown(f); f.cost.Margin.Required, f.cost.Available = n("5000"), n("5000") }},
		"no margin":         {request: Place{buying()}, change: func(f *situation) { costKnown(f); f.cost.Margin.Required = decimal.NullDecimal{} }, want: "cost_unknown", text: map[WarningKind]string{WarnCostUnknown: "The margin is not known."}},
		"a point of unknown worth": {
			request: Place{buying()},
			change: func(f *situation) {
				costKnown(f)
				f.cost.Value = nil
				in := f.desk.Instruments[contract]
				in.Multiplier = decimal.Zero
				f.desk.Instruments[contract] = in
			},
			want: "cost_unknown", text: map[WarningKind]string{WarnCostUnknown: "The value is not known: OpenAlgo does not say what one point of " + contract.Symbol + " is worth."},
		},
		"no cost at all":         {request: Place{buying()}, want: "cost_unknown", text: map[WarningKind]string{WarnCostUnknown: "The value, the margin and the charges are not known."}},
		"cost on its way":        {request: Place{buying()}, change: func(f *situation) { f.waiting = true }},
		"a cancel costs nothing": {request: Cancel{resting()}},

		"a sell of all": {request: Place{buying(atMarket, selling)}, change: costKnown},
		"a sell of more": {
			request: Place{buying(atMarket, selling, lots("195"))}, change: costKnown, want: "more_than_held",
			text: map[WarningKind]string{WarnMoreThanHeld: "You hold 130 " + contract.Symbol + ", and this sells 195: it opens a position the other way."},
		},
		"a buy back of more": {
			request: Place{buying(on(put, market.ProductNRML, "130"), atMarket)}, change: costKnown, want: "more_than_held",
			text: map[WarningKind]string{WarnMoreThanHeld: "You are short 65 " + put.Symbol + ", and this buys 130: it opens a position the other way."},
		},
		"a sell of another product": {
			request: Place{buying(atMarket, selling, on(contract, market.ProductMIS, "195"))}, change: costKnown, want: "other_product",
			text: map[WarningKind]string{WarnOtherProduct: "You hold 130 " + contract.Symbol + " in NRML. This order is in MIS, so it leaves that as it is and opens a second position."},
		},
		"a buy back of another product": {request: Place{buying(on(put, market.ProductMIS, "65"), atMarket)}, change: costKnown, want: "other_product"},
		"more of it in another product": {request: Place{buying(atMarket, on(contract, market.ProductMIS, "65"))}, change: costKnown},
		"a sell of a holding in another product": {
			request: Place{buying(atMarket, selling, on(stock, market.ProductMIS, "2"))}, change: costKnown, want: "other_product",
			desk: func(s *desk.Snapshot) {
				s.Positions.Rows = nil
				s.Holdings.Book.Rows = []trade.Holding{{Ref: stock, Product: market.ProductCNC, Quantity: n("7")}}
			},
			text: map[WarningKind]string{WarnOtherProduct: "You hold 7 " + stock.Symbol + " in CNC. This order is in MIS, so it leaves that as it is and opens a second position."},
		},
		"a sell where the product says nothing": {
			request: Place{buying(atMarket, selling, on(coin, market.ProductNRML, "0.6"))}, change: costKnown, want: "more_than_held",
		},
		"a standing sell of more": {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Quantity = d("195") })}, change: costKnown, want: "more_than_held"},
		"a sell beside one that still works": {
			request: Place{buying(atMarket, selling, lots("65"))}, want: "more_than_held",
			change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Accepted, sold)} },
			text:   map[WarningKind]string{WarnMoreThanHeld: "You hold 130 " + contract.Symbol + ", orders from here may still take 130 of it, and this sells 65: it opens a position the other way."},
		},
		"a sell beside a full close": {
			request: Place{buying(atMarket, selling, lots("65"))}, want: "more_than_held",
			change: func(f *situation) {
				costKnown(f)
				f.earlier = []*sentOrder{earlier(Accepted, sold, func(o *sentOrder) { o.full, o.Quantity = true, decimal.Zero })}
			},
		},
		"a sell after one that is settled": {
			request: Place{buying(atMarket, selling, lots("65"))},
			change: func(f *situation) {
				costKnown(f)
				f.earlier = []*sentOrder{earlier(Accepted, sold, func(o *sentOrder) { o.settled = true })}
			},
		},
		"the changed order itself does not count": {
			request: change(func() trade.OrderRow { o := resting(); o.Side = trade.Sell; return o }(), limit("99")), want: "disclosed",
			change: func(f *situation) {
				costKnown(f)
				f.earlier = []*sentOrder{earlier(Accepted, sold, func(o *sentOrder) { o.id = "11" })}
			},
		},

		"the same again":             {request: Place{buying()}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Accepted, justNow)} }, want: "similar"},
		"the same after ten seconds": {request: Place{buying()}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Accepted)} }},
		"the same, but not sent":     {request: Place{buying()}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(NotSent, justNow)} }},
		"another quantity":           {request: Place{buying(lots("65"))}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Accepted, justNow)} }},
		"the other side":             {request: Place{buying(atMarket, selling)}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Accepted, justNow)} }},
		"the other mode": {request: Place{buying()}, change: func(f *situation) {
			costKnown(f)
			f.earlier = []*sentOrder{earlier(Unknown, justNow, func(o *sentOrder) { o.mode = trade.ModeSandbox })}
		}},
		"after an unknown one":       {request: Place{buying(lots("65"))}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Unknown)} }, want: "unknown_before!"},
		"after one on its way":       {request: Place{buying(lots("65"))}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Sending)} }, want: "unknown_before!"},
		"after one being looked for": {request: Place{buying(lots("65"))}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Looking)} }, want: "unknown_before!"},
		"after one that looks found": {request: Place{buying(lots("65"))}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Found)} }, want: "unknown_before!"},
		"after one not found":        {request: Place{buying(lots("65"))}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(NotFound)} }},
		"after one that waits":       {request: Place{buying(lots("65"))}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Queued)} }, want: "unknown_before!", text: map[WarningKind]string{WarnUnknownBefore: "waits for approval in OpenAlgo"}},
		"after an unknown close": {request: Place{buying(atMarket, selling, lots("65"))}, change: func(f *situation) {
			costKnown(f)
			f.earlier = []*sentOrder{earlier(Unknown, sold, func(o *sentOrder) { o.full, o.Quantity = true, decimal.Zero })}
		}, want: "unknown_before!,more_than_held"},
		"a leg after an unknown one": {request: PlaceBasket{[]trade.NewOrder{buying(on(put, market.ProductNRML, "65"), limit("80")), buying(lots("65"))}}, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Unknown)} }, want: "unknown_before!,not_together"},
		"an unknown one with another product": {
			request: Place{buying(on(perp, market.ProductNRML, "1"), atMarket)}, want: "unknown_before!",
			change: func(f *situation) {
				costKnown(f)
				f.earlier = []*sentOrder{earlier(Unknown, func(o *sentOrder) { o.Ref, o.Product, o.Quantity = perp, market.ProductMIS, d("2") })}
			},
		},
		"a standing one after an unknown standing one": {request: PlaceGTT{standing()}, want: "unknown_before!", change: func(f *situation) {
			costKnown(f)
			f.earlier = []*sentOrder{earlier(Unknown, sold, func(o *sentOrder) { o.standing = true })}
		}},
		"an order after an unknown standing one": {request: Place{buying(selling, lots("65"))}, change: func(f *situation) {
			costKnown(f)
			f.earlier = []*sentOrder{earlier(Unknown, sold, func(o *sentOrder) { o.standing = true })}
		}},
		"after an answer that it waits": {
			request: Place{buying()}, change: func(f *situation) { costKnown(f); f.approval = true }, want: "approval!",
			text: map[WarningKind]string{WarnApproval: "It waits for approval in OpenAlgo and will run in the mode OpenAlgo is in when it is approved, LIVE included."},
		},
		"a change is never kept for approval": {request: change(resting(), limit("91")), change: func(f *situation) { costKnown(f); f.approval = true }, want: "disclosed"},

		"a basket":           {request: PlaceBasket{[]trade.NewOrder{buying(), buying(on(put, market.ProductNRML, "65"), limit("80"))}}, change: costKnown, want: "not_together"},
		"a basket of one":    {request: PlaceBasket{[]trade.NewOrder{buying()}}, change: costKnown},
		"a split that opens": {request: PlaceSplit{buying(lots("3510")), d("1755")}, change: costKnown, want: "pieces"},
		"a split of a part":  {request: pieces("65"), change: costKnown, want: "pieces"},
		"a split that closes": {
			request: pieces("130"), change: costKnown, want: "overshoot!,pieces",
			text: map[WarningKind]string{WarnOvershoot: "this can overshoot if the position changes"},
		},
		"a split of more": {request: pieces("195"), change: costKnown, want: "overshoot!,more_than_held,pieces"},
		"a change":        {request: change(resting(), limit("91")), change: costKnown, want: "disclosed"},
		"a live pair": {request: PlaceGTT{standing(func(o *trade.NewGTT) {
			o.Kind, o.Above = trade.GTTPair, trade.GTTTrigger{Trigger: d("120"), Limit: d("119")}
		})}, change: costKnown, want: "pair!"},
		"a sandbox pair": {request: PlaceGTT{standing(func(o *trade.NewGTT) {
			o.Kind, o.Above = trade.GTTPair, trade.GTTTrigger{Trigger: d("120"), Limit: d("119")}
		})}, desk: sandbox, change: costKnown, want: "pair"},
		"a buy stop with a low limit": {
			request: Place{buying(priced(trade.PriceStopLimit, "109", "110"))}, change: costKnown, want: "limit_side!",
			text: map[WarningKind]string{WarnLimitSide: "reaches the trigger of 110.00, a BUY limit of 109.00 does not trade at once: the order waits, and a stop would not protect you. For a stop choose a limit at the trigger or above it."},
		},
		"a buy stop at its limit": {request: Place{buying(priced(trade.PriceStopLimit, "110", "110"))}, change: costKnown},
		"a sell stop with a high limit": {
			request: Place{buying(selling, priced(trade.PriceStopLimit, "91", "90"))}, change: costKnown, want: "limit_side!",
			text: map[WarningKind]string{WarnLimitSide: "a SELL limit of 91.00 does not trade at once: the order waits, and a stop would not protect you. For a stop choose a limit at the trigger or below it."},
		},
		"a change to a high limit": {request: change(partly(), limit("71.05")), change: costKnown, want: "limit_side!,part_filled,disclosed"},
		"a bad stop in a basket": {
			request: PlaceBasket{[]trade.NewOrder{buying(), buying(on(put, market.ProductNRML, "65"), priced(trade.PriceStopLimit, "79", "90"))}}, change: costKnown, want: "limit_side!,not_together",
		},
		"a bad stop in pieces": {request: PlaceSplit{buying(lots("3510"), priced(trade.PriceStopLimit, "109", "110")), d("1755")}, change: costKnown, want: "limit_side!,pieces"},
		"a standing sell at the market": {
			request: PlaceGTT{standing(atTrigger)}, change: costKnown, want: "standing_market!",
			text: map[WarningKind]string{WarnStandingMarket: "a stop would not protect you. To set the limit yourself, choose LIMIT with a price a little below the trigger."},
		},
		"a standing buy at the market": {
			request: PlaceGTT{standing(atTrigger, func(o *trade.NewGTT) {
				o.Side, o.Quantity, o.Below, o.Above = trade.Buy, d("65"), trade.GTTTrigger{}, trade.GTTTrigger{Trigger: d("120")}
			})}, change: costKnown, want: "standing_market!",
			text: map[WarningKind]string{WarnStandingMarket: "a little above the trigger."},
		},
		"a standing one changed to the market":  {request: ModifyGTT{single(), standing(atTrigger)}, change: costKnown, want: "standing_market!"},
		"a standing one at the market, sandbox": {request: PlaceGTT{standing(atTrigger)}, change: costKnown, desk: sandbox, want: "standing_market!"},
		"a standing one at a limit":             {request: ModifyGTT{single(), standing()}, change: costKnown},
		"a live run": {
			request: StartStrategy{strategies[0], trade.RunLive}, want: "run_mode!",
			text: map[WarningKind]string{WarnRunMode: "Its orders are sent at once, also when OpenAlgo is set to ask for your approval first."},
		},
		"a sandbox run":                {request: StartStrategy{strategies[0], trade.RunSandbox}},
		"a run after an unknown start": {request: StartStrategy{strategies[0], trade.RunSandbox}, change: func(f *situation) { f.unsureRun = "start strategy one, a sandbox run" }, want: "unknown_before!"},
		"a stop of a run":              {request: StopStrategy{strategies[1], trade.StrategyRun{ID: 7}}, want: "stop_market"},

		"a close beside orders": {
			request: closing, change: costKnown, want: "orders_left",
			text: map[WarningKind]string{WarnOrdersLeft: "2 orders on this contract stay open and can open a new position: BUY LIMIT at 90.00, a standing SELL with trigger 90.00."},
		},
		"a close beside nothing": {request: closing, change: costKnown, desk: func(s *desk.Snapshot) { s.Orders.Rows, s.GTTs.Rows = nil, nil }},
		"a close beside one order": {
			request: closing, change: costKnown, desk: func(s *desk.Snapshot) {
				s.Orders.Rows[0].PriceType, s.Orders.Rows[0].Trigger, s.GTTs.Rows = trade.PriceStopMarket, d("110"), nil
			},
			want: "orders_left", text: map[WarningKind]string{WarnOrdersLeft: "1 order on this contract stays open and can open a new position: BUY SL-M with trigger 110.00."},
		},
		"a close with orders of another product": {request: Close{held(contract, market.ProductMIS, "130")}, change: costKnown},
		"a close while it is closed":             {request: closing, change: costKnown, desk: func(s *desk.Snapshot) { s.Orders.Rows, s.GTTs.Rows, s.Markets["NFO"] = nil, nil, market.MarketClosed }, want: "market_closed"},
		"a close of a coin": {
			request: Close{held(coin, market.ProductCNC, "0.5")}, change: costKnown, want: "sell_all!",
			text: map[WarningKind]string{WarnSellAll: "This sells your whole free balance of BTC, also what you held before."},
		},
		"a close of a perpetual":              {request: Close{held(perp, market.ProductNRML, "2")}, change: costKnown},
		"a close of a coin or not, not known": {request: Close{held(coin, market.ProductCNC, "0.5")}, desk: func(s *desk.Snapshot) { s.Instruments = nil }, change: costKnown, want: "sell_all!"},
		"a close after a book that lags":      {request: closing, desk: func(s *desk.Snapshot) { s.Orders.Rows, s.GTTs.Rows = nil, nil }, change: func(f *situation) { costKnown(f); f.lagging = "order 99" }, want: "unknown_before!"},
		"a close after one that waits":        {request: closing, desk: func(s *desk.Snapshot) { s.Orders.Rows, s.GTTs.Rows = nil, nil }, change: func(f *situation) { costKnown(f); f.earlier = []*sentOrder{earlier(Queued, sold)} }, want: "unknown_before!"},
	} {
		t.Run(name, func(t *testing.T) {
			f := situation{desk: book(), now: time.Now()}
			if tt.desk != nil {
				tt.desk(f.desk)
			}
			if tt.change != nil {
				tt.change(&f)
			}
			list := warnings(tt.request, f)
			var kinds []string
			for _, w := range list {
				kind := string(w.Kind)
				if w.Level == LevelMustAccept {
					kind += "!"
				}
				kinds = append(kinds, kind)
				if want, there := tt.text[w.Kind]; there && !strings.Contains(w.Text, want) {
					t.Errorf("%s: got %q, want %q", w.Kind, w.Text, want)
				}
				// The privacy switch shows the second text, which must be there and must not
				// hold a figure.
				if w.Private != (w.Hidden != "") || strings.ContainsAny(strings.ReplaceAll(w.Hidden, contract.Symbol, ""), "0123456789") {
					t.Errorf("%s: private %t, with the second text %q", w.Kind, w.Private, w.Hidden)
				}
			}
			if got := strings.Join(kinds, ","); got != tt.want {
				t.Errorf("got %q, want %q: %+v", got, tt.want, list)
			}
		})
	}
}

// Whatever holds a figure of the account has to be marked.
func TestWarningsAboutTheAccountArePrivate(t *testing.T) {
	f := situation{desk: book(), now: time.Now(), earlier: []*sentOrder{earlier(Unknown, func(o *sentOrder) { o.Side = trade.Sell })}}
	f.cost.Margin.Required, f.cost.Available = n("12935"), n("5000")
	private := map[WarningKind]bool{}
	for _, w := range warnings(Place{buying(atMarket, selling, func(o *trade.NewOrder) { o.Quantity = d("195") })}, f) {
		private[w.Kind] = w.Private
	}
	want := map[WarningKind]bool{WarnFunds: true, WarnMoreThanHeld: true, WarnUnknownBefore: true, WarnCostUnknown: false}
	if !reflect.DeepEqual(private, want) {
		t.Errorf("got %v, want %v", private, want)
	}
}
