package tui

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/stream"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// fakeEngine hands out the snapshot a test gave it and writes down what it was
// asked to do.
type fakeEngine struct {
	mu      sync.Mutex
	snap    engine.Snapshot
	sent    []engine.Command
	full    bool // takes no commands
	slow    bool // takes them, but does nothing yet
	stopped bool // publishes nothing new, as if it hung
	changed chan struct{}
	done    chan struct{}
	end     sync.Once
}

func newFakeEngine(s engine.Snapshot) *fakeEngine {
	return &fakeEngine{snap: s, changed: make(chan struct{}, 1), done: make(chan struct{})}
}

func (f *fakeEngine) Run(context.Context) error { return nil }

func (f *fakeEngine) Send(c engine.Command) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.full {
		return false
	}
	f.sent = append(f.sent, c)
	if f.slow {
		return true
	}
	switch c := c.(type) {
	case engine.TurnOn:
		f.snap.Activation = engine.Activation{On: true}
	case engine.TurnOff:
		f.snap.Activation = engine.Activation{Off: c.Reason, OffText: "turned off by you"}
	}
	return true
}

func (f *fakeEngine) Snapshot() *engine.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.stopped {
		f.snap.At = time.Now()
	}
	s := f.snap
	return &s
}

func (f *fakeEngine) Changed() <-chan struct{} { return f.changed }
func (f *fakeEngine) Done() <-chan struct{}    { return f.done }

func (f *fakeEngine) finish() { f.end.Do(func() { close(f.done) }) }

// set changes how the engine behaves.
func (f *fakeEngine) set(edit func(*fakeEngine)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	edit(f)
}

// change edits the snapshot and tells the screen.
func (f *fakeEngine) change(edit func(*engine.Snapshot)) {
	f.mu.Lock()
	edit(&f.snap)
	f.mu.Unlock()
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

// commands returns what was asked, without the reports and the chart switch.
func (f *fakeEngine) commands() []engine.Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.sent), func(c engine.Command) bool {
		switch c.(type) {
		case engine.Report, engine.ShowChart:
			return true
		}
		return false
	})
}

func (f *fakeEngine) reports() (texts []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.sent {
		if r, ok := c.(engine.Report); ok {
			texts = append(texts, r.Text)
		}
	}
	return texts
}

// fakeTimings keeps one measurement in memory.
type fakeTimings struct {
	mu     sync.Mutex
	timing store.KeyTiming
	err    error
}

func (f *fakeTimings) KeyTiming(string) (store.KeyTiming, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.timing, f.timing.Gap > 0
}

func (f *fakeTimings) SaveKeyTiming(_ string, timing store.KeyTiming) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.timing = timing
	return f.err
}

// fakeThemes writes down which theme was saved.
type fakeThemes struct {
	mu    sync.Mutex
	saved []string
	takes time.Duration // how long the disk needs
	err   error
}

func (f *fakeThemes) save(name string) error {
	f.mu.Lock()
	takes, err := f.takes, f.err
	f.mu.Unlock()
	time.Sleep(takes)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, name)
	return err
}

func (f *fakeThemes) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.saved)
}

// ---------------------------------------------------------------------------
// Snapshots
// ---------------------------------------------------------------------------

func dec(text string) decimal.Decimal { return decimal.RequireFromString(text) }

func some(text string) decimal.NullDecimal { return decimal.NewNullDecimal(dec(text)) }

// clock is a moment on the day the scenes show.
func clock(hour, minute, second int) time.Time {
	return time.Date(2026, 12, 24, hour, minute, second, 0, market.Lookup("NFO").Location)
}

var sceneTime = clock(11, 2, 31)

func protect(stop, target, trail string) market.Protection {
	var p market.Protection
	for i, offset := range []*market.Offset{&p.Stop, &p.Target, &p.Trail} {
		parsed, err := market.ParseOffset([]string{stop, target, trail}[i])
		if err != nil {
			panic(err)
		}
		*offset = parsed
	}
	return p
}

func option(symbol string) market.Instrument {
	return market.NewInstrument(market.Row{
		Symbol: symbol, Exchange: "NFO", Type: symbol[len(symbol)-2:],
		LotSize: dec("65"), TickSize: dec("0.05"), FreezeQty: dec("1755"),
	})
}

