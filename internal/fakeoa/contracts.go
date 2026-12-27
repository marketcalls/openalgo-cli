package fakeoa

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

// Contract is one instrument the server knows.
type Contract struct {
	// Row holds what the server reports about it.
	market.Row
	// Start is its price when the server starts, or zero for none.
	Start decimal.Decimal
	// OpenInterest is what its quotes report.
	OpenInterest decimal.Decimal
	// Multiplier is reported in position rows, in the field called lot_size.
	Multiplier decimal.Decimal
	// ReportedProduct is the product of its position rows when the broker keeps
	// one position per symbol and does not report the one of the order.
	ReportedProduct market.Product
	// Fee is the part of a coin that the broker keeps when it is bought.
	Fee decimal.Decimal
}

func (c Contract) ref() market.Ref { return market.Ref{Exchange: c.Exchange, Symbol: c.Symbol} }

// around returns prices one tick apart around a last price.
func (c Contract) around(last decimal.Decimal) Price {
	price := Price{Last: last}
	if last.IsPositive() {
		price.Bid, price.Ask = decimal.Max(last.Sub(c.TickSize), decimal.Zero), last.Add(c.TickSize)
	}
	return price
}

// Some of the instruments in Contracts, to write tests with.
var (
	Index     = market.Ref{Exchange: "NSE_INDEX", Symbol: "NIFTY"}
	Future    = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC26FUT"}
	Call      = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500CE"}
	Put       = market.Ref{Exchange: "NFO", Symbol: "NIFTY29DEC2624500PE"}
	Stock     = market.Ref{Exchange: "NSE", Symbol: "ABC"}
	Perpetual = market.Ref{Exchange: "CRYPTO", Symbol: "BTCUSDFUT"}
	Coin      = market.Ref{Exchange: "CRYPTO", Symbol: "BTCINR"}
)

// The underlyings of Twins, and a call that both exchanges list.
var (
	TwinMetals = market.Ref{Exchange: "MCX", Symbol: "SILVER"}
	TwinOthers = market.Ref{Exchange: "NCO", Symbol: "SILVER"}
	TwinShare  = market.Ref{Exchange: "NSE", Symbol: "SILVER"}

	MetalsCall = market.Ref{Exchange: "MCX", Symbol: "SILVER29JAN27125500CE"}
	OthersCall = market.Ref{Exchange: "NCO", Symbol: "SILVER29JAN27125500CE"}
)

// Twins returns instruments that share their symbols: a future and options of two
// exchanges on the same underlying, with other prices, lots and ticks, and a share of
// that name. Of the two expiries of each exchange they have the first in common.
func Twins() []Contract {
	d := decimal.RequireFromString
	contracts := []Contract{
		{Row: market.Row{Symbol: TwinShare.Symbol, Exchange: TwinShare.Exchange, Type: "EQ", LotSize: d("1"), TickSize: d("0.01")}, Start: d("118.40")},
	}
	for _, list := range []struct {
		exchange  string
		last      int64
		lot, tick decimal.Decimal
		second    int // the day in February of its second expiry
		strikes   []int64
	}{
		{TwinMetals.Exchange, 125650, d("30"), d("0.5"), 25, []int64{125000, 125500, 126000}},
		{TwinOthers.Exchange, 161600, d("5"), d("1"), 12, []int64{125500, 126000, 161500, 162000}},
	} {
		row := market.Row{Exchange: list.exchange, LotSize: list.lot, TickSize: list.tick}
		future := row
		future.Symbol, future.Type, future.Expiry = "SILVER05MAR27FUT", "FUT", "05-MAR-27"
		contracts = append(contracts, Contract{Row: future, Start: decimal.NewFromInt(list.last)})
		first := market.Date{Year: 2027, Month: time.January, Day: 29}
		for i, expiry := range []market.Date{first, {Year: 2027, Month: time.February, Day: list.second}} {
			for _, strike := range list.strikes {
				for _, right := range []market.Right{market.Call, market.Put} {
					option := row
					option.Symbol, option.Type = fmt.Sprintf("SILVER%s%d%s", expiry.Compact(), strike, right), string(right)
					option.Expiry, option.Strike = expiry.Dashed(), decimal.NewFromInt(strike)
					inTheMoney := list.last - strike
					if right == market.Put {
						inTheMoney = -inTheMoney
					}
					contracts = append(contracts, Contract{Row: option, Start: decimal.NewFromInt(2000 + int64(500*i) + max(inTheMoney, 0))})
				}
			}
		}
	}
	return contracts
}

