package terminal

import (
	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/look"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Theme holds every style. A panel uses these and makes none of its own.
type Theme struct{ look.Styles }

// The names of the themes that the program itself speaks of.
const (
	ThemeStandard = prefs.ThemeStandard
	ThemePlain    = prefs.ThemePlain
)

// Themes lists the names of the program's own in the order of the menu.
func Themes() []string { return prefs.Themes() }

// Canvas is what a theme is drawn on.
type Canvas = look.Canvas

// NewTheme makes the styles of a palette.
func NewTheme(p prefs.Palette, on Canvas) Theme { return Theme{look.New(p, on)} }

// Mode writes the block that says LIVE or SANDBOX, or MODE UNKNOWN.
func (t Theme) Mode(mode trade.Mode) string {
	switch mode {
	case trade.ModeLive:
		return t.Live.Render(" LIVE ")
	case trade.ModeSandbox:
		return t.Sandbox.Render(" SANDBOX ")
	}
	return t.Quiet.Render(" MODE UNKNOWN ")
}

// Side is the style of BUY and SELL.
func (t Theme) Side(side trade.Side) lipgloss.Style {
	if side == trade.Sell {
		return t.Loss
	}
	return t.Gain
}

// Signed is the style of an amount that is good above zero and bad below.
func (t Theme) Signed(sign int) lipgloss.Style {
	switch {
	case sign > 0:
		return t.Gain
	case sign < 0:
		return t.Loss
	}
	return t.Plain
}
