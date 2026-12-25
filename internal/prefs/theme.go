package prefs

// Shade is one color of a theme: for a light and for a dark ground, as "#RRGGBB".
type Shade struct{ Light, Dark string }

// On returns the one for a dark or a light ground.
func (s Shade) On(dark bool) string {
	if dark {
		return s.Dark
	}
	return s.Light
}

// Palette is the colors of one theme. Every color here is readable on the usual light
// or dark grounds of terminals, on Ground, and on Pick and Mark; a test checks the
// contrast.
type Palette struct {
	Name  string
	About string // what it looks like, in a few words
	// Ground and Text are the background and the ordinary text of the whole screen, as
	// "#RRGGBB". Both are "" for a theme that keeps those of the user's terminal. A
	// terminal whose colors cannot be set keeps its own as well, which is why a theme
	// with a Ground still has every Shade for both kinds.
	Ground, Text string

	Dim    Shade // captions, and what is old or matters less
	Key    Shade // names of keys, and the border of the focused pane
	Gain   Shade
	Loss   Shade
	Warn   Shade
	Border Shade
	Pick   Shade // the ground of the selected row
	Mark   Shade // the ground of a row that is selected in a pane without focus
	// Lines are for the indicators of a chart, in the order they were added.
	Lines [MaxIndicators]Shade
}

// Dark reports whether Ground is dark, which says the side of each Shade to use on it.
func (p Palette) Dark() bool { return contrast(p.Ground, "#FFFFFF") > contrast(p.Ground, "#000000") }

// The grounds of the blocks that say the mode and an alarm. They are not in a Palette, so
// that they look the same in every theme.
const (
	LiveGround    = "#F5A524"
	SandboxGround = "#1D4ED8"
	AlarmGround   = "#C01C28"
)

// The names of the themes.
const (
	ThemeStandard = "standard"
	ThemeContrast = "contrast" // stronger text, borders and rows
	// ThemeBlueOrange is for those who cannot tell red from green: gain is blue and
	// loss is orange.
	ThemeBlueOrange = "blue-orange"
	ThemeOcean      = "ocean"  // cool, with cyan
	ThemeForest     = "forest" // muted greens and earth
	ThemeDusk       = "dusk"   // violet
	ThemeEmber      = "ember"  // warm, with orange
	ThemeSlate      = "slate"  // nearly gray

	// These have a ground of their own.
	ThemeMidnight  = "midnight"
	ThemeGraphite  = "graphite"
	ThemeCoal      = "coal"
	ThemeMoss      = "moss"
	ThemePlum      = "plum"
	ThemeWalnut    = "walnut"
	ThemeLagoon    = "lagoon"
	ThemePaper     = "paper"
	ThemePorcelain = "porcelain"
	ThemeMist      = "mist"

	ThemePlain = "plain" // no colors at all
)

// Themes lists the names in the order of the menu, without those of the user's own.
// See Prefs.ThemeNames.
func Themes() []string {
	var names []string
	for _, p := range palettes {
		names = append(names, p.Name)
	}
	return append(names, ThemePlain)
}

// PaletteOf returns the colors of a theme of the program. ok is false for ThemePlain,
// which has none, and for a name that is not known, which gives the standard ones. See
// Prefs.Palette for the theme in use.
func PaletteOf(theme string) (p Palette, ok bool) {
	if theme == ThemePlain {
		return Palette{Name: ThemePlain, About: "no colors at all"}, false
	}
	for _, p := range palettes {
		if p.Name == theme {
			return p, true
		}
	}
	return palettes[0], false
}

