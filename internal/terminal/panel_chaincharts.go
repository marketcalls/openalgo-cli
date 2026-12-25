package terminal

import (
	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
)

func init() {
	underlying := newChartPanel(PanelUnderlying, "The chart of the underlying comes with its chain.", func(f Frame) market.Ref {
		if f.Desk.Chain == nil {
			return market.Ref{}
		}
		return f.Desk.Chain.Reference
	})
	Register(Spec{ID: PanelUnderlying, Title: "Underlying", New: func() Panel { return &underlyingPanel{underlying().(*chartPanel)} }})
	Register(Spec{ID: PanelContract, Title: "Contract", New: newChartPanel(PanelContract, "Press enter on a contract in the chain to see its chart.", func(f Frame) market.Ref {
		if sheetInstrument(f, f.Symbol).Kind == market.KindOption || contractIsOption(f.Symbol) {
			return f.Symbol
		}
		return market.Ref{}
	})})
}

// contractIsOption reads it from the name, while the details are not there yet.
func contractIsOption(ref market.Ref) bool {
	contract, ok := market.ParseContract(ref.Symbol)
	return ok && contract.Kind == market.KindOption
}

// underlyingPanel is the chart of what the option chain is about.
type underlyingPanel struct{ *chartPanel }

// Needs names the chain as well. Only the chain says which instrument this is, and
// it may not be on screen itself.
func (p *underlyingPanel) Needs(f Frame) desk.Needs {
	needs := p.chartPanel.Needs(f)
	if need := chainNeed(f); need.Underlying != (market.Ref{}) {
		needs.Chain = &need
	}
	return needs
}
