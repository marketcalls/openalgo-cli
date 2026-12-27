package terminal

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/ticket"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// reviewing is a frame with one review that may be sent at once.
func reviewing(width, height int, request ticket.Request, edit func(*ticket.Review)) Frame {
	f := sampleFrame(width, height, false)
	r := &ticket.Review{ID: 3, Request: request, Mode: trade.ModeLive, State: ticket.Ready, ChangedAt: f.Now.Add(-time.Minute)}
	if edit != nil {
		edit(r)
	}
	f.Tickets = &ticket.Snapshot{Seq: 2, Review: r}
	return f
}

func reviewLeg(side trade.Side, ref market.Ref, quantity string) trade.NewOrder {
	return trade.NewOrder{Ref: ref, Product: market.ProductNRML, Side: side, PriceType: trade.PriceMarket, Quantity: dec(quantity), Mode: trade.ModeLive}
}

func reviewBasket(n int) ticket.PlaceBasket {
	var legs []trade.NewOrder
	for i := range n {
		ref := market.Ref{Exchange: "NFO", Symbol: fmt.Sprintf("NIFTY29DEC26%dCE", 24000+50*i)}
		leg := reviewLeg(trade.Sell, ref, "130")
		if i%2 == 0 {
			leg = reviewLeg(trade.Buy, ref, "65")
			leg.PriceType, leg.Price = trade.PriceLimit, dec("101.50")
		}
		legs = append(legs, leg)
	}
	return ticket.PlaceBasket{Legs: legs}
}