func livePrice(last, bid, ask string) engine.Price {
	return engine.Price{Last: dec(last), Bid: dec(bid), Ask: dec(ask), At: sceneTime, Source: engine.PriceStream}
}

var (
	call24500 = option("NIFTY29DEC2624500CE")
	put24500  = option("NIFTY29DEC2624500PE")
	put24450  = option("NIFTY29DEC2624450PE")
	reliance  = market.NewInstrument(market.Row{Symbol: "RELIANCE", Exchange: "NSE", Type: "EQ", LotSize: dec("1"), TickSize: dec("0.05")})
	niftyIdx  = market.NewInstrument(market.Row{Symbol: "NIFTY", Exchange: "NSE_INDEX", Type: "INDEX", TickSize: dec("0.05")})

	callKey = market.NewKey(call24500.Ref, "NRML")
	putKey  = market.NewKey(put24450.Ref, "NRML")
)

func candles(from string) chart.Series {
	interval, _ := market.ParseInterval("1m")
	series := chart.Series{Interval: interval, Live: true}
	at := dec(from)
	start := clock(9, 15, 0)
	seed := uint64(7)
	step := func(n uint64) decimal.Decimal { // a small walk that is the same every time
		seed = seed*6364136223846793005 + 1442695040888963407
		return decimal.New(int64((seed>>33)%n)*5, -2)
	}
	for i := range 108 {
		open := at
		at = at.Add(step(30)).Sub(dec("0.70"))
		series.Candles = append(series.Candles, market.Candle{
			Start: start.Add(time.Duration(i) * time.Minute),
			Open:  open, Close: at,
			High: decimal.Max(open, at).Add(step(12)), Low: decimal.Min(open, at).Sub(step(12)),
			Volume: decimal.NewNullDecimal(decimal.NewFromInt(int64(i%17)*650 + 1300)),
		})
	}
	return series
}

// optionsScene is the screen of the design: live, scalping on, one position.
func optionsScene() engine.Snapshot {
	rows := []engine.LadderRow{}
	for _, r := range [][3]string{
		{"24200", "327.40", "17.85"},
		{"24250", "284.15", "24.30"},
		{"24300", "243.90", "33.70"},
		{"24350", "206.75", "44.95"},
		{"24400", "172.10", "58.20"},
		{"24450", "140.25", "76.40"},
		{"24500", "112.35", "98.60"},
		{"24550", "88.10", "124.30"},
		{"24600", "67.40", "153.70"},
		{"24650", "50.85", "187.05"},
		{"24700", "37.60", "223.85"},
		{"24750", "27.25", "263.40"},
		{"24800", "19.50", "305.75"},
	} {
		rows = append(rows, engine.LadderRow{Strike: dec(r[0]), Call: dec(r[1]), Put: dec(r[2]), AtMoney: r[0] == "24500", Selected: r[0] == "24500"})
	}
	expiry := call24500.Expiry
	interval, _ := market.ParseInterval("1m")
	return engine.Snapshot{
		At: sceneTime, Broker: "broker1", Mode: trade.ModeLive, ModeAt: sceneTime,
		Activation: engine.Activation{On: true, ChangedAt: clock(11, 0, 2)},
		Feed:       engine.Feed{Status: stream.Connected, Since: clock(9, 14, 58)},
		Setup: engine.Setup{
			Number: 41, Kind: engine.SetupOptions, Name: "NIFTY", Exchange: "NFO", Expiry: expiry, Product: "NRML", Lots: 2,
			Panels: []engine.Panel{
				{Instrument: call24500, Quantity: dec("130"), Price: livePrice("112.35", "112.30", "112.40")},
				{Instrument: put24500, Quantity: dec("130"), Price: livePrice("98.60", "98.55", "98.65")},
			},
			Market: market.MarketOpen,
		},
		Ladder: &engine.Ladder{
			Reference: niftyIdx, ReferencePrice: livePrice("24512.40", "0", "0"), Expiries: []market.Date{expiry},
			Rows: rows, Strike: dec("24500"), FromMoneyKnown: true, Right: market.Call,
		},
		Standard: protect("10", "20", "10"),
		Positions: []engine.Position{
			{
				Key: callKey, Instrument: call24500, Product: "NRML", Mode: trade.ModeLive,
				Quantity: dec("130"), Here: dec("130"), Confirmed: true, ReadAt: sceneTime,
				Entry: dec("108.20"), Price: livePrice("112.35", "112.30", "112.40"),
				PnL: engine.PnL{Points: some("4.15"), Money: some("539.50"), Currency: "INR"},
				Stop: engine.Stop{
					State: engine.StopWorking, Protection: protect("10", "20", "10"),
					StopPrice: dec("102.35"), Target: dec("128.20"), Trail: dec("10"), Trailing: true,
				},
			},
		},
		Selected: callKey,
		Day:      []engine.Money{{Currency: "INR", Amount: dec("1840")}},
		Limit:    engine.Limit{Currency: "INR", Loss: some("0"), Clock: "NFO", Until: time.Date(2026, 12, 25, 0, 0, 0, 0, market.Lookup("NFO").Location)},
		Orders: []engine.Order{
			{
				ID: "1", Purpose: store.PurposeEntry, Instrument: call24500, Product: "NRML", Mode: trade.ModeLive, Side: trade.Buy,
				Quantity: dec("65"), State: engine.OrderFilled, Filled: some("65"), AveragePrice: dec("107.95"), ShownPrice: dec("107.90"),
				Slippage: some("0.05"), PressedAt: clock(11, 0, 41), Latency: 142 * time.Millisecond,
			},
			{
				ID: "2", Purpose: store.PurposeEntry, Instrument: call24500, Product: "NRML", Mode: trade.ModeLive, Side: trade.Buy,
				Quantity: dec("65"), State: engine.OrderFilled, Filled: some("65"), AveragePrice: dec("108.45"), ShownPrice: dec("108.50"),
				Slippage: some("-0.05"), PressedAt: clock(11, 1, 17), Latency: 98 * time.Millisecond,
			},
		},
		Messages: []engine.Message{
			{At: clock(11, 0, 2), Text: "Keyboard scalping is on. LIVE, real orders."},
			{At: clock(11, 1, 52), Text: "The stop moved to 102.35."},
		},
		Chart: &engine.Chart{Instrument: call24500, Interval: interval, Series: candles("111.90")},
		Search: engine.SearchState{Recent: []store.Choice{
			{Ref: market.Ref{Exchange: "NFO", Symbol: "NIFTY"}, Options: true, Expiry: expiry, Product: "NRML"},
			{Ref: reliance.Ref, Product: "MIS"},
			{Ref: market.Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}, Product: "NRML"},
		}},
	}
}

