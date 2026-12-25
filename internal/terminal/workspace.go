package terminal

// Workspace is one arrangement of panes on a number key.
type Workspace struct {
	Key  string // "1" to "9"
	Name string
	Area Area
}

// Area is a rectangle: one panel, or several parts beside or above each other.
type Area struct {
	Panel PanelID // set when there are no Parts
	// Parts share the area, beside each other when Across is true and above each
	// other when not.
	Parts  []Area
	Across bool
	// Share is how much of the parent this part gets, compared with its siblings.
	Share int
}

func pane(share int, id PanelID) Area { return Area{Panel: id, Share: share} }

func beside(share int, parts ...Area) Area { return Area{Parts: parts, Across: true, Share: share} }

func above(share int, parts ...Area) Area { return Area{Parts: parts, Share: share} }

// Workspaces lists them in the order of their keys. 8 and 9 are free. The keyboard scalper
// is no workspace but a program of its own, see scalper.go.
func Workspaces() []Workspace {
	return []Workspace{
		{"1", "Market", beside(1, pane(2, PanelWatchlist), above(3, pane(5, PanelChart), pane(3, PanelDepth)))},
		{"2", "Options", beside(1, pane(3, PanelChain), above(2, pane(1, PanelUnderlying), pane(1, PanelContract)))},
		{"3", "Portfolio", above(1, pane(3, PanelPositions), beside(2, pane(3, PanelHoldings), pane(2, PanelFunds)))},
		{"4", "Orders", above(1, pane(3, PanelOrders), beside(2, pane(1, PanelTrades), pane(1, PanelReports)))},
		{"5", "Basket", beside(1, pane(1, PanelChain), pane(1, PanelBasket))},
		{"6", "Standing", above(1, pane(1, PanelGTTs), pane(1, PanelAlerts))},
		{"7", "Strategies", beside(1, pane(1, PanelStrategies), pane(1, PanelRuns))},
	}
}

// Panels lists the panels of an area from left to right and top to bottom, which is
// the order that tab goes through them.
func (a Area) Panels() []PanelID {
	if len(a.Parts) == 0 {
		return []PanelID{a.Panel}
	}
	var ids []PanelID
	for _, part := range a.Parts {
		ids = append(ids, part.Panels()...)
	}
	return ids
}