// Everything that is sent must be readable, for every kind of request.
func TestReviewShowsTheRequest(t *testing.T) {
	order := trade.NewOrder{Ref: sampleCall, Product: market.ProductNRML, Side: trade.Buy, PriceType: trade.PriceStopLimit, Quantity: dec("130"), Price: dec("101.50"), Trigger: dec("101"), Disclosed: dec("65")}
	row := trade.OrderRow{Order: trade.Order{
		ID: "26122400011", Ref: sampleCall, Product: market.ProductNRML, Side: trade.Sell, PriceType: trade.PriceLimit, Status: trade.OrderOpen, Quantity: dec("195"), Filled: null("65"),
	}, Price: dec("99.50")}
	standing := trade.NewGTT{
		Ref: sampleStock, Kind: trade.GTTPair, Product: market.ProductCNC, Side: trade.Sell, Quantity: dec("40"), PriceType: trade.PriceLimit,
		Below: trade.GTTTrigger{Trigger: dec("1400"), Limit: dec("1399")}, Above: trade.GTTTrigger{Trigger: dec("1600"), Limit: dec("1601")},
	}
	waiting := trade.GTT{ID: "7001", Ref: sampleStock, Triggers: []decimal.Decimal{dec("1400")}, Legs: []trade.GTTLeg{{Side: trade.Buy, Quantity: dec("40"), Price: dec("1401"), PriceType: trade.PriceLimit}}}
	pair := trade.GTT{ID: "7002", Ref: sampleStock, Kind: trade.GTTPair, Triggers: []decimal.Decimal{dec("1390"), dec("1610")}, Legs: []trade.GTTLeg{
		{Side: trade.Sell, Quantity: dec("65"), Price: dec("1389"), PriceType: trade.PriceLimit}, {Side: trade.Sell, Quantity: dec("65"), Price: dec("1609"), PriceType: trade.PriceLimit},
	}}
	strategy := trade.Strategy{ID: 7, Name: "Morning straddle", Underlying: "NIFTY", EntryTime: "09:20", ExitTime: "15:10"}

	for _, test := range []struct {
		name    string
		request ticket.Request
		want    []string
	}{
		{"place", ticket.Place{Order: order}, []string{
			"LIVE   real orders with real money", "Send this order?", "BUY   130  NIFTY29DEC2624500CE", "at the trigger 101.00 it becomes a LIMIT at 101.50",
			"2 lots of 65   NFO   NRML", "shows 65 of it to the market", "now 101.50   bid 101.45   ask 101.55", "enter send, LIVE",
		}},
		{"split", ticket.PlaceSplit{Order: func() trade.NewOrder { o := order; o.Quantity, o.Disclosed = dec("4000"), decimal.Zero; return o }(), Piece: dec("1755")}, []string{
			"in pieces?", "in 3 orders: 2 of 1,755 and 1 of 490",
		}},
		{"basket", reviewBasket(2), []string{"these 2 orders", " 1  BUY   65  NIFTY29DEC2624000CE", " 2  SELL  130  NIFTY29DEC2624050CE", "MARKET, at the price it gets"}},
		{"modify", ticket.Modify{Was: row, Order: order}, []string{"Change this order?", "it was 195, LIMIT at 99.50", "order number 26122400011"}},
		{"cancel", ticket.Cancel{Order: row}, []string{"Cancel this order?", "SELL  195  NIFTY29DEC2624500CE", "LIMIT at 99.50", "filled so far 65", "order number 26122400011", "enter cancel the order, LIVE"}},
		{"close", ticket.Close{Position: trade.Position{Ref: sampleCall, Product: market.ProductNRML, Quantity: null("-130")}}, []string{
			"Close this whole position?", "BUY  ALL  NIFTY29DEC2624500CE", "The position is -130 now", "sends its opposite",
		}},
		{"standing", ticket.PlaceGTT{Order: standing}, []string{
			"SELL  40  ABC", "when the price falls to 1,400.00: LIMIT at 1,399.00", "when the price rises to 1,600.00: LIMIT at 1,601.00", "NSE   CNC",
		}},
		{"change standing", ticket.ModifyGTT{Was: waiting, Order: standing}, []string{
			"Change this standing order?", "it was 40 at the trigger 1,400.00: LIMIT at 1,401.00", "order number 7001",
		}},
		{"change a standing pair", ticket.ModifyGTT{Was: pair, Order: standing}, []string{
			"it was 65 at the trigger 1,390.00: LIMIT at 1,389.00", "and 65 at the trigger 1,610.00: LIMIT at 1,609.00",
		}},
		{"cancel standing", ticket.CancelGTT{Was: waiting}, []string{"Cancel this standing order?", "at the trigger 1,400.00: BUY 40, LIMIT at 1,401.00", "order number 7001"}},
		{"start", ticket.StartStrategy{Strategy: strategy, Mode: trade.RunSandbox}, []string{
			"SANDBOX   sandbox mode, no real order is sent", "The mode of OpenAlgo does not change it", "Morning straddle", "from 09:20 to 15:10", "as a SANDBOX run", "enter start, SANDBOX",
		}},
		{"stop", ticket.StopStrategy{Strategy: strategy, Run: trade.StrategyRun{ID: 42, Mode: trade.RunLive}}, []string{"LIVE   real orders", "Run 42, a LIVE run", "enter stop, LIVE"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, width := range []int{74, 60, 40} {
				h := newHand(t, &reviewPanel{}, reviewing(width, 24, test.request, nil))
				words := strings.Join(strings.Fields(h.view()), " ")
				for _, want := range test.want {
					want = strings.Join(strings.Fields(want), " ")
					if width == 40 && (strings.HasPrefix(want, "enter") || strings.Contains(want, "mode")) {
						continue // the first and the last line are cut there
					}
					if !strings.Contains(words, want) {
						t.Errorf("at %d cells %q is missing in\n%s", width, want, h.view())
					}
				}
				if strings.Contains(h.view(), "…") && width >= 60 {
					t.Errorf("something is cut at %d cells:\n%s", width, h.view())
				}
			}
		})
	}
}

// What a standing MARKET order becomes at its trigger depends on the broker, so the review
// promises no price, and what may happen has to be accepted.
func TestReviewOfAStandingMarketOrder(t *testing.T) {
	order := trade.NewGTT{
		Ref: sampleStock, Kind: trade.GTTSingle, Product: market.ProductCNC, Side: trade.Sell, Quantity: dec("40"), PriceType: trade.PriceMarket,
		Below: trade.GTTTrigger{Trigger: dec("1400")},
	}
	was := trade.GTT{ID: "7001", Ref: sampleStock, Kind: trade.GTTSingle, Triggers: []decimal.Decimal{dec("1390")}, Legs: []trade.GTTLeg{{Side: trade.Sell, Quantity: dec("40"), PriceType: trade.PriceMarket}}}
	for name, test := range map[string]struct {
		request ticket.Request
		want    string
	}{
		"place":  {ticket.PlaceGTT{Order: order}, "when the price falls to 1,400.00: MARKET"},
		"change": {ticket.ModifyGTT{Was: was, Order: order}, "when the price falls to 1,400.00: MARKET"},
		"cancel": {ticket.CancelGTT{Was: was}, "at the trigger 1,390.00: SELL 40, MARKET"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHand(t, &reviewPanel{}, reviewing(74, 24, test.request, nil))
			wants(t, h.view(), test.want)
			lacks(t, h.view(), "at the price it gets")
		})
	}
}