// withCap makes the entries of a scene limit orders, with the limits that belong to its
// prices.
func withCap(s engine.Snapshot, text string) engine.Snapshot {
	limit, err := market.ParseOffset(text)
	if err != nil {
		panic(err)
	}
	s.EntryCap, s.Setup.Panels = limit, slices.Clone(s.Setup.Panels)
	for i := range s.Setup.Panels {
		p := &s.Setup.Panels[i]
		p.BuyLimit, _ = p.Instrument.LimitFrom(p.Price.Ask, limit, true)
		p.SellLimit, _ = p.Instrument.LimitFrom(p.Price.Bid, limit, false)
		held, _ := s.Position(market.NewKey(p.Instrument.Ref, s.Setup.Product))
		p.BuyCloses, p.SellCloses = held.Quantity.IsNegative(), held.Quantity.IsPositive()
		if p.Instrument.Kind == market.KindSpot {
			p.BuyLimit, p.SellLimit, p.NoLimits = decimal.Decimal{}, decimal.Decimal{}, true
		}
	}
	return s
}

// withLoss gives a scene a loss limit of 5000 that is in some state.
func withLoss(s engine.Snapshot, state engine.LimitState, loss string, edits ...func(*engine.Limit)) engine.Snapshot {
	s.Limit.State, s.Limit.Amount, s.Limit.Loss, s.Limit.Traded = state, dec("5000"), some(loss), true
	if state == engine.LimitLocked {
		s.Activation = engine.Activation{Off: engine.OffLossLimit, OffText: "the loss limit of the day is reached", Blocked: "loss limit reached, locked to 25 Dec 00:00"}
	}
	for _, edit := range edits {
		edit(&s.Limit)
	}
	return s
}

func lossAlarm() engine.Alarm {
	return engine.Alarm{
		Kind: engine.AlarmLossLimit, Title: "LOSS LIMIT REACHED", FullScreen: true, Since: clock(11, 2, 21),
		Text: "What you lost in this scalper today has reached your limit. No entry is sent until 25 Dec 00:00. This closes nothing: +130 24500 CE is still open and the loss can grow. " +
			"x closes the selected position, F6 closes every position opened here.",
	}
}

