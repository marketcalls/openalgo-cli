package indicator

import (
	"math"
)

// Compute works out one indicator from the closing prices, oldest first. It never
// changes closes. With too few of them, or a Spec that is not valid, every value
// is NaN. For a chart that changes with every price, a Study does the same with
// less work.
func Compute(spec Spec, closes []float64) Result { return NewStudy(spec).Update(closes) }

// Study keeps one indicator up to date while prices come in. It gives the same
// values as Compute, bit for bit, but when only the last candle changed or new ones
// were added it works out only those. It is not safe for concurrent use.
type Study struct {
	closes []float64 // those of the last Update
	result Result
	// before is the state after all of closes but the last.
	before state
}

// NewStudy returns a Study without any closes.
func NewStudy(spec Spec) *Study { return &Study{result: Result{Spec: spec}} }

// Update returns the indicator for these closing prices, oldest first. It keeps no
// reference to closes, and what it returned before never changes.
func (s *Study) Update(closes []float64) Result {
	equal := 0
	for equal < min(len(closes), len(s.closes)) && closes[equal] == s.closes[equal] {
		equal++
	}
	from := max(len(s.closes)-1, 0) // the closes that s.before has seen
	switch {
	case s.result.Lines != nil && equal == len(closes) && equal == len(s.closes):
		return s.result
	case equal < from || len(closes) <= from:
		from = 0
	}
	if from == 0 {
		s.before = newState(s.result.Spec)
	}
	s.closes = append(s.closes[:equal], closes[equal:]...)

	var lines []Line
	for i, role := range roles(s.result.Spec.Kind) {
		values := make([]float64, len(closes))
		if from > 0 {
			copy(values, s.result.Lines[i].Values[:from])
		}
		lines = append(lines, Line{Role: role, Values: values})
	}
	now := s.before
	for i := from; i < len(closes); i++ {
		s.before = now
		values := now.next(closes[:i+1])
		for j, line := range lines {
			line.Values[i] = values[j]
		}
	}
	s.result.Lines = lines
	return s.result
}

// roles lists the lines of an indicator, the most of them three.
func roles(kind Kind) []Role {
	switch kind {
	case Bollinger:
		return []Role{RoleMain, RoleUpper, RoleLower}
	case MACD:
		return []Role{RoleMain, RoleSignal, RoleHistogram}
	}
	return []Role{RoleMain}
}

// state is what an indicator remembers of the candles so far. It is a plain value:
// a copy goes on by itself.
type state struct {
	spec  Spec
	valid bool
	// fast is the only average of EMA. The three belong to MACD.
	fast, slow, signal average
	gain, loss         average // of RSI
}

func newState(spec Spec) state {
	exponential := func(length int) average { return average{length: length, weight: 2 / float64(length+1)} }
	wilder := average{length: spec.Length, weight: 1 / float64(spec.Length)}
	return state{
		spec: spec, valid: spec.Validate() == nil,
		fast: exponential(spec.Length), slow: exponential(spec.Slow), signal: exponential(spec.Signal),
		gain: wilder, loss: wilder,
	}
}

// next returns the values of the last of closes, one for each role. It has to be
// called for every candle in turn.
func (s *state) next(closes []float64) [3]float64 {
	unknown := math.NaN()
	if !s.valid {
		return [3]float64{unknown, unknown, unknown}
	}
	last := len(closes) - 1
	switch s.spec.Kind {
	case EMA:
		return [3]float64{s.fast.next(closes[last])}
	case RSI:
		change := unknown
		if last > 0 {
			change = closes[last] - closes[last-1]
		}
		gain, loss := s.gain.next(max(change, 0)), s.loss.next(max(-change, 0))
		if loss == 0 {
			return [3]float64{100}
		}
		return [3]float64{100 - 100/(1+gain/loss)}
	case MACD:
		macd := s.fast.next(closes[last]) - s.slow.next(closes[last])
		signal := s.signal.next(macd)
		return [3]float64{macd, signal, macd - signal}
	}
	if len(closes) < s.spec.Length {
		return [3]float64{unknown, unknown, unknown}
	}
	window := closes[len(closes)-s.spec.Length:]
	mean := meanOf(window)
	if s.spec.Kind == SMA {
		return [3]float64{mean}
	}
	width := float64(s.spec.Width * deviation(window, mean))
	return [3]float64{mean, mean + width, mean - width}
}

func meanOf(window []float64) float64 {
	sum := 0.0
	for _, v := range window {
		sum += v
	}
	return finite(sum / float64(len(window)))
}

// deviation is the standard deviation of the window itself: divided by its length,
// not by one less.
func deviation(window []float64, mean float64) float64 {
	sum := 0.0
	for _, v := range window {
		// The conversion forbids a fused multiplication, so that every kind of
		// computer gives the same bits. The others in this file do the same.
		sum += float64((v - mean) * (v - mean))
	}
	return math.Sqrt(sum / float64(len(window)))
}

// average is a running average that begins with the plain mean of its first length
// values.
type average struct {
	length int
	weight float64 // of a new value
	count  int     // the values in sum; length once value is known
	sum    float64
	value  float64
}

// next takes in one value and returns the average, or NaN when there is none yet. A
// value that is not known gives NaN as well. It starts the first values again, but
// an average that was known goes on from where it was.
func (a *average) next(v float64) float64 {
	switch {
	case !Known(v):
		if a.count < a.length {
			a.count, a.sum = 0, 0
		}
		return math.NaN()
	case a.count == a.length:
		a.value = float64(v*a.weight) + float64(a.value*(1-a.weight))
		return finite(a.value)
	}
	a.count++
	a.sum += v
	if a.count < a.length {
		return math.NaN()
	}
	a.value = a.sum / float64(a.length)
	return finite(a.value)
}

// finite turns an endless value into NaN, which stands for every unknown one.
func finite(v float64) float64 {
	if Known(v) {
		return v
	}
	return math.NaN()
}