// Contracts returns the instruments a server knows unless told otherwise: an
// index with a future and options of two expiries, a stock, a commodity whose
// name begins like another, a perpetual and a coin.
func Contracts() []Contract {
	first := market.Date{Year: 2026, Month: time.December, Day: 29}
	return ContractsFrom(first, first.AddDays(7))
}

// ContractsFrom is Contracts with the option expiries given.
func ContractsFrom(expiries ...market.Date) []Contract {
	d := decimal.RequireFromString
	contracts := []Contract{
		{Row: market.Row{Symbol: Index.Symbol, Exchange: Index.Exchange, Type: "INDEX"}, Start: d("24512.35")},
		{Row: market.Row{Symbol: Stock.Symbol, Exchange: Stock.Exchange, Type: "EQ", LotSize: d("1"), TickSize: d("0.05")}, Start: d("1500")},
		{Row: market.Row{Symbol: "GOLD05FEB27FUT", Exchange: "MCX", Type: "FUT", Expiry: "05-FEB-27", LotSize: d("100"), TickSize: d("1")}, Start: d("131000")},
		{Row: market.Row{Symbol: "GOLDM05JAN27FUT", Exchange: "MCX", Type: "FUT", Expiry: "05-JAN-27", LotSize: d("10"), TickSize: d("1")}, Start: d("130500")},
		{
			Row:   market.Row{Symbol: Perpetual.Symbol, Exchange: Perpetual.Exchange, Type: "PERPFUT", LotSize: d("1"), TickSize: d("0.5")},
			Start: d("95000"), Multiplier: d("0.001"), ReportedProduct: market.ProductNRML,
		},
		{
			Row:   market.Row{Symbol: Coin.Symbol, Exchange: Coin.Exchange, Type: "SPOT", LotSize: d("0.00001"), TickSize: d("0.1")},
			Start: d("8100000"), ReportedProduct: market.ProductCNC, Fee: d("0.001"),
		},
	}
	if len(expiries) > 0 {
		contracts = append(contracts, Contract{
			Row: market.Row{
				Symbol: "NIFTY" + expiries[0].Compact() + "FUT", Exchange: "NFO", Type: "FUT", Expiry: expiries[0].Dashed(),
				LotSize: d("65"), TickSize: d("0.1"), FreezeQty: d("1800"),
			},
			Start: d("24550"),
		})
	}
	for _, expiry := range expiries {
		for step := range 21 {
			strike := 24000 + 50*step
			for _, right := range []market.Right{market.Call, market.Put} {
				inTheMoney := int64(24512 - strike)
				if right == market.Put {
					inTheMoney = -inTheMoney
				}
				contracts = append(contracts, Contract{
					Row: market.Row{
						Symbol: fmt.Sprintf("NIFTY%s%d%s", expiry.Compact(), strike, right), Exchange: "NFO", Type: string(right),
						Expiry: expiry.Dashed(), Strike: decimal.NewFromInt(int64(strike)),
						LotSize: d("65"), TickSize: d("0.05"), FreezeQty: d("1800"),
					},
					Start: decimal.NewFromInt(100 + max(inTheMoney, inTheMoney/10)),
				})
			}
		}
	}
	return contracts
}

// Ladder returns the calls and puts of one expiry for a long row of strikes, from the
// lowest one up. Add the instrument that decides what is at the money.
func Ladder(underlying, exchange string, expiry market.Date, first, step string, count int) []Contract {
	d := decimal.RequireFromString
	var contracts []Contract
	for i := range count {
		strike := d(first).Add(d(step).Mul(decimal.NewFromInt(int64(i))))
		for _, right := range []market.Right{market.Call, market.Put} {
			contracts = append(contracts, Contract{
				Row: market.Row{
					Symbol: underlying + expiry.Compact() + strike.String() + string(right), Exchange: exchange, Type: string(right),
					Expiry: expiry.Dashed(), Strike: strike, LotSize: d("65"), TickSize: d("0.05"), FreezeQty: d("1800"),
				},
				Start: decimal.NewFromInt(int64(100 + i)), OpenInterest: decimal.NewFromInt(int64(1000 + i)),
			})
		}
	}
	return contracts
}