// Every reason not to send is told, and nothing is sent while there is one.
func TestReviewIsReady(t *testing.T) {
	place := ticket.Place{Order: reviewLeg(trade.Buy, sampleCall, "130")}
	accept := ticket.Warning{Kind: ticket.WarnUnknownBefore, Level: ticket.LevelMustAccept, Text: "An earlier order has no certain outcome."}
	for _, test := range []struct {
		name string
		edit func(*Frame, *ticket.Review)
		why  string
	}{
		{"ready", func(*Frame, *ticket.Review) {}, ""},
		{"being checked", func(_ *Frame, r *ticket.Review) { r.State = ticket.Checking }, "still being checked"},
		{"blocked", func(_ *Frame, r *ticket.Review) { r.State = ticket.Blocked }, "cannot be sent"},
		{"just opened", func(f *Frame, r *ticket.Review) { r.ChangedAt = f.Now.Add(-299 * time.Millisecond) }, "read the order first"},
		{"open long enough", func(f *Frame, r *ticket.Review) { r.ChangedAt = f.Now.Add(-ticket.GuardTime) }, ""},
		{"the mode changed", func(f *Frame, _ *ticket.Review) { f.Desk.Server.Mode = trade.ModeSandbox }, "changed its mode"},
		{"the mode is not known any more", func(f *Frame, _ *ticket.Review) { f.Desk.Server.Mode = trade.ModeUnknown }, "not known"},
		{"the mode was never known", func(f *Frame, r *ticket.Review) { f.Desk.Server.Mode, r.Mode = trade.ModeUnknown, trade.ModeUnknown }, "not known"},
		{"a warning to accept", func(_ *Frame, r *ticket.Review) { r.Warnings = []ticket.Warning{accept} }, "press y first"},
		{"an accepted warning", func(_ *Frame, r *ticket.Review) {
			accepted := accept
			accepted.Accepted = true
			r.Warnings = []ticket.Warning{accepted}
		}, ""},
		{"a warning to read", func(_ *Frame, r *ticket.Review) {
			r.Warnings = []ticket.Warning{{Kind: ticket.WarnClosed, Level: ticket.LevelWarning, Text: "The market is closed."}}
		}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := reviewing(74, 20, place, nil)
			test.edit(&f, f.Tickets.Review)
			h := newHand(t, &reviewPanel{}, f)
			why := h.press("enter")
			sent := strings.Contains(strings.Join(h.called(), "\n"), confirmCall)
			if !strings.Contains(why, test.why) || (why == "") != (test.why == "") {
				t.Errorf("enter says %q, want %q", why, test.why)
			}
			if sent != (test.why == "") {
				t.Errorf("sent: %t", sent)
			}
			if test.why != "" {
				wants(t, strings.ToLower(h.view()), strings.ToLower(test.why))
			}
		})
	}
}

func TestReviewOfAnotherOrderStartsAnew(t *testing.T) {
	h := newHand(t, &reviewPanel{}, reviewing(74, 14, reviewBasket(6), nil))
	h.keys("pgdown", "pgdown", "pgdown", "pgdown")
	h.f.Tickets.Review.ID++
	if why := h.press("enter"); !strings.Contains(why, "scroll down") {
		t.Errorf("a review that was not read can be sent: %q", why)
	}
	if h.press("enter"); !strings.Contains(h.view(), " 1  BUY") {
		t.Errorf("the next review does not begin at its first line:\n%s", h.view())
	}
}

