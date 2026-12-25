package trade

import (
	"reflect"
	"testing"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
)

func levelTexts(levels []Level) []string {
	out := []string{}
	for _, l := range levels {
		out = append(out, l.Price.String()+" x "+l.Quantity.String())
	}
	return out
}

func TestQuote(t *testing.T) {
	c, server := newStub(t, only("/quotes", says(200, `{"data":{"ask":100.6,"bid":0,"high":110,"low":90,"ltp":100.55,"oi":0,"open":99,"prev_close":98,"volume":123450},"status":"success"}`)))
	got, err := c.Quote(t.Context(), nifty)
	if err != nil || got.Ref != nifty || !got.Last.Equal(dec("100.55")) || !got.Bid.IsZero() || !got.Ask.Equal(dec("100.6")) ||
		!got.Volume.Decimal.Equal(dec("123450")) || got.At.IsZero() {
		t.Errorf("got %+v, %v", got, err)
	}
	if body := server.requests[0].body; body["symbol"] != nifty.Symbol || body["exchange"] != nifty.Exchange {
		t.Errorf("asked for %v", body)
	}
	c, _ = newStub(t, only("/quotes", says(200, `{"data":null,"status":"success"}`)))
	if _, err := c.Quote(t.Context(), nifty); FailureOf(err) != FailureBadReply {
		t.Errorf("a reply without data: got %v", err)
	}
}

func TestQuotes(t *testing.T) {
	ref := func(symbol string) market.Ref { return market.Ref{Exchange: "NFO", Symbol: symbol} }
	c, server := newStub(t, only("/multiquotes", says(200, `{"results":[
		{"symbol":"A","exchange":"NFO","data":{"ltp":10.5,"bid":10.4,"ask":10.6,"volume":7}},
		{"symbol":"B","exchange":"NFO","ltp":"20.5","volume":null},
		{"symbol":"C","exchange":"NFO","error":"not found"},
		{"symbol":"D","exchange":"NFO","data":{"ltp":0,"bid":0,"ask":0}},
		{"symbol":"E","exchange":"NFO","data":{"ltp":0,"bid":5,"ask":NaN}},
		{"symbol":"F","exchange":"NFO","data":null},
		"broken"
	],"status":"success"}`)))
	got, err := c.Quotes(t.Context(), []market.Ref{ref("A"), ref("B")})
	if err != nil || len(got) != 3 {
		t.Fatalf("got %v, %v", got, err)
	}
	if a := got[ref("A")]; !a.Last.Equal(dec("10.5")) || !a.Volume.Valid {
		t.Errorf("A: %+v", a)
	}
	if b := got[ref("B")]; !b.Last.Equal(dec("20.5")) || b.Volume.Valid {
		t.Errorf("B: %+v", b)
	}
	if e := got[ref("E")]; !e.Last.IsZero() || !e.Bid.Equal(dec("5")) || !e.Ask.IsZero() {
		t.Errorf("E: %+v", e)
	}
	if asked := server.requests[0].body["symbols"].([]any); len(asked) != 2 {
		t.Errorf("asked for %v", asked)
	}
}

func TestDepth(t *testing.T) {
	c, _ := newStub(t, only("/depth", says(200, `{"data":{"asks":[{"price":100.7,"quantity":65},{"price":100.6,"quantity":130},{"price":0,"quantity":0}],
		"bids":[{"price":100.4,"quantity":65},{"price":"100.5","quantity":"195"},{"price":0.0,"quantity":0},{"price":null,"quantity":5}],"ltp":100.55},"status":"success"}`)))
	got, err := c.Depth(t.Context(), nifty)
	if err != nil || !got.Last.Equal(dec("100.55")) || got.Ref != nifty || got.At.IsZero() {
		t.Fatalf("got %+v, %v", got, err)
	}
	if bids := levelTexts(got.Bids); !reflect.DeepEqual(bids, []string{"100.5 x 195", "100.4 x 65"}) {
		t.Errorf("bids %v", bids)
	}
	if asks := levelTexts(got.Asks); !reflect.DeepEqual(asks, []string{"100.6 x 130", "100.7 x 65"}) {
		t.Errorf("asks %v", asks)
	}
}