// flatScene is the first scene without its position.
func flatScene() engine.Snapshot {
	s := optionsScene()
	s.Positions, s.Selected = nil, market.Key{}
	return s
}

// limitScene has a cap, no position, and limit entries that ended in every way.
func limitScene() engine.Snapshot {
	s := withCap(flatScene(), "2%")
	order := func(second int, state engine.OrderState, filled decimal.NullDecimal) engine.Order {
		return engine.Order{
			ID: "l", Purpose: store.PurposeEntry, Instrument: call24500, Product: "NRML", Mode: trade.ModeLive, Side: trade.Buy,
			Quantity: dec("130"), Limit: dec("114.60"), State: state, Filled: filled, ShownPrice: dec("112.35"),
			PressedAt: clock(11, 2, second), Latency: 96 * time.Millisecond,
		}
	}
	part := order(3, engine.OrderCancelled, some("65"))
	part.AveragePrice, part.Slippage = dec("112.40"), some("0.05")
	s.Orders = []engine.Order{
		part, order(9, engine.OrderCancelled, some("0")), order(16, engine.OrderCancelled, decimal.NullDecimal{}), order(29, engine.OrderWorking, some("0")),
	}
	s.Messages = []engine.Message{
		{At: clock(11, 2, 5), Text: "BUY 24500 CE: 65 of 130 filled, the rest was cancelled", Warning: true},
		{At: clock(11, 2, 11), Text: "BUY 24500 CE: nothing filled up to 114.60, the order was cancelled", Warning: true},
	}
	return s
}

func limitAlarm() engine.Alarm {
	return engine.Alarm{
		Kind: engine.AlarmNotCancelled, Key: callKey, FullScreen: true, Title: "A LIMIT ORDER COULD NOT BE CANCELLED",
		Text: "The BUY order 1234 of NIFTY29DEC2624500CE can still fill up to 114.60. It is cancelled again every 2 seconds. " +
			"A stop here covers what fills. Cancel it at your broker.",
		Since: clock(11, 2, 24),
	}
}

// offScene is the same with scalping off, in sandbox mode.
func offScene() engine.Snapshot {
	s := optionsScene()
	s.Mode = trade.ModeSandbox
	s.Activation = engine.Activation{Off: engine.OffByTrader, OffText: "turned off by you"}
	s.Positions, s.Orders, s.Selected, s.Day = nil, nil, market.Key{}, nil
	s.Messages = []engine.Message{{At: clock(11, 2, 11), Text: "Keyboard scalping is off."}}
	return s
}

// singleScene is one stock with its order book.
func singleScene() engine.Snapshot {
	s := optionsScene()
	level := func(price, quantity string) trade.Level {
		return trade.Level{Price: dec(price), Quantity: dec(quantity)}
	}
	key := market.NewKey(reliance.Ref, "MIS")
	s.Ladder = nil
	s.Setup = engine.Setup{
		Number: 9, Kind: engine.SetupSingle, Name: "RELIANCE", Exchange: "NSE", Product: "MIS", Lots: 100, Market: market.MarketOpen,
		Panels: []engine.Panel{{
			Instrument: reliance, Quantity: dec("100"), Price: livePrice("1284.55", "1284.50", "1284.60"),
			Bids: []trade.Level{level("1284.50", "812"), level("1284.45", "1450"), level("1284.40", "2075"), level("1284.35", "940"), level("1284.30", "3310")},
			Asks: []trade.Level{level("1284.60", "655"), level("1284.65", "1290"), level("1284.70", "1804"), level("1284.75", "2260"), level("1284.80", "4125")},
		}},
	}
	s.Positions = []engine.Position{{
		Key: key, Instrument: reliance, Product: "MIS", Mode: trade.ModeLive,
		Quantity: dec("-100"), Here: dec("-100"), Confirmed: true, ReadAt: sceneTime,
		Entry: dec("1286.10"), Price: s.Setup.Panels[0].Price,
		PnL:  engine.PnL{Points: some("1.55"), Money: some("155"), Currency: "INR"},
		Stop: engine.Stop{State: engine.StopWorking, Protection: protect("0.5%", "", ""), StopPrice: dec("1292.55")},
	}}
	s.Selected = key
	s.Orders = []engine.Order{{
		ID: "1", Purpose: store.PurposeEntry, Instrument: reliance, Product: "MIS", Mode: trade.ModeLive, Side: trade.Sell,
		Quantity: dec("100"), State: engine.OrderFilled, Filled: some("100"), AveragePrice: dec("1286.10"), ShownPrice: dec("1286.15"),
		Slippage: some("0.05"), PressedAt: clock(11, 0, 41), Latency: 87 * time.Millisecond,
	}}
	s.Chart.Instrument, s.Chart.Series = reliance, candles("1284.10")
	return s
}

