package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
	"github.com/marketcalls/openalgo-cli/internal/chart"
	"github.com/marketcalls/openalgo-cli/internal/look"
	"github.com/marketcalls/openalgo-cli/internal/prefs"
	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// theme holds every style. Colors only support what words and shapes already
// say, so that the screen reads the same without them.
type theme struct {
	colors bool

	// ground and text are the background and the ordinary text of the whole screen, or
	// nil for those of the terminal.
	ground, text color.Color

	plain lipgloss.Style // ordinary text
	bold  lipgloss.Style
	dim   lipgloss.Style // captions and what matters less
	key   lipgloss.Style // the name of a key
	gain  lipgloss.Style // profit, and buying
	loss  lipgloss.Style // loss, and selling
	warn  lipgloss.Style
	alarm lipgloss.Style
	pick  lipgloss.Style // the selected row or choice

	live    lipgloss.Style // a block that says keys and orders are live
	sandbox lipgloss.Style
	quiet   lipgloss.Style // the same block when the mode is not known

	frameOff     lipgloss.Style
	frameLive    lipgloss.Style // like the blocks, the same in every theme
	frameSandbox lipgloss.Style
	frameAlarm   lipgloss.Style // around an alarm, the same in every theme as well

	chart chart.Styles
}

// The thick frames while keys are orders and around an alarm: the colors of the blocks, or
// ones close to them that show better as a line. That of an alarm is not the loss of the
// theme, because an orange one looks as if keys were live orders.
var (
	liveFrame    = prefs.Shade{Light: "#B97400", Dark: prefs.LiveGround}
	sandboxFrame = prefs.Shade{Light: prefs.SandboxGround, Dark: "#6D9BFF"}
	alarmFrame   = prefs.Shade{Light: "#B42318", Dark: "#FF7B72"}
)

// newTheme makes the styles of a palette for what the terminal can show.
func newTheme(p prefs.Palette, on look.Canvas) theme {
	if p.Name == prefs.ThemeStandard {
		p, on.Only256 = usual(p), false
	}
	s := look.New(p, on)
	t := theme{
		colors: s.Colors, ground: s.Ground, text: s.Text,
		plain: s.Plain, bold: s.Bold, dim: s.Dim, key: s.Key, gain: s.Gain, loss: s.Loss, warn: s.Warn, alarm: s.Alarm, pick: s.Pick,
		live: s.Live, sandbox: s.Sandbox, quiet: s.Quiet,
		frameOff: s.Border, frameLive: s.Plain, frameSandbox: s.Plain, frameAlarm: s.Plain,
		chart: s.Chart,
	}
	if s.Colors {
		t.frameLive = s.Plain.Foreground(lipgloss.Color(liveFrame.On(s.Dark)))
		t.frameSandbox = s.Plain.Foreground(lipgloss.Color(sandboxFrame.On(s.Dark)))
		t.frameAlarm = s.Plain.Foreground(lipgloss.Color(alarmFrame.On(s.Dark)))
	}
	return t
}

// usual puts the colors that the scalper has always had over those of the standard theme.
// They stay as they are with 256 colors. With 16 the nearest ones cannot be read, such as
// white on cyan for the chosen strike, so there they go by name as in every theme.
func usual(p prefs.Palette) prefs.Palette {
	p.Dim = prefs.Shade{Light: "#636C7A", Dark: "#8B93A1"}
	p.Key = prefs.Shade{Light: "#1D4ED8", Dark: "#8AB4F8"}
	p.Gain = prefs.Shade{Light: "#117A37", Dark: "#4CC38A"}
	p.Loss = alarmFrame
	p.Warn = prefs.Shade{Light: "#8A4B00", Dark: "#F2B84B"}
	p.Pick = prefs.Shade{Light: "#DCE6F9", Dark: "#27344D"}
	p.Border = prefs.Shade{Light: "#A9B0BC", Dark: "#4B5363"}
	return p
}

// mode is the block style of a mode: two different colors, and without color
// one is reversed and the other is not.
func (t theme) mode(m trade.Mode) lipgloss.Style {
	switch m {
	case trade.ModeLive:
		return t.live
	case trade.ModeSandbox:
		return t.sandbox
	}
	return t.quiet
}

// bar is the style of the whole line that says scalping is on.
func (t theme) bar(m trade.Mode) lipgloss.Style {
	if !t.colors {
		return t.live
	}
	return t.mode(m)
}

// side is the style of BUY and SELL.
func (t theme) side(s trade.Side) lipgloss.Style {
	if s == trade.Sell {
		return t.loss
	}
	return t.gain
}