func TestHistory(t *testing.T) {
	c, server := newStub(t, only("/history", says(200, `{"data":[
		{"close":101,"high":102,"low":99,"open":100,"oi":0,"timestamp":1798083960,"volume":500},
		{"close":100,"high":101,"low":98,"open":99,"timestamp":1798083900000,"volume":NaN},
		{"close":100,"high":101,"low":98,"open":99,"timestamp":"2026-12-24 09:17:00","volume":0},
		{"close":100,"high":101,"low":98,"open":99,"timestamp":"2026-12-24T09:18:00+05:30"},
		{"close":100,"high":101,"low":98,"open":99,"timestamp":"2026-12-24"},
		{"close":NaN,"high":101,"low":98,"open":99,"timestamp":1798084200},
		{"close":100,"high":101,"low":0,"open":99,"timestamp":1798084200},
		{"close":100,"high":101,"low":98,"open":99,"timestamp":"later"},
		{"close":100,"high":101,"low":98,"open":99},
		7
	],"status":"success"}`)))
	minute, _ := market.ParseInterval("1m")
	got, err := c.History(t.Context(), HistoryRequest{
		Ref: nifty, Interval: minute,
		From: market.Date{Year: 2026, Month: time.December, Day: 22}, To: market.Date{Year: 2026, Month: time.December, Day: 24},
	})
	if err != nil {
		t.Fatal(err)
	}
	starts := []string{}
	for _, candle := range got {
		starts = append(starts, candle.Start.UTC().Format(time.DateTime))
	}
	want := []string{"2026-12-24 03:46:00", "2026-12-24 03:45:00", "2026-12-24 03:47:00", "2026-12-24 03:48:00", "2026-12-23 18:30:00"}
	if !reflect.DeepEqual(starts, want) {
		t.Fatalf("got candles at %v, want %v", starts, want)
	}
	first := got[0]
	if !first.Open.Equal(dec("100")) || !first.High.Equal(dec("102")) || !first.Low.Equal(dec("99")) || !first.Close.Equal(dec("101")) || !first.Volume.Decimal.Equal(dec("500")) {
		t.Errorf("got %+v", first)
	}
	if got[1].Volume.Valid || !got[2].Volume.Valid || got[3].Volume.Valid {
		t.Error("unknown volume and no volume were mixed up")
	}
	body := server.requests[0].body
	if body["interval"] != "1m" || body["start_date"] != "2026-12-22" || body["end_date"] != "2026-12-24" {
		t.Errorf("asked for %v", body)
	}
}

func TestIntervals(t *testing.T) {
	c, _ := newStub(t, only("/intervals", says(200, `{"data":{"days":["D"],"hours":["1h","2h"],"minutes":["10m","1m","60m","odd"],"months":["M"],"seconds":["5s"],"weeks":["W"]},"status":"success"}`)))
	got, err := c.Intervals(t.Context())
	codes := []string{}
	for _, interval := range got {
		codes = append(codes, interval.Code)
	}
	if want := []string{"5s", "1m", "10m", "1h", "60m", "2h", "D", "W", "M"}; err != nil || !reflect.DeepEqual(codes, want) {
		t.Errorf("got %v, %v; want %v", codes, err, want)
	}
	c, _ = newStub(t, only("/intervals", says(200, `{"data":{"days":[],"minutes":[]},"status":"success"}`)))
	if got, err := c.Intervals(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("no intervals is a good answer: %v, %v", got, err)
	}
}

func TestExpiries(t *testing.T) {
	c, server := newStub(t, only("/expiry", says(200, `{"data":["31-DEC-26","29-DEC-26","05-JAN-27","29-DEC-26","soon"],"message":"Found 4 expiry dates","status":"success"}`)))
	underlying := market.Ref{Exchange: "NFO", Symbol: "NIFTY"}
	got, err := c.Expiries(t.Context(), underlying, market.KindOption)
	dates := []string{}
	for _, date := range got {
		dates = append(dates, date.Compact())
	}
	if want := []string{"29DEC26", "31DEC26", "05JAN27"}; err != nil || !reflect.DeepEqual(dates, want) {
		t.Errorf("got %v, %v; want %v", dates, err, want)
	}
	_, _ = c.Expiries(t.Context(), underlying, market.KindFuture)
	if a, b := server.requests[0].body["instrumenttype"], server.requests[1].body["instrumenttype"]; a != "options" || b != "futures" {
		t.Errorf("asked for %v and %v", a, b)
	}
}

