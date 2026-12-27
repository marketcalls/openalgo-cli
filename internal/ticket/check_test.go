package ticket

import (
	"strings"
	"testing"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

func sandbox(s *desk.Snapshot) {
	s.Server.Mode, s.Positions.Mode, s.Orders.Mode, s.GTTs.Mode = trade.ModeSandbox, trade.ModeSandbox, trade.ModeSandbox, trade.ModeSandbox
}

func change(row trade.OrderRow, changes ...func(*trade.NewOrder)) Modify {
	order := trade.NewOrder{
		Ref: row.Ref, Product: row.Product, Side: row.Side, PriceType: row.PriceType, Quantity: row.Quantity, Price: row.Price, Trigger: row.Trigger,
	}
	for _, change := range changes {
		change(&order)
	}
	return Modify{Was: row, Order: order}
}

// marketRow is an order at the market that still waits.
func marketRow() trade.OrderRow {
	row := resting()
	row.PriceType = trade.PriceMarket
	return row
}

func TestCheck(t *testing.T) {
	limit := func(price string) func(*trade.NewOrder) { return func(o *trade.NewOrder) { o.Price = d(price) } }
	quantity := func(q string) func(*trade.NewOrder) { return func(o *trade.NewOrder) { o.Quantity = d(q) } }
	disclosed := func(q string) func(*trade.NewOrder) { return func(o *trade.NewOrder) { o.Disclosed = d(q) } }
	product := func(p market.Product) func(*trade.NewOrder) { return func(o *trade.NewOrder) { o.Product = p } }
	both := func(o *trade.NewGTT) {
		o.Kind, o.Above = trade.GTTPair, trade.GTTTrigger{Trigger: d("120"), Limit: d("119")}
	}
	changeGTT := func(changes ...func(*trade.NewGTT)) ModifyGTT {
		return ModifyGTT{Was: single(), Order: standing(changes...)}
	}
	// Only the higher trigger of the pair is changed.
	changePair := func(was trade.GTT) ModifyGTT {
		leg := was.Legs[0]
		return ModifyGTT{Was: was, Order: trade.NewGTT{
			Ref: was.Ref, Kind: was.Kind, Product: leg.Product, Side: leg.Side, Quantity: leg.Quantity, PriceType: leg.PriceType,
			Below: trade.GTTTrigger{Trigger: was.Triggers[0], Limit: leg.Price}, Above: trade.GTTTrigger{Trigger: d("91"), Limit: d("91.5")},
		}}
	}
	uneven := func(change func(*trade.GTTLeg)) trade.GTT {
		row := pair()
		change(&row.Legs[1])
		return row
	}
	with := func(row trade.GTT) func(*desk.Snapshot) { return func(s *desk.Snapshot) { s.GTTs.Rows[1] = row } }
	legs := func(refs ...market.Ref) PlaceBasket {
		var basket PlaceBasket
		for _, ref := range refs {
			basket.Legs = append(basket.Legs, buying(func(o *trade.NewOrder) { o.Ref = ref }))
		}
		return basket
	}
	var crowd []market.Ref
	for range trade.MaxBasketLegs + 1 {
		crowd = append(crowd, market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC26" + d("24000").Add(decimal.NewFromInt(int64(len(crowd)*50))).String() + "CE"})
	}
	split := func(total, piece string, changes ...func(*trade.NewOrder)) PlaceSplit {
		return PlaceSplit{Order: buying(append(changes, quantity(total))...), Piece: d(piece)}
	}
	strategies := book().Strategies.Rows

	for name, tt := range map[string]struct {
		request Request
		desk    func(*desk.Snapshot)
		field   Field
		leg     int
		want    string // a part of the only problem, or "" for none
	}{
		"a good order":                  {request: Place{buying()}},
		"a good market order":           {request: Place{buying(atMarket)}},
		"a good stop limit":             {request: Place{buying(priced(trade.PriceStopLimit, "111", "110"))}},
		"a good stop market":            {request: Place{buying(priced(trade.PriceStopMarket, "0", "110"))}},
		"a good disclosed part":         {request: Place{buying(disclosed("65"))}},
		"a good fraction":               {request: Place{buying(on(coin, market.ProductNRML, "0.00123"), limit("8000000"))}},
		"details not read yet":          {request: Place{buying(on(fresh, market.ProductNRML, "7"), limit("9.999"))}},
		"no contract":                   {request: Place{buying(on(market.Ref{}, market.ProductNRML, "65"))}, field: FieldContract, want: "choose a contract"},
		"an index":                      {request: Place{buying(on(index, market.ProductMIS, "1"))}, field: FieldContract, want: "cannot be traded"},
		"an unknown contract":           {request: Place{buying(on(ghost, market.ProductNRML, "65"))}, field: FieldContract, want: "Symbol not found"},
		"no side":                       {request: Place{buying(func(o *trade.NewOrder) { o.Side = "" })}, field: FieldSide, want: "BUY or SELL"},
		"no product":                    {request: Place{buying(product(""))}, field: FieldProduct, want: "choose a product"},
		"a product it has not":          {request: Place{buying(product(market.ProductCNC))}, field: FieldProduct, want: "NFO has no CNC"},
		"no price type":                 {request: Place{buying(func(o *trade.NewOrder) { o.PriceType = "" })}, field: FieldPriceType, want: "price type"},
		"no quantity":                   {request: Place{buying(quantity("0"))}, field: FieldQuantity, want: "enter a quantity"},
		"a negative quantity":           {request: Place{buying(quantity("-65"))}, field: FieldQuantity, want: "enter a quantity"},
		"not whole lots":                {request: Place{buying(quantity("100"))}, field: FieldQuantity, want: "lots of 65"},
		"above the freeze limit":        {request: Place{buying(quantity("1820"))}, field: FieldQuantity, want: "at most 1755 in one order: split it"},
		"up to the freeze limit":        {request: Place{buying(quantity("1755"))}},
		"a fraction in sandbox":         {request: Place{buying(on(coin, market.ProductNRML, "0.00123"), limit("8000000"))}, desk: sandbox, field: FieldQuantity, want: "whole quantities"},
		"no price":                      {request: Place{buying(limit("0"))}, field: FieldPrice, want: "enter a price"},
		"a buy stop at its limit":       {request: Place{buying(priced(trade.PriceStopLimit, "110", "110"))}},
		"a buy stop with a low limit":   {request: Place{buying(priced(trade.PriceStopLimit, "109", "110"))}, field: FieldPrice, want: "the limit of a BUY stop has to be at its trigger or above it: when the price reaches 110.00, a limit of 109.00 does not trade"},
		"a sell stop at its limit":      {request: Place{buying(selling, priced(trade.PriceStopLimit, "90", "90"))}},
		"a good sell stop":              {request: Place{buying(selling, priced(trade.PriceStopLimit, "89", "90"))}},
		"a sell stop with a high limit": {request: Place{buying(selling, priced(trade.PriceStopLimit, "91", "90"))}, field: FieldPrice, want: "the limit of a SELL stop has to be at its trigger or below it"},
		"a change to a high limit":      {request: change(partly(), limit("71.05")), field: FieldPrice, want: "at its trigger or below it"},
		"a bad stop in a basket":        {request: PlaceBasket{[]trade.NewOrder{buying(), buying(on(put, market.ProductNRML, "65"), priced(trade.PriceStopLimit, "79", "90"))}}, field: FieldPrice, leg: 1, want: "at its trigger or above it"},
		"a bad stop in pieces":          {request: split("3510", "1755", priced(trade.PriceStopLimit, "109", "110")), field: FieldPrice, want: "at its trigger or above it"},
		"a price between ticks":         {request: Place{buying(limit("99.52"))}, field: FieldPrice, want: "steps of 0.05"},
		"a price not wanted":            {request: Place{buying(priced(trade.PriceMarket, "99.5", "0"))}, field: FieldPrice, want: "MARKET order has no price"},
		"no trigger":                    {request: Place{buying(priced(trade.PriceStopMarket, "0", "0"))}, field: FieldTrigger, want: "enter a trigger"},
		"a trigger between ticks":       {request: Place{buying(priced(trade.PriceStopMarket, "0", "110.01"))}, field: FieldTrigger, want: "steps of 0.05"},
		"a trigger not wanted":          {request: Place{buying(priced(trade.PriceLimit, "99.5", "110"))}, field: FieldTrigger, want: "LIMIT order has no trigger"},
		"too much disclosed":            {request: Place{buying(disclosed("195"))}, field: FieldDisclosed, want: "up to the quantity"},
		"a disclosed fraction":          {request: Place{buying(disclosed("6.5"))}, field: FieldDisclosed, want: "whole number"},
		"a negative disclosed":          {request: Place{buying(disclosed("-65"))}, field: FieldDisclosed, want: "whole number"},
		"a good basket":                 {request: legs(contract, put)},
		"an empty basket":               {request: PlaceBasket{}, want: "basket is empty"},
		"a crowded basket":              {request: legs(crowd...), want: "at most 20"},
		"a leg twice":                   {request: legs(contract, put, contract), field: FieldContract, leg: 2, want: "two baskets"},
		"a symbol twice":                {request: PlaceBasket{[]trade.NewOrder{buying(on(stock, market.ProductMIS, "1"), atMarket), buying(on(twin, market.ProductMIS, "1"), atMarket)}}, field: FieldContract, leg: 1, want: "two baskets"},
		"a bad leg":                     {request: PlaceBasket{[]trade.NewOrder{buying(), buying(on(put, market.ProductNRML, "7"))}}, field: FieldQuantity, leg: 1, want: "lots of 65"},
		"a good split":                  {request: split("3510", "1755")},
		"a split of 20":                 {request: split("1300", "65")},
		"a split of 21":                 {request: split("1365", "65"), field: FieldPiece, want: "makes 21 pieces, and at most 20"},
		"a split of very many":          {request: split("65000000000000000065", "65"), field: FieldPiece, want: "makes 1000000000000000001 pieces, and at most 20"},
		"a split with a rest":           {request: split("1690", "130")},
		"no piece":                      {request: split("3510", "0"), field: FieldPiece, want: "size of the pieces"},
		"a piece above the freeze":      {request: split("3640", "1820"), field: FieldPiece, want: "at most 1755"},
		"a piece of part lots":          {request: split("3510", "100"), field: FieldPiece, want: "lots of 65"},
		"a total of part lots":          {request: split("3500", "1755"), field: FieldQuantity, want: "lots of 65"},
		"a split fraction":              {request: split("1.5", "0.5", on(coin, market.ProductNRML, "1.5"), limit("8000000")), field: FieldQuantity, want: "only whole quantities can be split"},
		"a split that hides":            {request: split("3510", "1755", disclosed("65")), field: FieldDisclosed, want: "cannot hide"},

		"a good change":                  {request: change(resting(), limit("91"))},
		"a change of the type":           {request: change(resting(), atMarket)},
		"a change of the quantity":       {request: change(resting(), quantity("65"))},
		"a change of nothing":            {request: change(resting()), want: "nothing is changed"},
		"the type in sandbox":            {request: change(resting(), atMarket), desk: sandbox, field: FieldPriceType, want: "sandbox"},
		"a change of the contract":       {request: change(resting(), limit("91"), on(put, market.ProductNRML, "130")), field: FieldContract, want: "cannot be changed"},
		"a change of the side":           {request: change(resting(), limit("91"), selling), field: FieldSide, want: "cannot be changed"},
		"a change of the product":        {request: change(resting(), limit("91"), product(market.ProductMIS)), field: FieldProduct, want: "cannot be changed"},
		"the quantity once partly done":  {request: change(partly(), quantity("65")), field: FieldQuantity, want: "part of the order is filled"},
		"the price once partly done":     {request: change(partly(), limit("70.5"))},
		"the quantity without a word":    {request: change(resting(), quantity("65")), desk: func(s *desk.Snapshot) { s.Orders.Rows[0].Filled = decimal.NullDecimal{} }, field: FieldQuantity, want: "does not say"},
		"a change of an ended order":     {request: change(ended(), limit("91")), want: "has ended"},
		"a change of a gone order":       {request: change(resting(), limit("91")), desk: func(s *desk.Snapshot) { s.Orders.Rows = s.Orders.Rows[1:] }, want: "not in the order book"},
		"a change of a nameless order":   {request: change(trade.OrderRow{Order: trade.Order{Ref: contract, Product: market.ProductNRML, Side: trade.Buy, PriceType: trade.PriceLimit, Quantity: d("65")}}, limit("91")), want: "no number"},
		"another quantity since":         {request: change(resting(), limit("91")), desk: func(s *desk.Snapshot) { s.Orders.Rows[0].Quantity = d("65") }, want: "it was 130 at 90.00 and is 65 at 90.00 now"},
		"another price since":            {request: change(resting(), limit("91")), desk: func(s *desk.Snapshot) { s.Orders.Rows[0].Price = d("90.05") }, want: "it was 130 at 90.00 and is 130 at 90.05 now"},
		"already as it should be":        {request: change(resting(), limit("91")), desk: func(s *desk.Snapshot) { s.Orders.Rows[0].Price = d("91") }, want: "is 130 at 91.00 now"},
		"another trigger since":          {request: change(partly(), limit("70.5")), desk: func(s *desk.Snapshot) { s.Orders.Rows[1].Trigger = d("72") }, want: "is 130 at trigger 72.00, limit 70.00 now"},
		"another type since":             {request: change(resting(), limit("91")), desk: func(s *desk.Snapshot) { s.Orders.Rows[0].PriceType = trade.PriceMarket }, want: "is 130 at market now"},
		"a price of no use since":        {request: change(marketRow(), priced(trade.PriceLimit, "91", "0")), desk: func(s *desk.Snapshot) { s.Orders.Rows[0] = marketRow(); s.Orders.Rows[0].Price = d("101") }},
		"a cancel":                       {request: Cancel{resting()}},
		"a cancel of a gone order":       {request: Cancel{resting()}, desk: func(s *desk.Snapshot) { s.Orders.Rows = nil }, want: "not in the order book"},
		"a cancel of an ended order":     {request: Cancel{resting()}, desk: func(s *desk.Snapshot) { s.Orders.Rows[0].Status = trade.OrderCancelled }, want: "has ended"},
		"a cancel of a nameless order":   {request: Cancel{trade.OrderRow{Order: trade.Order{Ref: contract}}}, want: "no number"},
		"a cancel without details":       {request: Cancel{resting()}, desk: func(s *desk.Snapshot) { s.Instruments = nil }},
		"a close":                        {request: Close{held(contract, market.ProductNRML, "130")}},
		"a close without details":        {request: Close{held(contract, market.ProductNRML, "130")}, desk: func(s *desk.Snapshot) { s.Instruments = nil }},
		"a close of nothing":             {request: Close{held(contract, market.ProductNRML, "130")}, desk: func(s *desk.Snapshot) { s.Positions.Rows[0].Quantity = n("0") }, want: "closed already"},
		"a close without a size":         {request: Close{held(contract, market.ProductNRML, "130")}, desk: func(s *desk.Snapshot) { s.Positions.Rows[0].Quantity = decimal.NullDecimal{} }, want: "no usable quantity"},
		"a close of a gone position":     {request: Close{held(contract, market.ProductMIS, "130")}, want: "not in the position book"},
		"a close above the freeze limit": {request: Close{held(contract, market.ProductNRML, "1820")}, desk: func(s *desk.Snapshot) { s.Positions.Rows[0].Quantity = n("1820") }, field: FieldQuantity, want: "larger than one order may be"},
		"a close of a short, too large":  {request: Close{held(put, market.ProductNRML, "-1820")}, desk: func(s *desk.Snapshot) { s.Positions.Rows[1].Quantity = n("-1820") }, field: FieldQuantity, want: "larger than one order may be"},

		"a standing order":        {request: PlaceGTT{standing()}},
		"a standing market order": {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.PriceType, o.Below.Limit = trade.PriceMarket, decimal.Zero })}},
		"a standing pair":         {request: PlaceGTT{standing(both)}},
		"a pair at the market": {request: PlaceGTT{standing(both, func(o *trade.NewGTT) {
			o.PriceType, o.Below.Limit, o.Above.Limit = trade.PriceMarket, decimal.Zero, decimal.Zero
		})}, field: FieldPriceType, want: "LIMIT"},
		"a standing order for a day": {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Product = market.ProductMIS })}, field: FieldProduct, want: "MIS"},
		"a standing stop order":      {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.PriceType = trade.PriceStopLimit })}, field: FieldPriceType, want: "LIMIT or MARKET"},
		"no trigger at all":          {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Below = trade.GTTTrigger{} })}, field: FieldBelow, want: "enter a trigger"},
		"two triggers for one":       {request: PlaceGTT{standing(both, func(o *trade.NewGTT) { o.Kind = trade.GTTSingle })}, field: FieldAbove, want: "one trigger"},
		"one trigger for two":        {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Kind = trade.GTTPair })}, field: FieldAbove, want: "enter a trigger"},
		"no kind":                    {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Kind = "" })}, want: "one trigger or two"},
		"below the price, but above": {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Below.Trigger = d("101") })}, field: FieldBelow, want: "below the last price"},
		"above the price, but below": {request: PlaceGTT{standing(func(o *trade.NewGTT) {
			o.Above, o.Below = trade.GTTTrigger{Trigger: d("99"), Limit: d("99")}, trade.GTTTrigger{}
		})}, field: FieldAbove, want: "above the last price"},
		"triggers without a price":        {request: PlaceGTT{standing(both, func(o *trade.NewGTT) { o.Below.Trigger = d("125") })}, desk: func(s *desk.Snapshot) { s.Prices = nil }, field: FieldBelow, want: "below the other"},
		"a trigger limit missing":         {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Below.Limit = decimal.Zero })}, field: FieldBelow, want: "enter a price"},
		"a trigger limit off a tick":      {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Below.Limit = d("89.51") })}, field: FieldBelow, want: "steps of 0.05"},
		"a standing trigger off tick":     {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Below.Trigger = d("90.01") })}, field: FieldBelow, want: "steps of 0.05"},
		"a limit without its trigger":     {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Above.Limit = d("120") })}, field: FieldAbove, want: "without a trigger"},
		"a limit at the market":           {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.PriceType = trade.PriceMarket })}, field: FieldBelow, want: "MARKET order has no price"},
		"standing part lots":              {request: PlaceGTT{standing(func(o *trade.NewGTT) { o.Quantity = d("7") })}, field: FieldQuantity, want: "lots of 65"},
		"no standing orders here":         {request: PlaceGTT{standing()}, desk: func(s *desk.Snapshot) { s.GTTs = desk.GTTs{Read: desk.Read{Unsupported: true}} }, want: "no standing orders"},
		"a good standing change":          {request: changeGTT(func(o *trade.NewGTT) { o.Below.Trigger = d("91") })},
		"a standing change of none":       {request: changeGTT(func(o *trade.NewGTT) { o.Below.Limit = d("89") }), want: "nothing is changed"},
		"another standing contract":       {request: changeGTT(func(o *trade.NewGTT) { o.Ref, o.Below = put, trade.GTTTrigger{Trigger: d("70"), Limit: d("70")} }), field: FieldContract, want: "cannot be changed"},
		"another standing side":           {request: changeGTT(func(o *trade.NewGTT) { o.Side = trade.Buy }), field: FieldSide, want: "cannot be changed"},
		"another standing product":        {request: changeGTT(func(o *trade.NewGTT) { o.Product = market.ProductCNC }), desk: func(s *desk.Snapshot) {}, field: FieldProduct, want: "cannot be changed"},
		"a standing pair changed":         {request: changePair(pair())},
		"a pair of two quantities":        {request: changePair(uneven(func(leg *trade.GTTLeg) { leg.Quantity = d("130") })), desk: with(uneven(func(leg *trade.GTTLeg) { leg.Quantity = d("130") })), want: "the two sides of this standing order differ"},
		"a pair of two sides":             {request: changePair(pair()), desk: with(uneven(func(leg *trade.GTTLeg) { leg.Side = trade.Sell })), want: "the two sides of this standing order differ"},
		"a pair of two products":          {request: changePair(pair()), desk: with(uneven(func(leg *trade.GTTLeg) { leg.Product = market.ProductCNC })), want: "the two sides of this standing order differ"},
		"a pair of two types":             {request: changePair(pair()), desk: with(uneven(func(leg *trade.GTTLeg) { leg.PriceType = trade.PriceMarket })), want: "the two sides of this standing order differ"},
		"a cancel of an uneven pair":      {request: CancelGTT{pair()}, desk: with(uneven(func(leg *trade.GTTLeg) { leg.Quantity = d("130") }))},
		"another standing kind":           {request: changeGTT(both), want: "one trigger cannot get a second"},
		"another standing quantity since": {request: changeGTT(func(o *trade.NewGTT) { o.Below.Trigger = d("91") }), desk: func(s *desk.Snapshot) { s.GTTs.Rows[0].Legs[0].Quantity = d("195") }, want: "it was 65 at 89.00 with trigger 90.00 and is 195 at 89.00 with trigger 90.00 now"},
		"another standing trigger since":  {request: changeGTT(func(o *trade.NewGTT) { o.Below.Trigger = d("91") }), desk: func(s *desk.Snapshot) { s.GTTs.Rows[0].Triggers[0] = d("85") }, want: "with trigger 85.00 now"},
		"another standing limit since":    {request: changeGTT(func(o *trade.NewGTT) { o.Below.Trigger = d("91") }), desk: func(s *desk.Snapshot) { s.GTTs.Rows[0].Legs[0].Price = d("88") }, want: "is 65 at 88.00 with"},
		"another standing type since":     {request: changeGTT(func(o *trade.NewGTT) { o.Below.Trigger = d("91") }), desk: func(s *desk.Snapshot) { s.GTTs.Rows[0].Legs[0].PriceType = trade.PriceMarket }, want: "is 65 at market with"},
		"a standing order gone":           {request: changeGTT(), desk: func(s *desk.Snapshot) { s.GTTs.Rows = nil }, want: "not in the list"},
		"a standing order done":           {request: CancelGTT{single()}, desk: func(s *desk.Snapshot) { s.GTTs.Rows[0].Active = false }, want: "has ended"},
		"a standing cancel":               {request: CancelGTT{single()}},
		"a nameless standing order":       {request: CancelGTT{trade.GTT{Ref: contract}}, want: "no number"},

		"a live run":             {request: StartStrategy{strategies[0], trade.RunLive}},
		"a run without a mode":   {request: StartStrategy{strategies[0], ""}, field: FieldRunMode, want: "live or in sandbox"},
		"a run that runs":        {request: StartStrategy{strategies[1], trade.RunSandbox}, want: "runs already"},
		"a run by a signal":      {request: StartStrategy{strategies[2], trade.RunLive}, want: "first signal"},
		"a live run not allowed": {request: StartStrategy{trade.Strategy{ID: 1}, trade.RunLive}, desk: func(s *desk.Snapshot) { s.Strategies.Rows[0].LiveAllowed = false }, field: FieldRunMode, want: "not allowed to trade live"},
		"a strategy gone":        {request: StartStrategy{trade.Strategy{ID: 9}, trade.RunLive}, want: "not in the list"},
		"no strategy":            {request: StartStrategy{trade.Strategy{}, trade.RunLive}, want: "choose a strategy"},
		"a stop":                 {request: StopStrategy{strategies[1], trade.StrategyRun{ID: 7}}},
		"a stop of another run":  {request: StopStrategy{strategies[1], trade.StrategyRun{ID: 6}}, want: "another run"},
		"a stop of an ended run": {request: StopStrategy{strategies[0], trade.StrategyRun{ID: 7}}, want: "has ended"},
		"a stop of no run":       {request: StopStrategy{strategies[1], trade.StrategyRun{}}, want: "choose a run"},
	} {
		t.Run(name, func(t *testing.T) {
			s := book()
			if tt.desk != nil {
				tt.desk(s)
			}
			problems, _ := check(tt.request, s)
			switch {
			case tt.want == "":
				if len(problems) > 0 {
					t.Fatalf("problems: %+v", problems)
				}
			case len(problems) != 1:
				t.Fatalf("got %d problems, want one with %q: %+v", len(problems), tt.want, problems)
			case problems[0].Field != tt.field || problems[0].Leg != tt.leg || !strings.Contains(problems[0].Text, tt.want):
				t.Errorf("got %+v, want field %d, leg %d and %q", problems[0], tt.field, tt.leg, tt.want)
			}
		})
	}
}