// coinScene is a coin with a price of many digits and tiny quantities, beside a
// position in another contract.
func coinScene() engine.Snapshot {
	s := singleScene()
	level := func(price, quantity string) trade.Level {
		return trade.Level{Price: dec(price), Quantity: dec(quantity)}
	}
	coin := market.NewInstrument(market.Row{Symbol: "BTCINR", Exchange: "CRYPTO", Type: "SPOT", LotSize: dec("0.00001"), TickSize: dec("0.1")})
	key := market.NewKey(coin.Ref, "NRML")
	s.Setup.Name, s.Setup.Exchange, s.Setup.Product, s.Setup.Lots = "BTCINR", "CRYPTO", "NRML", 1250
	s.Setup.Panels = []engine.Panel{{
		Instrument: coin, Quantity: dec("0.0125"), Price: livePrice("8512345.6", "8512340.1", "8512351.0"),
		Bids: []trade.Level{level("8512340.1", "0.01425"), level("8512338.0", "1.20011")},
		Asks: []trade.Level{level("8512351.0", "0.00871"), level("8512355.5", "0.35")},
	}}
	s.Positions[0].Mode = trade.ModeLive
	s.Positions = append(s.Positions, engine.Position{
		Key: key, Instrument: coin, Product: "NRML", Mode: trade.ModeLive,
		Quantity: dec("0.01237"), Here: dec("0.01237"), Confirmed: true, ReadAt: sceneTime,
		Entry: dec("8498750.4"), Approximate: true, Price: s.Setup.Panels[0].Price,
		PnL:  engine.PnL{Points: some("13595.2")},
		Stop: engine.Stop{State: engine.StopWorking, Protection: protect("0.5%", "1%", "0.25%"), StopPrice: dec("8491064.7"), Target: dec("8583737.9"), Trailing: true, Trail: dec("21280.8")},
	})
	s.Selected = key
	s.Orders = append(s.Orders, engine.Order{
		ID: "2", Purpose: store.PurposeEntry, Instrument: coin, Product: "NRML", Mode: trade.ModeLive, Side: trade.Buy,
		Quantity: dec("0.0125"), State: engine.OrderFilled, Filled: some("0.0125"), AveragePrice: dec("8498750.4"), ShownPrice: dec("8498640.0"),
		Slippage: some("110.4"), PressedAt: clock(11, 1, 12), Latency: 113 * time.Millisecond,
	})
	s.Chart.Instrument, s.Chart.Series = coin, candles("8512345.6")
	return s
}