func TestOptionChain(t *testing.T) {
	c, server := newStub(t, only("/optionchain", says(200, `{"status":"success","underlying":"NIFTY","underlying_symbol":"NIFTY","underlying_exchange":"NSE_INDEX","underlying_ltp":24512.35,
		"expiry_date":"29DEC26","atm_strike":24500.0,"chain":[
		{"strike":24550.0,"ce":{"symbol":"NIFTY29DEC2624550CE","label":"OTM1","ltp":80.5,"bid":80.4,"ask":80.6,"lotsize":65,"tick_size":0.05},"pe":null},
		{"strike":24500.0,"ce":{"symbol":"NIFTY29DEC2624500CE","label":"ATM","ltp":100.5,"bid":0,"ask":100.6,"lotsize":65,"tick_size":0.05},
		 "pe":{"symbol":"NIFTY29DEC2624500PE","label":"ATM","ltp":0,"bid":0,"ask":0,"lotsize":null,"tick_size":0.05}},
		{"strike":0,"ce":null,"pe":null}]}`)))
	expiry := market.Date{Year: 2026, Month: time.December, Day: 29}
	got, err := c.OptionChain(t.Context(), ChainRequest{Underlying: "NIFTY", Exchange: "NFO", Expiry: expiry, Strikes: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got.Underlying != "NIFTY" || got.Expiry != expiry || got.Reference != (market.Ref{Exchange: "NSE_INDEX", Symbol: "NIFTY"}) || !got.ReferencePrice.Equal(dec("24512.35")) {
		t.Errorf("got %+v", got)
	}
	if len(got.Rows) != 2 || !got.Rows[0].Strike.Equal(dec("24500")) || got.Rows[1].Put != nil {
		t.Fatalf("got %+v", got.Rows)
	}
	call, put := got.Rows[0].Call, got.Rows[0].Put
	in := call.Instrument
	if in.Ref != nifty || in.Kind != market.KindOption || in.Right != market.Call || !in.LotSize.Equal(dec("65")) || !in.TickSize.Equal(dec("0.05")) ||
		in.Expiry != expiry || !in.FreezeQty.IsZero() || !call.Last.Equal(dec("100.5")) || !call.Bid.IsZero() || !call.Ask.Equal(dec("100.6")) {
		t.Errorf("call: %+v", call)
	}
	if put.Instrument.Right != market.Put || !put.Last.IsZero() || !put.Instrument.LotSize.IsZero() {
		t.Errorf("put: %+v", put)
	}
	body := server.requests[0].body
	if body["underlying"] != "NIFTY" || body["exchange"] != "NFO" || body["expiry_date"] != "29DEC26" || body["strike_count"].(interface{ String() string }).String() != "10" {
		t.Errorf("asked for %v", body)
	}
	_, _ = c.OptionChain(t.Context(), ChainRequest{Underlying: "NIFTY", Exchange: "NFO", Expiry: expiry})
	if _, there := server.requests[1].body["strike_count"]; there {
		t.Error("all strikes means that no count is sent")
	}
}

const symbolRow = `{"symbol":"NIFTY29DEC2624500CE","brsymbol":"X","name":"NIFTY","exchange":"NFO","brexchange":"NFO","token":"1","expiry":"29-DEC-26","strike":24500.0,"lotsize":65,"instrumenttype":"CE","tick_size":0.05,"freeze_qty":1800}`

func TestSearch(t *testing.T) {
	c, server := newStub(t, only("/search", says(200, `{"data":[`+symbolRow+`,
		{"symbol":"BTCUSDFUT","exchange":"CRYPTO","expiry":"","strike":null,"lotsize":0.001,"instrumenttype":"PERPFUT","tick_size":0.5,"freeze_qty":0},
		{"symbol":"","exchange":"NSE"}, 5],"message":"Found 2 matching symbols","status":"success"}`)))
	got, err := c.Search(t.Context(), "nifty", "")
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, %v", got, err)
	}
	if got[0].Ref != nifty || !got[0].FreezeQty.Equal(dec("1800")) || got[1].Kind != market.KindPerpetual || !got[1].LotSize.Equal(dec("0.001")) {
		t.Errorf("got %+v", got)
	}
	if _, there := server.requests[0].body["exchange"]; there {
		t.Error("every exchange means that none is sent")
	}
	_, _ = c.Search(t.Context(), "nifty", "NFO")
	if server.requests[1].body["exchange"] != "NFO" {
		t.Error("the exchange was not sent")
	}
	c, _ = newStub(t, only("/search", says(200, `{"data":[],"message":"No matching symbols found","status":"success"}`)))
	if got, err := c.Search(t.Context(), "zzz", ""); err != nil || len(got) != 0 {
		t.Errorf("nothing found is a good answer: %v, %v", got, err)
	}
}

func TestInstrument(t *testing.T) {
	c, _ := newStub(t, only("/symbol", says(200, `{"data":`+symbolRow+`,"status":"success"}`)))
	got, err := c.Instrument(t.Context(), nifty)
	if err != nil || got.Ref != nifty || !got.LotSize.Equal(dec("65")) || !got.FreezeQty.Equal(dec("1800")) {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := c.Instrument(t.Context(), perpetual); FailureOf(err) != FailureBadReply {
		t.Errorf("details of another contract were accepted: %v", err)
	}
	c, _ = newStub(t, only("/symbol", says(404, `{"message":"Symbol X not found in exchange NFO","status":"error"}`)))
	if _, err := c.Instrument(t.Context(), nifty); FailureOf(err) != FailureNotFound {
		t.Errorf("got %v", err)
	}
}

func TestTimings(t *testing.T) {
	c, server := newStub(t, only("/market/timings", says(200, `{"data":[
		{"end_time":1798106400000,"exchange":"NSE","start_time":1798083900000},
		{"end_time":null,"exchange":"BSE","start_time":1798083900000},
		{"end_time":1798083900000,"exchange":"NFO","start_time":1798106400000}],"status":"success"}`)))
	got, err := c.Timings(t.Context(), market.Date{Year: 2026, Month: time.December, Day: 24})
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	if s := got[0]; s.Exchange != "NSE" || s.Open.UnixMilli() != 1798083900000 || s.Close.UnixMilli() != 1798106400000 {
		t.Errorf("got %+v", s)
	}
	if server.requests[0].body["date"] != "2026-12-24" {
		t.Errorf("asked for %v", server.requests[0].body["date"])
	}
}