var palettes = []Palette{
	{
		Name: ThemeStandard, About: "the usual colors",
		Dim: Shade{"#5C626C", "#A2A8B3"}, Key: Shade{"#285CC2", "#8CB4FD"},
		Gain: Shade{"#067138", "#67CD87"}, Loss: Shade{"#B92A28", "#FD9186"},
		Warn: Shade{"#855904", "#E1A956"}, Border: Shade{"#A7ADB9", "#565C66"},
		Pick: Shade{"#D3E0F7", "#2E3C55"}, Mark: Shade{"#E6EBF3", "#2E333C"},
		Lines: [MaxIndicators]Shade{{"#285CC2", "#8CB4FD"}, {"#8E5300", "#E9A45D"}, {"#7C3FC6", "#C29FFE"}, {"#066E65", "#5FC9BC"}},
	},
	{
		Name: ThemeContrast, About: "stronger text and rows",
		Dim: Shade{"#4D535D", "#B3B9C5"}, Key: Shade{"#194CB1", "#94B9FD"},
		Gain: Shade{"#055F2F", "#5FCF83"}, Loss: Shade{"#A61016", "#FF9F94"},
		Warn: Shade{"#714B04", "#E7AE5B"}, Border: Shade{"#868C97", "#707681"},
		Pick: Shade{"#C5D8FB", "#2A3F66"}, Mark: Shade{"#E1E8F4", "#2E3644"},
		Lines: [MaxIndicators]Shade{{"#194CB1", "#94B9FD"}, {"#794600", "#F0AA63"}, {"#6E2DB6", "#C8AAFE"}, {"#005D55", "#60CABD"}},
	},
	{
		Name: ThemeBlueOrange, About: "gain blue, loss orange",
		Dim: Shade{"#606168", "#A6A7AE"}, Key: Shade{"#8D419E", "#E190F3"},
		Gain: Shade{"#0560BA", "#81B7FD"}, Loss: Shade{"#9C4A00", "#FE9652"},
		Warn: Shade{"#706105", "#C9B553"}, Border: Shade{"#ABACB3", "#5A5B61"},
		Pick: Shade{"#DCDEF1", "#383A4E"}, Mark: Shade{"#E9EAF0", "#31323A"},
		Lines: [MaxIndicators]Shade{{"#8D419E", "#E190F3"}, {"#706105", "#C9B553"}, {"#0C6D6D", "#5BC8C8"}, {"#5F616D", "#B1B3C1"}},
	},
	{
		Name: ThemeOcean, About: "cool, with cyan",
		Dim: Shade{"#54656B", "#9AACB2"}, Key: Shade{"#026C7F", "#51C6E0"},
		Gain: Shade{"#087054", "#59CDA6"}, Loss: Shade{"#B1344A", "#FE8E98"},
		Warn: Shade{"#7C5D06", "#D7AE52"}, Border: Shade{"#9EB0B6", "#4E5E63"},
		Pick: Shade{"#C6E6F1", "#17424E"}, Mark: Shade{"#E2EDF0", "#28353A"},
		Lines: [MaxIndicators]Shade{{"#026C7F", "#51C6E0"}, {"#7C5D06", "#D7AE52"}, {"#5F54B6", "#ACA9FF"}, {"#366F29", "#8AC77D"}},
	},
	{
		Name: ThemeForest, About: "greens and earth",
		Dim: Shade{"#5E6558", "#A3AB9C"}, Key: Shade{"#406E20", "#93C576"},
		Gain: Shade{"#057146", "#6BCB97"}, Loss: Shade{"#A84229", "#FE9378"},
		Warn: Shade{"#7B5F01", "#D1B05D"}, Border: Shade{"#A8AFA1", "#565D50"},
		Pick: Shade{"#D7E5D0", "#324129"}, Mark: Shade{"#E7ECE5", "#2F352C"},
		Lines: [MaxIndicators]Shade{{"#406E20", "#93C576"}, {"#865900", "#DDAA60"}, {"#086A8D", "#6BC0E8"}, {"#9D407A", "#F38EC9"}},
	},
	{
		Name: ThemeDusk, About: "violet",
		Dim: Shade{"#645E70", "#A8A3B6"}, Key: Shade{"#7747B7", "#C29FFF"},
		Gain: Shade{"#086E4F", "#69CBA3"}, Loss: Shade{"#AE3251", "#FD8DA0"},
		Warn: Shade{"#885605", "#E1A862"}, Border: Shade{"#B0AABE", "#5E5869"},
		Pick: Shade{"#E3DAF8", "#403556"}, Mark: Shade{"#ECE8F3", "#34303C"},
		Lines: [MaxIndicators]Shade{{"#7747B7", "#C29FFF"}, {"#885605", "#E1A862"}, {"#0B6890", "#5DC0F6"}, {"#0B6E5B", "#67C9B1"}},
	},
	{
		Name: ThemeEmber, About: "warm, with orange",
		Dim: Shade{"#6B5F57", "#B1A49B"}, Key: Shade{"#9E4903", "#FB985D"},
		Gain: Shade{"#366D39", "#8BC58D"}, Loss: Shade{"#B92835", "#FD908E"},
		Warn: Shade{"#765F04", "#D0B252"}, Border: Shade{"#B8AAA1", "#655951"},
		Pick: Shade{"#F2DBC9", "#4E3621"}, Mark: Shade{"#F1E9E3", "#3A312A"},
		Lines: [MaxIndicators]Shade{{"#9E4903", "#FB985D"}, {"#016A81", "#62C3E0"}, {"#8B4A86", "#DF98D9"}, {"#58680E", "#ABBF6C"}},
	},
	{
		Name: ThemeSlate, About: "nearly gray",
		Dim: Shade{"#606264", "#A5A7A9"}, Key: Shade{"#4E647B", "#9FB7D0"},
		Gain: Shade{"#3A6C4D", "#8EC39F"}, Loss: Shade{"#964C48", "#ED9B94"},
		Warn: Shade{"#725F39", "#C6B289"}, Border: Shade{"#ABADB0", "#595B5D"},
		Pick: Shade{"#DBE0E6", "#373C42"}, Mark: Shade{"#E9EBEC", "#313335"},
		Lines: [MaxIndicators]Shade{{"#4E647B", "#9FB7D0"}, {"#765D3A", "#CBAF8A"}, {"#7D5482", "#CDA5D8"}, {"#3D6963", "#91BFB8"}},
	},
	{
		Name: ThemeMidnight, About: "dark blue ground",
		Ground: "#080F24", Text: "#D9DEEA",
		Dim: Shade{"#585E6B", "#A4AAB8"}, Key: Shade{"#47529F", "#9DACFF"},
		Gain: Shade{"#04633D", "#52CA8D"}, Loss: Shade{"#9F313A", "#FF9293"},
		Warn: Shade{"#715000", "#DCAE54"}, Border: Shade{"#A5ABB9", "#575D6A"},
		Pick: Shade{"#CAD9FF", "#323D5B"}, Mark: Shade{"#E1EAFE", "#2C3345"},
		Lines: [MaxIndicators]Shade{{"#47529F", "#9DACFF"}, {"#8B4602", "#EF9F66"}, {"#883C7A", "#E996D7"}, {"#016360", "#54C2BB"}},
	},
	{
		Name: ThemeGraphite, About: "dark gray ground",
		Ground: "#1D1E20", Text: "#D9DBDD",
		Dim: Shade{"#5C5E62", "#A8ABAE"}, Key: Shade{"#385D73", "#90B8D0"},
		Gain: Shade{"#2C603A", "#8CC296"}, Loss: Shade{"#8E413D", "#F29B94"},
		Warn: Shade{"#68531F", "#CAB47E"}, Border: Shade{"#A8ABAF", "#5A5D60"},
		Pick: Shade{"#D4DAE1", "#3A3F44"}, Mark: Shade{"#E6EAEF", "#303336"},
		Lines: [MaxIndicators]Shade{{"#385D73", "#90B8D0"}, {"#7B4E28", "#DAA87F"}, {"#684E7A", "#C3A8D9"}, {"#00625A", "#68C4B8"}},
	},
	{
		Name: ThemeCoal, About: "black ground, strong",
		Ground: "#060606", Text: "#F3F3F3",
		Dim: Shade{"#5A5F61", "#B0B7B9"}, Key: Shade{"#006271", "#3AD9F3"},
		Gain: Shade{"#006424", "#62E27D"}, Loss: Shade{"#A62A29", "#FF958A"},
		Warn: Shade{"#695403", "#ECC641"}, Border: Shade{"#A5ACAE", "#6A6F72"},
		Pick: Shade{"#C4DEE7", "#2B4148"}, Mark: Shade{"#DDECF2", "#283539"},
		Lines: [MaxIndicators]Shade{{"#006271", "#3AD9F3"}, {"#874901", "#FFB77C"}, {"#89368F", "#FAABFF"}, {"#3F6200", "#A7D477"}},
	},
	{
		Name: ThemeMoss, About: "dark green ground",
		Ground: "#121A10", Text: "#DCE2D4",
		Dim: Shade{"#5A6054", "#A6AD9F"}, Key: Shade{"#505F02", "#A5BC4D"},
		Gain: Shade{"#016342", "#5BCA98"}, Loss: Shade{"#973B1E", "#FD9878"},
		Warn: Shade{"#6C5200", "#D4B259"}, Border: Shade{"#A6AD9F", "#585F52"},
		Pick: Shade{"#CCDFC2", "#33432A"}, Mark: Shade{"#E1EDDB", "#2C3628"},
		Lines: [MaxIndicators]Shade{{"#505F02", "#A5BC4D"}, {"#814C03", "#E5A566"}, {"#125E82", "#76BAE2"}, {"#87406B", "#E99AC6"}},
	},
	{
		Name: ThemePlum, About: "dark purple ground",
		Ground: "#231128", Text: "#E6DCE8",
		Dim: Shade{"#665A6A", "#B3A7B7"}, Key: Shade{"#833E82", "#E498E1"},
		Gain: Shade{"#006249", "#55C9A2"}, Loss: Shade{"#9A3544", "#FE939C"},
		Warn: Shade{"#744F00", "#E1AD56"}, Border: Shade{"#B3A7B7", "#645968"},
		Pick: Shade{"#F0CEFB", "#503458"}, Mark: Shade{"#F7E3FE", "#3D2D42"},
		Lines: [MaxIndicators]Shade{{"#833E82", "#E498E1"}, {"#824C02", "#E7A461"}, {"#3B5697", "#90B2F9"}, {"#00645C", "#58C3B6"}},
	},
	{
		Name: ThemeWalnut, About: "dark brown ground",
		Ground: "#2C1B0F", Text: "#E8DED0",
		Dim: Shade{"#685C52", "#B5A89C"}, Key: Shade{"#804D00", "#E8A454"},
		Gain: Shade{"#2D6217", "#8BC477"}, Loss: Shade{"#9F3231", "#FE948C"},
		Warn: Shade{"#645500", "#CAB547"}, Border: Shade{"#B5A99D", "#665B50"},
		Pick: Shade{"#F2D4BE", "#513926"}, Mark: Shade{"#F8E6D9", "#3E3025"},
		Lines: [MaxIndicators]Shade{{"#804D00", "#E8A454"}, {"#056177", "#68BDD6"}, {"#78477B", "#D69FD9"}, {"#026548", "#6BC29E"}},
	},
	{
		Name: ThemeLagoon, About: "dark teal ground",
		Ground: "#002124", Text: "#D6E7E6",
		Dim: Shade{"#4E6263", "#98AFB0"}, Key: Shade{"#036361", "#3AC5C0"},
		Gain: Shade{"#086501", "#70C967"}, Loss: Shade{"#9D3438", "#FF9491"},
		Warn: Shade{"#6E5201", "#DBAF4E"}, Border: Shade{"#99AFB1", "#4C6061"},
		Pick: Shade{"#AEE3E9", "#0E454A"}, Mark: Shade{"#D0EFF3", "#1C373A"},
		Lines: [MaxIndicators]Shade{{"#036361", "#3AC5C0"}, {"#894801", "#EBA268"}, {"#564F98", "#ACAAFB"}, {"#8D3C67", "#F096C2"}},
	},
	{
		Name: ThemePaper, About: "light, warm ground",
		Ground: "#F6EEDF", Text: "#2D231B",
		Dim: Shade{"#64584E", "#B4A89C"}, Key: Shade{"#1F5596", "#7CB4FC"},
		Gain: Shade{"#07602B", "#79C68A"}, Loss: Shade{"#A3231E", "#FE9486"},
		Warn: Shade{"#744900", "#DEAC6C"}, Border: Shade{"#B1A499", "#665B50"},
		Pick: Shade{"#E2D2B7", "#493C25"}, Mark: Shade{"#EDE3D3", "#393225"},
		Lines: [MaxIndicators]Shade{{"#1F5596", "#7CB4FC"}, {"#854407", "#EAA16E"}, {"#7B3A8A", "#DD98ED"}, {"#035F5C", "#68C0BA"}},
	},
	{
		Name: ThemePorcelain, About: "light, white ground",
		Ground: "#F8FAFD", Text: "#171C25",
		Dim: Shade{"#555A65", "#A4AAB5"}, Key: Shade{"#5C33BC", "#B3A6FF"},
		Gain: Shade{"#025B2C", "#6AC886"}, Loss: Shade{"#A6011D", "#FE938D"},
		Warn: Shade{"#6D4700", "#DDAC65"}, Border: Shade{"#99A0AB", "#575D67"},
		Pick: Shade{"#D7D7F1", "#3C3C50"}, Mark: Shade{"#E8E8F8", "#32323E"},
		Lines: [MaxIndicators]Shade{{"#5C33BC", "#B3A6FF"}, {"#833E01", "#F19E6A"}, {"#00577C", "#4CBCF5"}, {"#015C4C", "#6BC1AA"}},
	},
	{
		Name: ThemeMist, About: "light, gray-green ground",
		Ground: "#D6E3E2", Text: "#152527",
		Dim: Shade{"#445558", "#9AAEB0"}, Key: Shade{"#04555D", "#68BFC8"},
		Gain: Shade{"#14551C", "#84C586"}, Loss: Shade{"#941C2C", "#FE9494"},
		Warn: Shade{"#6B4000", "#DFAC73"}, Border: Shade{"#8C9FA1", "#4E6062"},
		Pick: Shade{"#ACCDCC", "#264343"}, Mark: Shade{"#C7DADA", "#263636"},
		Lines: [MaxIndicators]Shade{{"#04555D", "#68BFC8"}, {"#7A4308", "#EBA177"}, {"#623989", "#C9A0F8"}, {"#154C8C", "#7CB5FD"}},
	},
}