// The same option on two exchanges, from SameNames.
var (
	GoldCall      = market.Ref{Exchange: "MCX", Symbol: "GOLD29JAN27125500CE"}
	OtherGoldCall = market.Ref{Exchange: "NCO", Symbol: "GOLD29JAN27125500CE"}
)

// SameNames returns a commodity whose future and options have the same symbols on
// two exchanges, at other prices, in other sizes and with one other expiry each,
// and a stock with the name of a commodity.
func SameNames() []Contract {
	d := decimal.RequireFromString
	day := market.Date{Year: 2027, Month: time.January, Day: 29}
	contracts := []Contract{
		{Row: market.Row{Symbol: "SILVER", Exchange: Stock.Exchange, Type: "EQ", LotSize: d("1"), TickSize: d("0.01")}, Start: d("90")},
	}
	for _, side := range []struct {
		exchange, lot, future, option string
		expiries                      []market.Date
	}{
		{GoldCall.Exchange, "100", "125650", "1000", []market.Date{day, day.AddDays(28)}},
		{OtherGoldCall.Exchange, "10", "161600", "36000", []market.Date{day.AddDays(-28), day}},
	} {
		add := func(symbol, kind string, expiry market.Date, strike int64, start string) {
			contracts = append(contracts, Contract{Row: market.Row{
				Symbol: symbol, Exchange: side.exchange, Type: kind, Expiry: expiry.Dashed(),
				Strike: decimal.NewFromInt(strike), LotSize: d(side.lot), TickSize: d("1"),
			}, Start: d(start)})
		}
		add("GOLD05MAR27FUT", "FUT", market.Date{Year: 2027, Month: time.March, Day: 5}, 0, side.future)
		for _, expiry := range side.expiries {
			for _, strike := range []int64{125000, 125500, 126000, 161000, 161500, 162000} {
				for _, right := range []market.Right{market.Call, market.Put} {
					add(fmt.Sprintf("GOLD%s%d%s", expiry.Compact(), strike, right), string(right), expiry, strike, side.option)
				}
			}
		}
	}
	return contracts
}

// Price is what the market offers. A zero field is not there.
type Price struct{ Last, Bid, Ask decimal.Decimal }

// Move changes the last price of an instrument and puts the best bid and ask one
// tick to each side. It fills the orders this reaches and pushes a frame.
func (s *Server) Move(ref market.Ref, last string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	contract, _ := s.contract(ref)
	s.setPrice(ref, contract.around(decimal.RequireFromString(last)))
}

// SetPrice is Move with every price given.
func (s *Server) SetPrice(ref market.Ref, price Price) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setPrice(ref, price)
}

func (s *Server) setPrice(ref market.Ref, price Price) {
	s.prices[ref] = price
	s.volumes[ref] = s.volumes[ref].Add(decimal.NewFromInt(1))
	s.matchOrders(ref)
	s.publish(ref, price)
}

// SendPrice pushes a frame with a price that is not true: a bad tick. Orders and
// quotes do not see it.
func (s *Server) SendPrice(ref market.Ref, price Price) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publish(ref, price)
}

// Price returns the true price of an instrument.
func (s *Server) Price(ref market.Ref) Price {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prices[ref]
}

func (s *Server) contract(ref market.Ref) (Contract, bool) {
	i := slices.IndexFunc(s.contracts, func(c Contract) bool { return c.ref() == ref })
	if i < 0 {
		return Contract{Row: market.Row{Symbol: ref.Symbol, Exchange: ref.Exchange}}, false
	}
	return s.contracts[i], true
}

type candleKey struct {
	market.Ref
	interval string
}

// SetHistory sets the candles of one instrument and interval, in the order they
// are to be sent. Without it the server makes some up around the current price.
func (s *Server) SetHistory(ref market.Ref, interval string, candles []market.Candle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.candles[candleKey{ref, interval}] = candles
}

