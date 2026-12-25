package indicator

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"testing"
)

var gap = math.NaN()

// The values are worked out by hand from the formulas at the end of indicator.go.
func TestComputeByHand(t *testing.T) {
	for _, test := range []struct {
		name   string
		spec   Spec
		closes []float64
		want   [][]float64
	}{
		{"SMA", Spec{Kind: SMA, Length: 3}, []float64{1, 2, 3, 4, 8}, [][]float64{{gap, gap, 2, 3, 5}}},
		{"SMA of one candle is the close", Spec{Kind: SMA, Length: 1}, []float64{7, 9}, [][]float64{{7, 9}}},
		{"SMA with too few closes", Spec{Kind: SMA, Length: 3}, []float64{1, 2}, [][]float64{{gap, gap}}},
		{"SMA with exactly enough closes", Spec{Kind: SMA, Length: 3}, []float64{1, 2, 6}, [][]float64{{gap, gap, 3}}},
		{"SMA around a missing close", Spec{Kind: SMA, Length: 2}, []float64{1, 3, gap, 5, 7, 9}, [][]float64{{gap, 2, gap, gap, 6, 8}}},
		// The first value is the mean of 2, 4 and 6; after that half of each close.
		{"EMA", Spec{Kind: EMA, Length: 3}, []float64{2, 4, 6, 8, 4}, [][]float64{{gap, gap, 4, 6, 5}}},
		{"EMA goes on after a missing close", Spec{Kind: EMA, Length: 3}, []float64{2, 4, 6, gap, 8, 4}, [][]float64{{gap, gap, 4, gap, 6, 5}}},
		{"EMA counts its first closes in a row", Spec{Kind: EMA, Length: 3}, []float64{90, gap, 2, 4, 6, 8}, [][]float64{{gap, gap, gap, gap, 4, 6}}},
		{"EMA ignores an endless close", Spec{Kind: EMA, Length: 1}, []float64{3, math.Inf(1), 5}, [][]float64{{3, gap, 5}}},
		// The mean is 5 and the squares of the distances add up to 32, so the
		// deviation of all eight is 2. With seven it would be 2.14.
		{
			"Bollinger",
			Spec{Kind: Bollinger, Length: 8, Width: 2},
			[]float64{2, 4, 4, 4, 5, 5, 7, 9},
			[][]float64{
				{gap, gap, gap, gap, gap, gap, gap, 5},
				{gap, gap, gap, gap, gap, gap, gap, 9},
				{gap, gap, gap, gap, gap, gap, gap, 1},
			},
		},
		{"Bollinger of a flat price", Spec{Kind: Bollinger, Length: 2, Width: 2}, []float64{4, 4, 4}, [][]float64{{gap, 4, 4}, {gap, 4, 4}, {gap, 4, 4}}},
		// The changes are +1, -1 and +2. The first averages are 0.5 and 0.5, the
		// next (0.5+2)/2 = 1.25 and 0.5/2 = 0.25, so 100 - 100/(1+5).
		{"RSI", Spec{Kind: RSI, Length: 2}, []float64{10, 11, 10, 12}, [][]float64{{gap, gap, 50, 100 - 100.0/6}}},
		{"RSI that only rises", Spec{Kind: RSI, Length: 2}, []float64{1, 2, 3, 4}, [][]float64{{gap, gap, 100, 100}}},
		{"RSI that only falls", Spec{Kind: RSI, Length: 2}, []float64{4, 3, 2, 1}, [][]float64{{gap, gap, 0, 0}}},
		{"RSI of a flat price", Spec{Kind: RSI, Length: 2}, []float64{5, 5, 5}, [][]float64{{gap, gap, 100}}},
		{"RSI with one close too few", Spec{Kind: RSI, Length: 3}, []float64{1, 2, 3}, [][]float64{{gap, gap, gap}}},
		// Two changes are not known around a missing close.
		{"RSI goes on after a missing close", Spec{Kind: RSI, Length: 2}, []float64{10, 11, 10, gap, 50, 52}, [][]float64{{gap, gap, 50, gap, gap, 100 - 100.0/6}}},
		// The fast average is the close itself. The slow one is 2, 2, 4, and the
		// signal is the mean of 1 and 0, then a third of it and two thirds of 1.
		{
			"MACD",
			Spec{Kind: MACD, Length: 1, Slow: 2, Signal: 2},
			[]float64{1, 3, 2, 5},
			[][]float64{{gap, 1, 0, 1}, {gap, gap, 0.5, 2.5 / 3}, {gap, gap, -0.5, 0.5 / 3}},
		},
		{"nothing", Default(MACD), nil, [][]float64{{}, {}, {}}},
		{"a length that is not valid", Spec{Kind: SMA}, []float64{1, 2}, [][]float64{{gap, gap}}},
		{"an indicator that does not exist", Spec{Kind: "other", Length: 1}, []float64{1, 2}, [][]float64{{gap, gap}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			closes := slices.Clone(test.closes)
			compare(t, Compute(test.spec, closes), test.spec, test.want, 1e-12)
			if !slices.EqualFunc(closes, test.closes, same) {
				t.Error("the closes were changed")
			}
		})
	}
}