// With more legs than fit, every one of them must have been on screen.
func TestReviewIsReadToItsEnd(t *testing.T) {
	h := newHand(t, &reviewPanel{}, reviewing(74, 20, reviewBasket(20), func(r *ticket.Review) {
		r.Warnings = []ticket.Warning{{Kind: ticket.WarnUnknownBefore, Level: ticket.LevelMustAccept, Text: "Read me."}}
	}))
	wants(t, h.view(), "more lines: down")
	if why := h.press("y"); why == "" {
		t.Error("a warning that was never on screen was accepted")
	}
	seen := map[int]bool{}
	for range 200 {
		for i := range 20 {
			if strings.Contains(h.view(), fmt.Sprintf("NIFTY29DEC26%dCE", 24000+50*i)) {
				seen[i] = true
			}
		}
		if why := h.press("enter"); !strings.Contains(why, "scroll down") {
			break
		}
		h.keys("down")
	}
	if len(seen) != 20 {
		t.Errorf("enter works after %d of 20 legs", len(seen))
	}
	if why := h.press("enter"); !strings.Contains(why, "press y") {
		t.Errorf("enter: %q", why)
	}
	h.called()
	h.keys("y")
	if calls := h.called(); len(calls) != 1 || calls[0] != "tickets.accept 3 unknown_before" {
		t.Errorf("y calls %q", calls)
	}
}

func TestReviewSends(t *testing.T) {
	f := reviewing(74, 20, ticket.Place{Order: reviewLeg(trade.Buy, sampleCall, "130")}, nil)
	h := newHand(t, &reviewPanel{}, f)
	h.keys("enter")
	if calls := h.called(); len(calls) != 3 || calls[0] != confirmCall+" 3" || calls[1] != "close" {
		t.Errorf("enter calls %q", calls)
	}

	h.host.confirmed = errors.New("another window on this computer trades this account")
	h.keys("enter")
	if calls := h.called(); len(calls) != 2 || !strings.Contains(calls[1], "Another window") {
		t.Errorf("a refusal: %q", calls)
	}
}

func TestReviewCost(t *testing.T) {
	place := ticket.Place{Order: reviewLeg(trade.Buy, sampleCall, "130")}
	for _, test := range []struct {
		name string
		edit func(*ticket.Review)
		want []string
	}{
		{"known", func(r *ticket.Review) {
			r.Cost = ticket.Cost{
				Value: []ticket.Value{{Currency: "INR", Buy: dec("1319500"), Sell: dec("500")}}, Margin: trade.Margin{Required: null("1319500")},
				Charges: trade.Charges{Total: null("42.1")}, Available: null("215300.5"),
			}
		}, []string{"Buys for 13,19,500.00 INR", "Sells for 500.00 INR", "Margin 13,19,500.00 available 215,300.50", "Charges about 42.10, estimated from the plan saved in OpenAlgo"}},
		{"in sandbox mode", func(r *ticket.Review) { r.Mode, r.Cost.Margin.Required = trade.ModeSandbox, null("5") }, []string{"Margin 5.00 at the live broker"}},
		{"on its way", func(r *ticket.Review) { r.Cost.Busy = true }, []string{"Value not known", "Margin being asked for", "Charges being asked for"}},
		{"not known", func(r *ticket.Review) { r.Cost.MarginProblem = "no margin here" }, []string{"Margin not known: no margin here", "Charges not known"}},
		{"of closing a position", func(r *ticket.Review) {
			r.Request = ticket.Close{Position: trade.Position{Ref: sampleCall, Product: market.ProductNRML, Quantity: null("130")}}
			r.Cost = ticket.Cost{Value: []ticket.Value{{Currency: "INR", Sell: dec("13195")}}, Charges: trade.Charges{Total: null("42.1")}}
		}, []string{"Sells for 13,195.00 INR", "Charges about 42.10"}},
		{"a currency that is not known", func(r *ticket.Review) { r.Cost.Value = []ticket.Value{{Buy: dec("5")}} }, []string{"5.00 (currency not known)"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHand(t, &reviewPanel{}, reviewing(74, 20, place, test.edit))
			wants(t, strings.Join(strings.Fields(h.view()), " "), test.want...)
		})
	}
}

