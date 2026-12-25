package chart

import (
	"github.com/marketcalls/openalgo-cli/internal/indicator"
	"github.com/marketcalls/openalgo-cli/internal/market"
)

// Studies works out the indicators of one chart and remembers them, so that a new
// price in the last candle costs almost nothing. Its zero value is ready to use, and
// can go from one instrument or interval to another. It is not safe for concurrent
// use.
type Studies struct {
	candles []market.Candle // those of the last Update
	closes  []float64
	studies map[indicator.Spec]*indicator.Study
}

// Update returns one result for each spec, over all candles of the series, as
// View.Indicators wants them. Call it for every frame. What it returned before never
// changes.
func (s *Studies) Update(series Series, specs []indicator.Spec) []indicator.Result {
	closes := make([]float64, len(series.Candles))
	for i, c := range series.Candles {
		// Two decimals with the same parts are the same number, and most candles come
		// unchanged from the last series.
		if i < len(s.candles) && s.candles[i].Close == c.Close {
			closes[i] = s.closes[i]
			continue
		}
		closes[i] = c.Close.InexactFloat64()
	}
	s.candles, s.closes = series.Candles, closes

	studies := make(map[indicator.Spec]*indicator.Study, len(specs))
	results := make([]indicator.Result, len(specs))
	for i, spec := range specs {
		study := s.studies[spec]
		if study == nil {
			study = indicator.NewStudy(spec)
		}
		studies[spec] = study
		results[i] = study.Update(closes)
	}
	s.studies = studies
	return results
}