// The file has the values of the same closes from two other programs that agree
// with each other to 1e-11: the code of the OpenAlgo web chart, version 2.7.5, and
// the stated formulas worked out in exact fractions, which are the ones stored.
func TestComputeAgreesWithTheWebChart(t *testing.T) {
	data, err := os.ReadFile("testdata/reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Closes  []float64
		Studies []struct {
			Spec  Spec
			Lines [][]*float64 // null where there is no value
		}
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Closes) != 120 || len(file.Studies) != 8 {
		t.Fatalf("%d closes and %d studies in the file", len(file.Closes), len(file.Studies))
	}
	for _, study := range file.Studies {
		t.Run(study.Spec.String(), func(t *testing.T) {
			var want [][]float64
			for _, line := range study.Lines {
				var values []float64
				for _, v := range line {
					if v == nil {
						v = &gap
					}
					values = append(values, *v)
				}
				want = append(want, values)
			}
			compare(t, Compute(study.Spec, file.Closes), study.Spec, want, 1e-10)
		})
	}
}

func TestLines(t *testing.T) {
	want := map[Kind][]Role{
		SMA: {RoleMain}, EMA: {RoleMain}, RSI: {RoleMain},
		Bollinger: {RoleMain, RoleUpper, RoleLower}, MACD: {RoleMain, RoleSignal, RoleHistogram},
	}
	for _, kind := range Kinds() {
		var roles []Role
		for _, line := range Compute(Default(kind), []float64{1}).Lines {
			roles = append(roles, line.Role)
		}
		if !slices.Equal(roles, want[kind]) {
			t.Errorf("%s has the lines %v, want %v", kind, roles, want[kind])
		}
	}
}

// However the candles change, a Study gives exactly what working everything out
// again would, and what it gave before never changes.
func TestStudyFollowsTheCandles(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	specs := []Spec{
		Default(SMA), Default(EMA), Default(Bollinger), Default(RSI), Default(MACD),
		{Kind: SMA, Length: 1},
		{Kind: EMA, Length: 1},
		{Kind: RSI, Length: 1},
		{Kind: MACD, Length: 1, Slow: 2, Signal: 1},
	}
	for _, spec := range specs {
		t.Run(spec.String(), func(t *testing.T) {
			study := NewStudy(spec)
			var closes []float64
			next := func() float64 { return 100 + math.Round(random.Float64()*1000)/100 }
			var earlier []Result
			var copies [][][]float64
			for step := range 600 {
				switch n := random.IntN(40); {
				case len(closes) == 0 || n < 8:
					closes = append(closes, next())
				case n < 10: // the last price of a candle and the first of the next
					closes[len(closes)-1] = next()
					closes = append(closes, next())
				case n < 11: // history corrects older candles
					closes[random.IntN(len(closes))] = next()
				case n < 12 && len(closes) > 40: // the oldest is dropped
					closes = append(closes[1:], next())
				case n < 13:
					closes = closes[:len(closes)-1]
				case n < 14:
					closes[random.IntN(len(closes))] = gap
				case n < 15: // another instrument
					closes = nil
					for range random.IntN(60) {
						closes = append(closes, next())
					}
				case n < 17: // nothing has changed
				default:
					closes[len(closes)-1] = next()
				}
				got := study.Update(closes)
				compare(t, got, spec, byDefinition(spec, closes), 1e-9)
				for i, line := range Compute(spec, closes).Lines {
					if !slices.EqualFunc(got.Lines[i].Values, line.Values, same) {
						t.Fatalf("step %d: line %d is not what Compute gives", step, i)
					}
				}
				if t.Failed() {
					t.Fatalf("step %d", step)
				}
				if step%50 == 0 {
					earlier = append(earlier, got)
					var lines [][]float64
					for _, line := range got.Lines {
						lines = append(lines, slices.Clone(line.Values))
					}
					copies = append(copies, lines)
				}
			}
			for i, result := range earlier {
				compare(t, result, spec, copies[i], 0)
			}
		})
	}
}

// The running candle must not cost a calculation over all others.
func TestStudyOnlyWorksOnWhatChanged(t *testing.T) {
	closes := walk(1000)
	for _, spec := range []Spec{Default(SMA), Default(EMA), Default(Bollinger), Default(RSI), Default(MACD)} {
		study := NewStudy(spec)
		study.Update(closes)
		// A value put here shows whether the candle was worked out again.
		study.result.Lines[0].Values[500] = -1
		closes[len(closes)-1]++
		if study.Update(closes); study.result.Lines[0].Values[500] != -1 {
			t.Errorf("%s: a new price in the last candle worked out an old one again", spec)
		}
		if study.Update(append(closes, 100)); study.result.Lines[0].Values[500] != -1 {
			t.Errorf("%s: a new candle worked out an old one again", spec)
		}
	}
}