// While the privacy switch is on the new order stays readable, and the account
// does not.
func TestReviewInPrivate(t *testing.T) {
	row := trade.OrderRow{Order: trade.Order{ID: "secret-order", Ref: sampleCall, Side: trade.Sell, PriceType: trade.PriceLimit, Quantity: secretAmount, Filled: secretNull}, Price: dec("99.50")}
	standing := trade.GTT{ID: "secret-order", Ref: sampleCall, Triggers: []decimal.Decimal{dec("90")}, Legs: []trade.GTTLeg{{Side: trade.Sell, PriceType: trade.PriceLimit, Quantity: secretAmount, Price: dec("89")}}}
	for name, test := range map[string]struct {
		request ticket.Request
		want    []string
	}{
		"place":           {ticket.Place{Order: reviewLeg(trade.Buy, sampleCall, "130")}, []string{"BUY   130  NIFTY29DEC2624500CE", "available ***"}},
		"modify":          {ticket.Modify{Was: row, Order: reviewLeg(trade.Sell, sampleCall, "130")}, []string{"SELL  130", "it was ***", "order number ***"}},
		"cancel":          {ticket.Cancel{Order: row}, []string{"SELL  ***  NIFTY29DEC2624500CE", "order number ***"}},
		"change standing": {ticket.ModifyGTT{Was: standing, Order: trade.NewGTT{Ref: sampleCall, Quantity: dec("130")}}, []string{"it was *** at the trigger 90.00: LIMIT at 89.00", "order number ***"}},
		"close":           {ticket.Close{Position: trade.Position{Ref: sampleCall, Quantity: secretNull}}, []string{"CLOSE  NIFTY29DEC2624500CE", "whatever its size"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := reviewing(74, 24, test.request, func(r *ticket.Review) { r.Cost.Available = secretNull })
			f.Private = true
			h := newHand(t, &reviewPanel{}, f)
			wants(t, h.view(), test.want...)
			lacks(t, h.view(), secrets...)
		})
	}
}

func TestReviewGolden(t *testing.T) {
	goldens(t, "review", PanelReview, func(_ Panel, f Frame) Frame {
		f.Tickets.Review.Warnings = f.Tickets.Review.Warnings[1:]
		f.Tickets.Review.Cost.Available, f.Tickets.Review.Cost.Charges.Total = null("215300.50"), null("42.10")
		f.Now = f.Now.Add(time.Second)
		return f
	})
	goldens(t, "review-sandbox-basket", PanelReview, func(_ Panel, f Frame) Frame {
		f.Desk.Server.Mode = trade.ModeSandbox
		f.Tickets.Review = &ticket.Review{ID: 3, Request: reviewBasket(3), Mode: trade.ModeSandbox, State: ticket.Checking, Cost: ticket.Cost{Busy: true}}
		return f
	})
	goldens(t, "review-must-accept", PanelReview, func(_ Panel, f Frame) Frame {
		f = reviewing(f.Width, f.Height, ticket.Close{Position: trade.Position{Ref: sampleCoin, Product: market.ProductNRML, Quantity: null("-5")}}, func(r *ticket.Review) {
			r.Warnings = []ticket.Warning{
				{Kind: ticket.WarnUnknownBefore, Level: ticket.LevelMustAccept, Text: "An earlier order for the same contract and side has no certain outcome yet. Sending again can double it."},
				{Kind: ticket.WarnClosed, Level: ticket.LevelWarning, Text: "The market is closed. The order may be refused."},
			}
		})
		return f
	})
}

// What is hidden still says that there is something to know.
func TestReviewSaysThatSomethingIsHidden(t *testing.T) {
	f := sampleFrame(74, 20, false)
	f.Tickets.Review.Warnings = []ticket.Warning{{Kind: ticket.WarnFunds, Level: ticket.LevelWarning, Text: "It needs 7,531.75 more.", Private: true, Hidden: "It needs more money than there is."}}
	f.Tickets.Review.Problems = []ticket.Problem{{Text: "You hold only 7,531.", Private: true}}
	wants(t, newHand(t, &reviewPanel{}, f).view(), "7,531.75 more", "only 7,531")
	f.Private = true
	view := ansi.Strip((&reviewPanel{}).View(f)) // as careless as the desk could be
	wants(t, view, "It needs more money than there is.", desk.Hidden)
	lacks(t, view, "7,531.75 more", "only 7,531")
}

// A coin is owned and has no position, so the review does not speak of one.
func TestReviewOfSellingACoin(t *testing.T) {
	f := sampleFrame(74, 20, false)
	coin := f.Desk.Instruments[sampleCoin]
	coin.Kind = market.KindSpot
	f.Desk.Instruments[sampleCoin] = coin
	f.Tickets.Review.Request = ticket.Close{Position: trade.Position{Ref: sampleCoin, Product: market.ProductNRML, Quantity: null("2")}}
	wants(t, newHand(t, &reviewPanel{}, f).view(), "Sell all of this coin?", "SELL  ALL  BTCUSDFUT")
}
