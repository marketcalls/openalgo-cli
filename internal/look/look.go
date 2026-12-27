// Package look makes the styles that the full-screen programs draw with from the colors
// of a theme, as far as the terminal can show them. The colors themselves are in prefs.
package look

import (
	"image/color"
	"slices"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
)

// Styles are those of one theme. Colors only support what words, signs and shapes
// already say, so that every screen reads the same without them.
type Styles struct {
	Name   string
	Colors bool // false when only bold and reverse may be used
	Dark   bool // what is below everything is dark

	// Ground and Text are the background and the ordinary text of the whole screen, or
	// nil for those of the terminal.
	Ground, Text color.Color

	Plain lipgloss.Style // ordinary text
	Bold  lipgloss.Style
	Dim   lipgloss.Style // captions, and what is old or matters less
	Key   lipgloss.Style // the name of a key
	Gain  lipgloss.Style // profit, a rising price, and buying
	Loss  lipgloss.Style // loss, a falling price, and selling
	Warn  lipgloss.Style
	Alarm lipgloss.Style // a block for what needs the trader now
	Pick  lipgloss.Style // the selected row or choice of the focused pane
	Mark  lipgloss.Style // the selected row of a pane without focus
	Money lipgloss.Style // the block with the strike at the money

	Live    lipgloss.Style // the block that says LIVE: the same in every theme
	Sandbox lipgloss.Style // the block that says SANDBOX: the same in every theme
	Quiet   lipgloss.Style // the same block while the mode is not known

	Border  lipgloss.Style
	Focused lipgloss.Style // the border of the focused pane, which is also thicker

	Chart chart.Styles
	// Indicators are for the lines of a chart, in the order they were added. There
	// are prefs.MaxIndicators of them.
	Indicators []lipgloss.Style
}

// Canvas is what a theme is drawn on.
type Canvas struct {
	Dark    bool // the ground of the terminal is dark
	Colors  bool // the terminal shows colors, and the user wants them
	Only256 bool // 256 colors and no others
	Only16  bool // only the 16 that every user has set otherwise
	Ground  bool // the terminal can have another ground, and gets its own back in the end
}

// New makes the styles of a palette. Without colors, and for prefs.ThemePlain, blocks
// are drawn in reverse and nothing has a color.
func New(p prefs.Palette, on Canvas) Styles {
	base := lipgloss.NewStyle()
	bold := base.Bold(true)
	if !on.Colors || p.Name == prefs.ThemePlain {
		block := bold.Reverse(true)
		return Styles{
			Name: p.Name, Dark: on.Dark, Plain: base, Bold: bold, Dim: base, Key: bold, Gain: base, Loss: base, Warn: bold,
			Alarm: block, Pick: block, Mark: bold, Money: bold, Live: block, Sandbox: bold, Quiet: base, Border: base, Focused: bold,
			Indicators: slices.Repeat([]lipgloss.Style{base}, prefs.MaxIndicators),
		}
	}

	s := Styles{Name: p.Name, Colors: true, Dark: on.Dark}
	if on.Ground && p.Ground != "" {
		s.Ground, s.Text, s.Dark = lipgloss.Color(p.Ground), lipgloss.Color(p.Text), p.Dark()
	}
	pick := func(shade prefs.Shade) color.Color {
		if on.Only256 { // the library would turn many of them into the same gray
			return ansi.IndexedColor(prefs.Of256(shade.On(s.Dark))) //nolint:gosec // from 16 to 255
		}
		return lipgloss.Color(shade.On(s.Dark))
	}
	text := func(shade prefs.Shade) lipgloss.Style { return base.Foreground(pick(shade)) }
	block := func(text, ground string) lipgloss.Style {
		return bold.Foreground(lipgloss.Color(text)).Background(lipgloss.Color(ground))
	}
	s.Plain, s.Bold, s.Dim, s.Key = base, bold, text(p.Dim), text(p.Key).Bold(true)
	s.Gain, s.Loss, s.Warn = text(p.Gain), text(p.Loss), text(p.Warn)
	s.Pick, s.Mark = bold.Background(pick(p.Pick)), base.Background(pick(p.Mark))
	s.Border, s.Focused = text(p.Border), text(p.Key).Bold(true)
	// These are not in the palette, so that no theme can change them.
	s.Live, s.Sandbox, s.Alarm = block("#1A1200", prefs.LiveGround), block("#FFFFFF", prefs.SandboxGround), block("#FFFFFF", prefs.AlarmGround)
	s.Quiet = bold.Foreground(pick(prefs.Shade{Light: "#333A45", Dark: "#D5D9E0"})).Background(pick(prefs.Shade{Light: "#D5D9E0", Dark: "#3A414D"}))
	for _, line := range p.Lines {
		s.Indicators = append(s.Indicators, text(line))
	}
	if on.Only16 {
		s.byName(p)
	}
	s.Money = s.Key.Reverse(true) // as easy to read as a key: the two colors are the same
	s.Chart = chart.Styles{
		Rising: s.Gain, Falling: s.Loss, Axis: s.Dim, Last: bold,
		Entry: s.Key, Stop: s.Loss.Bold(true), Target: s.Gain.Bold(true), Notice: s.Dim,
	}
	return s
}

// byName takes the colors of a terminal that has only 16 by what they are called, since
// each user has chosen how they look. The library takes the nearest ones by numbers, which
// made gain and loss the same gray in one theme and hid words on the selected row in others.
func (s *Styles) byName(p prefs.Palette) {
	called := func(c ansi.BasicColor) lipgloss.Style {
		if s.Dark {
			c += ansi.BrightBlack // the bright one with the same name
		}
		return s.Plain.Foreground(c)
	}
	gain, loss := strongest(p.Gain.On(s.Dark)), strongest(p.Loss.On(s.Dark))
	if gain == loss {
		gain, loss = ansi.Green, ansi.Red
	}
	warn, gray := ansi.Yellow, ansi.White
	if !s.Dark { // where neither can be read
		warn, gray = ansi.Magenta, ansi.BrightBlack
	}
	s.Gain, s.Loss, s.Warn = called(gain), called(loss), called(warn)
	s.Key, s.Focused = called(ansi.Blue).Bold(true), called(ansi.Blue).Bold(true)
	s.Dim, s.Border = s.Plain.Foreground(gray), s.Plain.Foreground(ansi.BrightBlack)
	s.Pick, s.Mark = s.Bold.Reverse(true), s.Bold // a ground could have the color of a word on it
	for i, line := range [prefs.MaxIndicators]ansi.BasicColor{ansi.Blue, ansi.Magenta, ansi.Cyan, ansi.Yellow} {
		s.Indicators[i] = called(line)
	}
}

// strongest is red, green or blue, whichever a color has most of.
func strongest(name string) ansi.BasicColor {
	switch r, g, b, _ := lipgloss.Color(name).RGBA(); max(r, g, b) {
	case r:
		return ansi.Red
	case g:
		return ansi.Green
	}
	return ansi.Blue
}