// busyScene has everything that can go wrong with orders and positions in it.
func busyScene() engine.Snapshot {
	s := optionsScene()
	s.Positions = append(s.Positions,
		engine.Position{
			Key: putKey, Instrument: put24450, Product: "NRML", Mode: trade.ModeLive,
			Quantity: dec("-195"), Here: dec("-65"), Confirmed: false, ReadAt: clock(11, 2, 19),
			Entry: dec("81.15"), Approximate: true, Price: livePrice("76.40", "76.35", "76.45"),
			PnL:  engine.PnL{Points: some("4.75"), Money: some("926.25"), Currency: "INR"},
			Stop: engine.Stop{State: engine.StopNoPrice, Protection: protect("8", "", ""), StopPrice: dec("89.15")},
		},
		engine.Position{
			Key: market.NewKey(market.Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}, "NRML"),
			Instrument: market.NewInstrument(market.Row{
				Symbol: "BTCUSDFUT", Exchange: "CRYPTO", Type: "PERPFUT", LotSize: dec("0.001"), TickSize: dec("0.5"),
			}),
			Product: "NRML", Mode: trade.ModeSandbox, Quantity: dec("0.015"), Here: dec("0.015"), Confirmed: true, ReadAt: sceneTime,
			Entry: dec("98412.5"), PnL: engine.PnL{Points: some("-212.5")},
			Stop: engine.Stop{State: engine.StopFrozen, Protection: protect("1%", "", ""), StopPrice: dec("97428.5")},
		},
	)
	s.Orders = append(s.Orders,
		engine.Order{
			ID: "3", Purpose: store.PurposeEntry, Instrument: put24500, Mode: trade.ModeLive, Side: trade.Buy, Quantity: dec("130"),
			State: engine.OrderRejected, PressedAt: clock(11, 2, 3), Latency: 1240 * time.Millisecond,
			Reason: "insufficient margin: 12,480.00 needed, 9,310.55 available",
		},
		engine.Order{
			ID: "4", Purpose: store.PurposeHalf, Instrument: call24500, Mode: trade.ModeLive, Side: trade.Sell, Quantity: dec("65"),
			State: engine.OrderUnknown, PressedAt: clock(11, 2, 28),
		},
	)
	s.Alarms = []engine.Alarm{{
		Kind: engine.AlarmNoPrice, Key: putKey, Title: "NO PRICE FOR NIFTY29DEC2624450PE",
		Text: "Its stop cannot work until prices arrive.", Since: clock(11, 2, 14),
	}}
	s.Messages = append(s.Messages, engine.Message{At: clock(11, 2, 3), Text: "Order rejected: insufficient margin.", Warning: true})
	s.Day, s.DayPartial = []engine.Money{{Currency: "INR", Amount: dec("-12430.5")}}, true
	return s
}

// pastStopQuestion has no answer that changes nothing, so neither Enter nor Esc
// gives one.
func pastStopQuestion() engine.Question {
	return engine.Question{
		ID: 8, Kind: engine.AskPastStop, Key: callKey, Mode: trade.ModeLive, Title: "NIFTY29DEC2624500CE is past its stop",
		Text: "The price is 60.00 and the stop is 99.55. It got there while this program was not watching. Close the position now?",
		Choices: []engine.Choice{
			{Answer: engine.AnswerClose, Label: "close it now"},
			{Answer: engine.AnswerKeep, Label: "keep it, the stop works from now on"},
		},
		AskedAt: sceneTime,
	}
}

// samePositionQuestion is about a position that changed while nobody watched.
func samePositionQuestion() engine.Question {
	return engine.Question{
		ID: 9, Kind: engine.AskSamePosition, Key: callKey, Mode: trade.ModeLive, Title: "Is NIFTY29DEC2624500CE still the same position?",
		Text: "Its average price was 112.05 and is now 108.00. It changed while this program was not watching. " +
			"The position may have been closed and opened again, or your broker works the price out anew each day.",
		Choices: []engine.Choice{
			{Answer: engine.AnswerKeep, Label: "the same: keep stop and target as they are"},
			{Answer: engine.AnswerNew, Label: "a new one: set stop and target again, from 108.00"},
		},
		AskedAt: sceneTime,
	}
}

func quitQuestion() engine.Question {
	return engine.Question{
		ID: 7, Kind: engine.AskQuit, Key: callKey, Mode: trade.ModeLive, Title: "QUIT WITH AN OPEN POSITION?",
		Text: "NIFTY29DEC2624500CE +130 has a stop that runs only while this terminal is open. What should happen to it?",
		Choices: []engine.Choice{
			{Answer: engine.AnswerClose, Label: "Close the position now"},
			{Answer: engine.AnswerBrokerStop, Label: "Leave a stop order at the broker"},
			{Answer: engine.AnswerLeave, Label: "Leave it without a stop"},
			{Answer: engine.AnswerStay, Label: "Stay here"},
		},
		Enter: engine.AnswerStay, Esc: engine.AnswerStay, AskedAt: sceneTime,
	}
}

func exitAlarm() engine.Alarm {
	return engine.Alarm{
		Kind: engine.AlarmExitFailed, Key: callKey, FullScreen: true, Title: "NIFTY29DEC2624500CE IS NOT CLOSED",
		Text: "The stop at 102.35 was reached, and three orders to close +130 were rejected: price outside the allowed range. " +
			"It is tried again every 10 seconds. Close it at your broker if you can, or press x to try now.",
		Since: clock(11, 2, 14),
	}
}
