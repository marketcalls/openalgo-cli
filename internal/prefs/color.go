package prefs

import (
	"fmt"
	"math"
	"strconv"
)

// rgb returns the parts of a color such as "#1A2B3C", from 0 to 255.
func rgb(color string) (r, g, b float64, ok bool) {
	if len(color) != 7 || color[0] != '#' {
		return 0, 0, 0, false
	}
	n, err := strconv.ParseUint(color[1:], 16, 32)
	return float64(n >> 16), float64(n >> 8 & 0xFF), float64(n & 0xFF), err == nil
}

// linear is the amount of light that a part of a color stands for, from 0 to 1.
func linear(part float64) float64 {
	if part /= 255; part > 0.04045 {
		return math.Pow((part+0.055)/1.055, 2.4)
	}
	return part / 12.92
}

// bright is the relative luminance that the web accessibility guidelines define.
func bright(color string) float64 {
	r, g, b, _ := rgb(color)
	return 0.2126*linear(r) + 0.7152*linear(g) + 0.0722*linear(b)
}

// contrast is the ratio of the same guidelines: 1 for equal colors and 21 for black on
// white. They ask for 4.5 for text, or 7 at best, and for 3 at the very least.
func contrast(a, b string) float64 {
	x, y := bright(a)+0.05, bright(b)+0.05
	return max(x, y) / min(x, y)
}

// look places a color in a space where colors that look alike are close together (OKLab):
// how light it is, and how far to red or green and to yellow or blue.
func look(color string) (place [3]float64) {
	r, g, b, _ := rgb(color)
	r, g, b = linear(r), linear(g), linear(b)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return [3]float64{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

// apart is how different two colors look: 0 for equal ones and 1 for black and white.
func apart(a, b string) float64 {
	sum, other := 0.0, look(b)
	for i, x := range look(a) {
		sum += (x - other[i]) * (x - other[i])
	}
	return math.Sqrt(sum)
}

// Of256 returns the number of the color that looks most like another one, for a
// terminal that knows 256 colors and no others. The first 16 are left out, because each
// user has different ones.
func Of256(color string) int {
	best, least := 0, math.Inf(1)
	for n := 16; n < 256; n++ {
		if d := apart(color, color256(n)); d < least {
			best, least = n, d
		}
	}
	return best
}

// color256 is one of the 256 colors, from number 16 on: a cube of 6 by 6 by 6, and then
// 24 grays.
func color256(n int) string {
	if n >= 232 {
		gray := 8 + 10*(n-232)
		return fmt.Sprintf("#%02X%02X%02X", gray, gray, gray)
	}
	steps := [6]int{0x00, 0x5F, 0x87, 0xAF, 0xD7, 0xFF}
	n -= 16
	return fmt.Sprintf("#%02X%02X%02X", steps[n/36], steps[n/6%6], steps[n%6])
}