// byDefinition works out the lines from the formulas in the plainest way, for one
// candle after the other and with nothing kept between them.
func byDefinition(spec Spec, closes []float64) [][]float64 {
	each := func(value func(i int) float64) []float64 {
		out := make([]float64, len(closes))
		for i := range out {
			out[i] = value(i)
		}
		return out
	}
	mean := func(values []float64) float64 {
		sum := 0.0
		for _, v := range values {
			sum += v
		}
		return sum / float64(len(values))
	}
	// smooth is the seeded average at i: weight for a new value.
	smooth := func(values []float64, n int, weight float64) []float64 {
		out := make([]float64, len(values))
		var seed []float64
		average := gap
		for i, v := range values {
			out[i] = gap
			switch {
			case math.IsNaN(v):
				seed = nil
				continue
			case math.IsNaN(average):
				if seed = append(seed, v); len(seed) == n {
					average = mean(seed)
				}
			default:
				average += (v - average) * weight
			}
			out[i] = average
		}
		return out
	}
	ema := func(values []float64, n int) []float64 { return smooth(values, n, 2/float64(n+1)) }
	minus := func(a, b []float64) []float64 { return each(func(i int) float64 { return a[i] - b[i] }) }
	n := spec.Length
	average := each(func(i int) float64 {
		if i < n-1 {
			return gap
		}
		return mean(closes[i-n+1 : i+1])
	})
	switch spec.Kind {
	case EMA:
		return [][]float64{ema(closes, n)}
	case Bollinger:
		band := func(side float64) []float64 {
			return each(func(i int) float64 {
				if i < n-1 {
					return gap
				}
				squares := 0.0
				for _, c := range closes[i-n+1 : i+1] {
					squares += (c - average[i]) * (c - average[i])
				}
				return average[i] + side*spec.Width*math.Sqrt(squares/float64(n))
			})
		}
		return [][]float64{average, band(1), band(-1)}
	case RSI:
		moves := func(sign float64) []float64 {
			return smooth(each(func(i int) float64 {
				if i == 0 || math.IsNaN(closes[i]-closes[i-1]) {
					return gap
				}
				return max(sign*(closes[i]-closes[i-1]), 0)
			}), n, 1/float64(n))
		}
		gain, loss := moves(1), moves(-1)
		return [][]float64{each(func(i int) float64 {
			if loss[i] == 0 {
				return 100
			}
			return 100 - 100/(1+gain[i]/loss[i])
		})}
	case MACD:
		line := minus(ema(closes, n), ema(closes, spec.Slow))
		signal := ema(line, spec.Signal)
		return [][]float64{line, signal, minus(line, signal)}
	}
	return [][]float64{average}
}

func compare(t *testing.T, got Result, spec Spec, want [][]float64, tolerance float64) {
	t.Helper()
	if got.Spec != spec {
		t.Errorf("the result is for %+v, want %+v", got.Spec, spec)
	}
	if len(got.Lines) != len(want) {
		t.Fatalf("%d lines, want %d", len(got.Lines), len(want))
	}
	for i, line := range got.Lines {
		if len(line.Values) != len(want[i]) {
			t.Fatalf("line %d has %d values, want %d", i, len(line.Values), len(want[i]))
		}
		for j, v := range line.Values {
			if Known(v) != Known(want[i][j]) || Known(v) && math.Abs(v-want[i][j]) > tolerance {
				t.Errorf("line %d, candle %d: %v, want %v", i, j, v, want[i][j])
			}
		}
	}
}

func same(a, b float64) bool { return a == b || math.IsNaN(a) && math.IsNaN(b) }

func walk(n int) []float64 {
	random := rand.New(rand.NewPCG(3, 4))
	closes := make([]float64, n)
	price := 1500.0
	for i := range closes {
		price += math.Round(random.NormFloat64()*40) / 20
		closes[i] = price
	}
	return closes
}

func BenchmarkCompute(b *testing.B) {
	closes := walk(2000)
	slowest := []Spec{
		{Kind: SMA, Length: MaxLength},
		{Kind: EMA, Length: MaxLength},
		{Kind: Bollinger, Length: MaxLength, Width: 2},
		{Kind: RSI, Length: MaxLength},
		{Kind: MACD, Length: 12, Slow: MaxLength, Signal: 9},
		Default(Bollinger),
	}
	for _, spec := range slowest {
		b.Run(spec.String(), func(b *testing.B) {
			for b.Loop() {
				Compute(spec, closes)
			}
		})
	}
}

func BenchmarkStudyNewPrice(b *testing.B) {
	for _, spec := range []Spec{{Kind: Bollinger, Length: MaxLength, Width: 2}, Default(MACD)} {
		b.Run(spec.String(), func(b *testing.B) {
			closes := walk(1000)
			study := NewStudy(spec)
			for b.Loop() {
				closes[len(closes)-1]++
				study.Update(closes)
			}
		})
	}
}