func TestCheckLooksAtEveryLeg(t *testing.T) {
	problems, _ := check(PlaceBasket{[]trade.NewOrder{
		buying(on(ghost, market.ProductNRML, "65")), buying(on(put, market.ProductNRML, "7"), func(o *trade.NewOrder) { o.Side = "" }),
	}}, book())
	if len(problems) != 3 || problems[0].Leg != 0 || problems[1].Leg != 1 || problems[2].Leg != 1 {
		t.Errorf("got %+v", problems)
	}
}

// What is not known yet is no problem, but a review waits for it.
func TestCheckSaysWhatIsMissing(t *testing.T) {
	for name, tt := range map[string]struct {
		request Request
		desk    func(*desk.Snapshot)
		want    string
	}{
		"nothing":                           {Place{buying()}, nil, ""},
		"details":                           {Place{buying(on(fresh, market.ProductNRML, "65"))}, nil, "details of " + fresh.Symbol},
		"nothing for a close":               {Close{held(contract, market.ProductNRML, "130")}, func(s *desk.Snapshot) { s.Instruments = nil }, ""},
		"positions of the other mode":       {Close{held(contract, market.ProductNRML, "130")}, func(s *desk.Snapshot) { s.Positions.Mode = trade.ModeSandbox }, "position book"},
		"orders of the other mode":          {Cancel{resting()}, func(s *desk.Snapshot) { s.Orders.Mode = trade.ModeSandbox }, "order book"},
		"orders never read":                 {change(resting(), atMarket), func(s *desk.Snapshot) { s.Orders = desk.Orders{} }, "order book"},
		"standing orders never read":        {PlaceGTT{standing()}, func(s *desk.Snapshot) { s.GTTs = desk.GTTs{} }, "standing orders"},
		"standing orders of the other mode": {CancelGTT{single()}, func(s *desk.Snapshot) { s.GTTs.Mode = trade.ModeSandbox }, "standing orders"},
		"the price of a standing order":     {PlaceGTT{standing()}, func(s *desk.Snapshot) { s.Prices = nil }, ""},
		"strategies never read":             {StartStrategy{trade.Strategy{ID: 1}, trade.RunSandbox}, func(s *desk.Snapshot) { s.Strategies = desk.Strategies{} }, "strategies"},
	} {
		t.Run(name, func(t *testing.T) {
			s := book()
			if tt.desk != nil {
				tt.desk(s)
			}
			problems, missing := check(tt.request, s)
			if len(problems) > 0 {
				t.Errorf("problems: %+v", problems)
			}
			if got := strings.Join(missing, ", "); (got == "") != (tt.want == "") || !strings.Contains(got, tt.want) {
				t.Errorf("missing %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClosePieces(t *testing.T) {
	in := instrument(contract, "CE", "65", "0.05", "1800")
	unlimited := in
	unlimited.FreezeQty = decimal.Zero
	for name, tt := range map[string]struct {
		in    market.Instrument
		held  trade.Position
		side  trade.Side
		total string
		ok    bool
	}{
		"long":         {in, held(contract, market.ProductNRML, "3640"), trade.Sell, "3640", true},
		"short":        {in, held(contract, market.ProductNRML, "-3640"), trade.Buy, "3640", true},
		"with a rest":  {in, held(contract, market.ProductNRML, "3650"), trade.Sell, "3640", true},
		"small enough": {in, held(contract, market.ProductNRML, "1755"), "", "0", false},
		"no limit":     {unlimited, held(contract, market.ProductNRML, "3640"), "", "0", false},
		"no size":      {in, trade.Position{Ref: contract, Product: market.ProductNRML}, "", "0", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := ClosePieces(tt.held, tt.in)
			if ok != tt.ok {
				t.Fatalf("ok is %t", ok)
			}
			if !ok {
				return
			}
			want := trade.NewOrder{Ref: contract, Product: market.ProductNRML, Side: tt.side, PriceType: trade.PriceMarket, Quantity: d(tt.total)}
			if got.Order != want && !got.Order.Quantity.Equal(want.Quantity) || got.Order.Side != tt.side || got.Order.Product != want.Product ||
				got.Order.PriceType != want.PriceType || !got.Piece.Equal(d("1755")) {
				t.Errorf("got %+v", got)
			}
		})
	}
}

// A text of the server, or a figure of the account, needs a second text.
func TestPrivateProblemsHaveASecondText(t *testing.T) {
	problems, _ := check(Place{buying(on(ghost, market.ProductNRML, "65"))}, book())
	if len(problems) != 1 || !problems[0].Private || problems[0].Hidden == "" || strings.Contains(problems[0].Hidden, "Symbol not found") {
		t.Errorf("got %+v", problems)
	}
	s := book()
	s.Orders.Rows[0].Quantity, s.GTTs.Rows[0].Legs[0].Quantity = d("195"), d("195")
	for _, request := range []Request{change(resting(), atMarket), ModifyGTT{single(), standing()}} {
		problems, _ = check(request, s)
		if len(problems) != 1 || !problems[0].Private || problems[0].Hidden == "" || strings.ContainsAny(problems[0].Hidden, "0123456789") {
			t.Errorf("got %+v", problems)
		}
	}
}