// history returns candles from the start of one date to the end of another, or
// until now.
func (s *Server) history(ref market.Ref, interval market.Interval, from, to time.Time) []market.Candle {
	if candles, ok := s.candles[candleKey{ref, interval.Code}]; ok {
		return candles
	}
	step := interval.Length
	if step <= 0 {
		step = 24 * time.Hour
	}
	now := time.Now()
	if to.After(now) {
		to = now
	}
	contract, _ := s.contract(ref)
	last := s.prices[ref].Last
	at := func(t time.Time) decimal.Decimal {
		wave := func(t time.Time) int64 { return triangle(t, 97*time.Minute) + 2*triangle(t, 11*time.Hour) }
		// The change since then, in hundredths of a percent, so that the newest
		// candle ends at the current price.
		change := last.Mul(decimal.NewFromInt(wave(t) - wave(now))).Shift(-4)
		return roundTo(last.Add(change), contract.TickSize)
	}
	var candles []market.Candle
	for start := from; start.Before(to); start = start.Add(step) {
		end := start.Add(step)
		if end.After(now) {
			end = now
		}
		open, half, closing := at(start), at(start.Add(end.Sub(start)/2)), at(end)
		candles = append(candles, market.Candle{
			Start: start, Open: open, Close: closing,
			High: decimal.Max(open, half, closing).Add(contract.TickSize), Low: decimal.Min(open, half, closing),
			Volume: decimal.NewNullDecimal(decimal.NewFromInt(1000 + start.Unix()/60%700)),
		})
	}
	return candles
}

// triangle goes from 0 up to 50 and back once in every period.
func triangle(t time.Time, period time.Duration) int64 {
	phase := t.UnixNano() % int64(period) * 100 / int64(period)
	return min(phase, 100-phase)
}

func roundTo(price, tick decimal.Decimal) decimal.Decimal {
	return market.Instrument{TickSize: tick}.RoundPrice(price, market.RoundNearest)
}

// searchMost is how many instruments a real server sends for one search.
const searchMost = 500

// search returns the contracts whose symbol contains every word of the text: first the one
// with exactly this name, then those that begin with it, and then the others, each time the
// short names before the long ones, and by the alphabet.
func (s *Server) search(text, exchange string) []Contract {
	text = strings.ToUpper(strings.TrimSpace(text))
	words := strings.Fields(text)
	var found []Contract
	for _, c := range s.contracts {
		misses := func(word string) bool { return !strings.Contains(c.Symbol, word) }
		if (exchange == "" || exchange == c.Exchange) && !slices.ContainsFunc(words, misses) {
			found = append(found, c)
		}
	}
	rank := func(symbol string) int {
		switch {
		case symbol == text:
			return 0
		case strings.HasPrefix(symbol, text):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(found, func(a, b Contract) int {
		return cmp.Or(cmp.Compare(rank(a.Symbol), rank(b.Symbol)), cmp.Compare(len(a.Symbol), len(b.Symbol)), cmp.Compare(a.Symbol, b.Symbol))
	})
	return found[:min(len(found), cmp.Or(s.behavior.SearchMost, searchMost))]
}

// reference returns the instrument that decides which strike is at the money: the
// index of that name, or else the first future on the same exchange that does not
// expire before the options.
func (s *Server) reference(underlying, exchange string, expiry market.Date) market.Ref {
	for _, c := range s.contracts {
		if c.Symbol == underlying && market.Lookup(c.Exchange).Kind == market.ExchangeIndex {
			return c.ref()
		}
	}
	futures := s.derivatives(underlying, exchange, market.KindFuture)
	for _, date := range byDate(futures) {
		if !date.Before(expiry) {
			return futures[date][0].ref()
		}
	}
	return market.Ref{}
}

// derivatives returns the contracts on exactly this underlying, by expiry.
func (s *Server) derivatives(underlying, exchange string, kind market.Kind) map[market.Date][]Contract {
	found := map[market.Date][]Contract{}
	for _, c := range s.contracts {
		if parsed, ok := market.ParseContract(c.Symbol); ok && parsed.Underlying == underlying && parsed.Kind == kind && c.Exchange == exchange {
			found[parsed.Expiry] = append(found[parsed.Expiry], c)
		}
	}
	return found
}
