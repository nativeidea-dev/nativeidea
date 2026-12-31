package workbench

import (
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
	"github.com/nativeidea-dev/nativeidea/resources"
)

const (
	uiFont               = resources.InterfaceFont
	codeFont             = resources.CodeFont
	bodySize             = 13
	labelSize            = 12
	tinySize             = 11
	querySize            = 15
	codeLine             = 22
	defaultAccent uint32 = 0x3871e1
	// systemAccent selects the live OS accent color reported by core.Env.AccentColor.
	systemAccent uint32 = 1 << 24
	// StripeToolbar.Button.width with a visible tool name.
	namedStripeWidth = 56
)

type density struct {
	header, tabs, tab, tabPadding, row, status, gap, radius, stripe, control core.Points
	namedStripeHeight                                                        core.Points
}

var (
	regular = density{header: 40, tabs: 40, tab: 28, tabPadding: 8, row: 24, status: 30, gap: 6, radius: 10, stripe: 30, control: 28, namedStripeHeight: 44}
	compact = density{header: 32, tabs: 32, tab: 24, tabPadding: 6, row: 22, status: 24, gap: 4, radius: 8, stripe: 24, control: 24, namedStripeHeight: 40}
	fill    = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MinHeight: core.Pt(0)}
	row     = core.Style{Direction: core.Row, AlignItems: core.AlignCenter}
	center  = core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}
)

// The first three numbers are the core.Appearance values saved by earlier builds.
type appearanceSetting uint8

const (
	followSystem appearanceSetting = iota
	islandsLight
	islandsDark
	highContrast
	solarizedLight
	solarizedDark
)

type preferredThemes struct {
	Light, Dark appearanceSetting
}

var defaultPreferredThemes = preferredThemes{Light: islandsLight, Dark: islandsDark}

func (p preferredThemes) theme(dark bool) appearanceSetting {
	chosen, fallback := p.Light, islandsLight
	if dark {
		chosen, fallback = p.Dark, islandsDark
	}
	if chosen < islandsLight || chosen > solarizedDark {
		return fallback
	}
	return chosen
}

var themeOrder = [...]appearanceSetting{islandsLight, islandsDark, highContrast, solarizedLight, solarizedDark, followSystem}

var themeOptions = [...]struct {
	id    string
	label func(locales.Messages) string
}{
	followSystem:   {"system", locales.Messages.SystemTheme},
	islandsLight:   {"light", locales.Messages.IslandsLight},
	islandsDark:    {"dark", locales.Messages.IslandsDark},
	highContrast:   {"high-contrast", locales.Messages.HighContrast},
	solarizedLight: {"solarized-light", locales.Messages.SolarizedLight},
	solarizedDark:  {"solarized-dark", locales.Messages.SolarizedDark},
}

// Each row follows the five concrete schemes in the order above.
var schemeColors = map[string][5]uint32{
	"fileColor.blue":   {0x3b92b8, 0x3b92b8, 0x3b92b8, 0x3b92b8, 0x3b92b8},
	"fileColor.green":  {0x5fad65, 0x5fad65, 0x5fad65, 0x5fad65, 0x5fad65},
	"fileColor.orange": {0xe08855, 0xe08855, 0xe08855, 0xe08855, 0xe08855},
	"fileColor.rose":   {0xe06c88, 0xe06c88, 0xe06c88, 0xe06c88, 0xe06c88},
	"fileColor.violet": {0x955ae0, 0x955ae0, 0x955ae0, 0x955ae0, 0x955ae0},
	"fileColor.yellow": {0xd4b106, 0xd4b106, 0xd4b106, 0xd4b106, 0xd4b106},
	"fileColor.gray":   {0x8c8c8c, 0x8c8c8c, 0x8c8c8c, 0x8c8c8c, 0x8c8c8c},
	//                 Islands Light, Islands Dark, High Contrast, Solarized Light, Solarized Dark
	"background":            {0xe9eaee, 0x26282c, 0x1a1b1e, 0xeee8d5, 0x073642},
	"surface":               {0xffffff, 0x191a1c, 0x000000, 0xfdf6e3, 0x002b36},
	"raised":                {0xf7f8f9, 0x212326, 0x0e0f11, 0xeee8d5, 0x073642},
	"activeControl":         {0xdddfe4, 0x40434a, 0x30343c, 0xe4ddc8, 0x0b4053},
	"dialog":                {0xf7f8f9, 0x191a1c, 0x0e0f11, 0xfdf6e3, 0x002b36},
	"popup":                 {0xffffff, 0x26282c, 0x111214, 0xfdf6e3, 0x073642},
	"popupBorder":           {0xd1d3d9, 0x33353b, 0x73767f, 0xbab19a, 0x2e6b7c},
	"line":                  {0xe9eaee, 0x26282c, 0x555861, 0xd8d1bc, 0x134957},
	"border":                {0xd1d3d9, 0x40434a, 0x8b8e95, 0xc4bca5, 0x265e6e},
	"text":                  {0x000000, 0xd1d3d9, 0xe3e4e8, 0x4b6269, 0xa2b2b3},
	"strong":                {0x000000, 0xdfe1e5, 0xffffff, 0x073642, 0xeee8d5},
	"secondary":             {0x5f6269, 0x9fa2a8, 0xccced3, 0x586e75, 0x8a9c9e},
	"textMuted":             {0x6c707e, 0x8c8f95, 0xb6b8be, 0x6f8389, 0x73888d},
	"subtle":                {0x73767c, 0x73767c, 0xa5a8b0, 0x839496, 0x62777d},
	"faint":                 {0x9fa2a8, 0x5f6269, 0x9fa2a9, 0x9aa6a6, 0x546a71},
	"icon":                  {0x6c707e, 0xced0d6, 0xe3e4e8, 0x586e75, 0x93a1a1},
	"checkboxBorder":        {0xa8adbd, 0x5f6269, 0x9fa2a9, 0x8d9b9c, 0x5f767d},
	"accent":                {0x3871e1, 0x3871e1, 0x8fb3ff, 0x1e7bc0, 0x1e7bc0},
	"accentText":            {0xffffff, 0xffffff, 0x000000, 0xffffff, 0xffffff},
	"link":                  {0x2f5eb9, 0x71a1fe, 0xa7c5ff, 0x268bd2, 0x268bd2},
	"linkHover":             {0x2e4d89, 0x92b7ff, 0xd0dffe, 0x2aa198, 0x2aa198},
	"danger":                {0xc54e58, 0xf57e84, 0xff9b9f, 0xdc322f, 0xdc322f},
	"warning":               {0xa56906, 0xd59637, 0xf2c55c, 0xb58900, 0xb58900},
	"success":               {0x338555, 0x6db083, 0x8ec39d, 0x859900, 0x859900},
	"diagnosticError":       {0xf50000, 0xfa6675, 0xff6b78, 0xdc322f, 0xdc322f},
	"diagnosticWarning":     {0xf2bf57, 0xf2c55c, 0xffd36b, 0xb58900, 0xb58900},
	"diagnosticWeakWarning": {0xb8bcc4, 0x857042, 0xb39500, 0x93a1a1, 0x586e75},
	"diagnosticTypo":        {0x3d9950, 0x7ec482, 0x6cbb7d, 0x859900, 0x859900},
	"vcsAdded":              {0x067d17, 0x73bd79, 0x8ed694, 0x859900, 0x859900},
	"vcsModified":           {0x0033b3, 0x70aeff, 0x92c3ff, 0x268bd2, 0x268bd2},
	"vcsDeleted":            {0x6c707e, 0x6f737a, 0xa5a8ae, 0x657b83, 0x839496},
	"vcsUntracked":          {0xb23247, 0xe88f89, 0xffaaa5, 0xcb4b16, 0xcb4b16},
	"vcsConflict":           {0xde1b2e, 0xde6a66, 0xff8f8a, 0xdc322f, 0xdc322f},
	"vcsIgnored":            {0x8c4f00, 0xd69a6b, 0xe5b48c, 0xb58900, 0xb58900},
	"debugVariableName":     {0x871094, 0xc77dbb, 0xff9bee, 0x6c71c4, 0x6c71c4},
	"debugNumber":           {0x1750eb, 0x2aacb8, 0x4fd0dc, 0xcb4b16, 0xcb4b16},
	"info":                  {0x3871e1, 0x548af7, 0x92b7ff, 0x268bd2, 0x268bd2},
	"annotation":            {0x9e880d, 0xb3ae60, 0xd6d17a, 0xcb4b16, 0xcb4b16},
	"selection":             {0xd0dffe, 0x2a4371, 0x1f3a73, 0xc2d3d4, 0x10506d},
	"toolbarSelected":       {0xd0dffe, 0x2e4d89, 0x2a4b8f, 0xc2d3d4, 0x10506d},
	"toolbarSelectedHover":  {0xbdd3ff, 0x2f5eb9, 0x3560b0, 0xc2d3d4, 0x10506d},
	"inactiveRow":           {0xe9eaee, 0x33353b, 0x33353b, 0xe4ddc8, 0x0b4053},
	"tabFill":               {0xe3ebfe, 0x233558, 0x1f3a73, 0xc2d3d4, 0x10506d},
	"tabEdge":               {0xa7c5ff, 0x2e4d89, 0x8fb3ff, 0x268bd2, 0x268bd2},
	"inactiveTabFill":       {0xe9eaee, 0x26282c, 0x26282c, 0xeee8d5, 0x073642},
	"inactiveTabEdge":       {0xd1d3d9, 0x40434a, 0x6f737a, 0xcdc6b1, 0x1a505f},
	"goFile":                {0x3574f0, 0x548af7, 0x92b7ff, 0x268bd2, 0x268bd2},
	// Editor scheme roles. Tree and tab selections have their own colours.
	"editorSurface":         {0xffffff, 0x191a1c, 0x000000, 0xfdf6e3, 0x002b36},
	"editorGutterBorder":    {0xebecf0, 0x26282c, 0x555861, 0xe3dcc7, 0x0d3f4d},
	"editorText":            {0x080808, 0xbcbec4, 0xe3e4e8, 0x4b6269, 0x93a1a1},
	"caret":                 {0x000000, 0xced0d6, 0xffffff, 0x1e7bc0, 0x268bd2},
	"currentLine":           {0xf5f8fe, 0x1f2024, 0x131418, 0xf4eedb, 0x073642},
	"gutter":                {0xaeb3c2, 0x4b5059, 0x8b8e95, 0x93a1a1, 0x586e75},
	"currentLineNumber":     {0x767a8a, 0xa1a3ab, 0xe3e4e8, 0x586e75, 0xa2b2b3},
	"indentGuide":           {0xebecf0, 0x323438, 0x45474d, 0xe5dec9, 0x0f4250},
	"editorSelection":       {0xa6d2ff, 0x214283, 0x2a5bb8, 0xc2dce8, 0x165a75},
	"editorSelectionText":   {0x080808, 0xbcbec4, 0xe3e4e8, 0x073642, 0xeee8d5},
	"syntaxKeyword":         {0x0033b3, 0xcf8e6d, 0xe8a885, 0x859900, 0x859900},
	"syntaxString":          {0x067d17, 0x6aab73, 0x8ccc94, 0x2aa198, 0x2aa198},
	"syntaxDocstring":       {0x067d17, 0x5f826b, 0x8fb89c, 0x2aa198, 0x2aa198},
	"syntaxNumber":          {0x1750eb, 0x2aacb8, 0x4fd0dc, 0x2aa198, 0x2aa198},
	"syntaxComment":         {0x8c8c8c, 0x7a7e85, 0xa5a9b0, 0x93a1a1, 0x586e75},
	"syntaxDocComment":      {0x8c8c8c, 0x5f826b, 0x8fb89c, 0x93a1a1, 0x586e75},
	"editorUsageHint":       {0x868a91, 0x868a91, 0xa5a8ae, 0x657b83, 0x839496},
	"editorInlayText":       {0x73767c, 0x868a91, 0xccced3, 0x657b83, 0x839496},
	"editorInlayBackground": {0xededed, 0x393b40, 0x33353b, 0xe9e2ce, 0x0c4250},
	"syntaxFunction":        {0x00627a, 0x56a8f5, 0x7cc0ff, 0x268bd2, 0x268bd2},
	"syntaxFunctionCall":    {0x080808, 0xbcbec4, 0xe3e4e8, 0x268bd2, 0x268bd2},
	"syntaxShellCommand":    {0x0073bf, 0xc57633, 0xc57633, 0x268bd2, 0x268bd2},
	"syntaxType":            {0x000000, 0xbcbec4, 0xe3e4e8, 0xb58900, 0xb58900},
	"syntaxInterface":       {0x000000, 0xbcbec4, 0xe3e4e8, 0xb58900, 0xb58900},
	"syntaxAbstractClass":   {0x000000, 0xbcbec4, 0xe3e4e8, 0xb58900, 0xb58900},
	"syntaxEnum":            {0x000000, 0xbcbec4, 0xe3e4e8, 0xb58900, 0xb58900},
	"syntaxTypeParameter":   {0x000000, 0xbcbec4, 0xe3e4e8, 0xb58900, 0xb58900},
	"syntaxBuiltin":         {0x000080, 0x8888c6, 0xb0b0f0, 0x2aa198, 0x2aa198},
	"syntaxProperty":        {0x871094, 0xc77dbb, 0xe0a0d6, 0x268bd2, 0x268bd2},
	"syntaxStaticField":     {0x871094, 0xc77dbb, 0xe0a0d6, 0x268bd2, 0x268bd2},
	"syntaxConstant":        {0x871094, 0xc77dbb, 0xe0a0d6, 0x2aa198, 0x2aa198},
	"syntaxEscape":          {0x0037a6, 0xcf8e6d, 0xe8a885, 0xdc322f, 0xdc322f},
	"syntaxRegexp":          {0x264eff, 0x42c3d4, 0x6ad8e6, 0x2aa198, 0x2aa198},
	"syntaxDecorator":       {0x9e880d, 0xb3ae60, 0xd6d17a, 0xcb4b16, 0xcb4b16},
	"syntaxTag":             {0x0033b3, 0xd5b778, 0xecd39a, 0x268bd2, 0x268bd2},
	"syntaxAttribute":       {0x174ad4, 0xbcbec4, 0xe3e4e8, 0xcb4b16, 0xcb4b16},
	"syntaxLink":            {0x006dcc, 0x548af7, 0x8fb3ff, 0x268bd2, 0x268bd2},
	"syntaxMarkupHeading":   {0x871094, 0xcf8e6d, 0xe8a885, 0x268bd2, 0x268bd2},
	"syntaxMarkupCode":      {0x067d17, 0x6aab73, 0x8ccc94, 0x2aa198, 0x2aa198},
	"syntaxPunctuation":     {0x080808, 0xbcbec4, 0xe3e4e8, 0x657b83, 0x839496},
	"syntaxVariable":        {0x080808, 0xbcbec4, 0xe3e4e8, 0x268bd2, 0x268bd2},
	"syntaxSelf":            {0x94558d, 0x94558d, 0xd08ac8, 0xdc322f, 0xdc322f},
	"syntaxPackage":         {0x080808, 0xbcbec4, 0xe3e4e8, 0x657b83, 0x839496},
	"syntaxBuiltinType":     {0x000080, 0x8888c6, 0xb0b0f0, 0x2aa198, 0x2aa198},
	"syntaxMagic":           {0xb200b2, 0xb200b2, 0xf080f0, 0x2aa198, 0x2aa198},
	"syntaxKeywordArg":      {0x660099, 0xaa4926, 0xe0805c, 0xdc322f, 0xdc322f},
	"syntaxPythonFString":   {0x067d17, 0xa5c261, 0x8ccc94, 0x2aa198, 0x2aa198},
	"syntaxPythonBytes":     {0x067d17, 0xa5c261, 0x8ccc94, 0x2aa198, 0x2aa198},
	"syntaxDocTag":          {0x8c8c8c, 0x67a37c, 0x8fcca3, 0x859900, 0x859900},
	"syntaxDocTagValue":     {0x3d3d3d, 0xabadb3, 0xd2d4d9, 0x268bd2, 0x268bd2},
	"syntaxDocMarkup":       {0x8c8c8c, 0x68a67e, 0x90c9a3, 0x93a1a1, 0x586e75},
	"syntaxLifetime":        {0x9e880d, 0xb3ae60, 0xd6d17a, 0xcb4b16, 0xcb4b16},
	"syntaxMacro":           {0x9e880d, 0xb3ae60, 0xd6d17a, 0xcb4b16, 0xcb4b16},
	"syntaxPreprocessor":    {0x0033b3, 0xcf8e6d, 0xe8a885, 0x859900, 0x859900},
	"syntaxInvalid":         {0xf50000, 0xf75464, 0xff8a95, 0xdc322f, 0xdc322f},
	"syntaxTodo":            {0x008dde, 0x8bb33d, 0xaad35a, 0xd33682, 0xd33682},
	// Solarized search fills mix its yellow into the editor surface at 22% and 36%.
	"searchMatch":        {0xfcd47e, 0x114957, 0x146a7d, 0xeddeb1, 0x28402a},
	"currentSearchMatch": {0xf2bf57, 0x165e70, 0x1d8aa3, 0xe3cf91, 0x414d23},
	"matchingBracket":    {0x93d9d9, 0x43454a, 0x55585f, 0xc2d3d4, 0x10506d},
	"diffModified":       {0xc2d8f2, 0x385570, 0x1a3d89, 0xc2d3d4, 0x10506d},
	"diffInserted":       {0xbee6be, 0x294436, 0x00400f, 0xdde1b9, 0x2b482a},
	"diffDeleted":        {0xd6d6d6, 0x484a4a, 0x4d2e08, 0xe2daca, 0x1e4754},
	"debugLine":          {0xd4e2ff, 0x2a5091, 0x1b2c52, 0xd5decf, 0x08323c},
	"debugInline":        {0x868a91, 0x868a91, 0xa5a8ae, 0x657b83, 0x839496},
}

var (
	islandsTheme   = nativeTheme(islandsLight, islandsDark)
	contrastTheme  = nativeTheme(islandsLight, highContrast)
	solarizedTheme = nativeTheme(solarizedLight, solarizedDark)
)

func nativeTheme(light, dark appearanceSetting) *core.Theme {
	t := core.DefaultTheme()
	t.Sans, t.Mono, t.Radius = uiFont, codeFont, 4
	light.populate(&t.Light)
	dark.populate(&t.Dark)
	return t
}

func (s appearanceSetting) populate(p *core.Palette) {
	for name, colors := range schemeColors {
		p.SetColor(name, core.RGB(colors[s-islandsLight]))
	}
	p.Focus, p.Colors["accentFill"] = p.Accent, p.Accent
	p.AccentHover = ui.Mix(p.Accent, p.Colors["strong"], .14)
	p.AccentPressed = ui.Mix(p.Accent, p.Colors["strong"], .24)
	p.Colors["field"], p.Colors["fieldBorder"] = p.Surface, p.Border
	p.Colors["diagnosticWarningBackground"] = core.Transparent
	p.Colors["islandBorder"] = core.Transparent
	// Override NSGo DefaultTheme auxiliary and shadcn roles so built-in ui.*
	// controls never leak neutral cool-gray or neutral-dark surfaces into
	// Solarized or High Contrast themes.
	p.Colors["inset"] = p.Colors["raised"]
	p.Colors["track"] = p.Text.Faded(0.26)
	p.Colors["knob"] = p.Surface
	p.Colors["code"] = p.Text
	p.Colors["light"] = p.Colors["strong"]
	p.Colors["onLight"] = p.Surface
	p.Colors["down"] = p.Danger
	p.Colors["foreground"] = p.Text
	p.Colors["card"] = p.Surface
	p.Colors["card-foreground"] = p.Text
	p.Colors["popover"] = p.Colors["popup"]
	p.Colors["popover-foreground"] = p.Text
	p.Colors["primary"] = p.Accent
	p.Colors["primary-foreground"] = p.AccentText
	p.Colors["secondary-foreground"] = p.Text
	p.Colors["muted"] = p.Colors["raised"]
	p.Colors["muted-foreground"] = p.TextMuted
	p.Colors["accent-foreground"] = p.AccentText
	p.Colors["destructive"] = p.Danger
	p.Colors["input"] = p.Border
	p.Colors["ring"] = p.Focus
	p.Colors["sidebar"] = p.Colors["raised"]
	p.Colors["sidebar-foreground"] = p.Text
	p.Colors["sidebar-primary"] = p.Accent
	p.Colors["sidebar-primary-foreground"] = p.AccentText
	p.Colors["sidebar-accent"] = p.Selection
	p.Colors["sidebar-accent-foreground"] = p.Colors["strong"]
	p.Colors["sidebar-border"] = p.Colors["line"]
	p.Colors["sidebar-ring"] = p.Focus
	switch s {
	case islandsLight:
		p.Colors["diagnosticWarning"] = core.Transparent
		p.Colors["diagnosticWarningBackground"] = core.RGB(0xfcf4d4)
		p.Colors["dialogRim"], p.Colors["dialogNearShadow"], p.Colors["dialogFarShadow"] = ui.Black(.1), ui.Black(.1), ui.Black(.2)
		p.Colors["popupShadow"] = ui.Black(.12)
		p.SurfaceHover, p.SurfacePressed = ui.Black(.07), ui.Black(.125)
		p.Colors["treeHover"], p.Scrollbar = ui.Black(.03), ui.Black(.2)
	case islandsDark:
		p.Colors["dialogRim"], p.Colors["dialogNearShadow"], p.Colors["dialogFarShadow"] = ui.Black(.6), ui.Black(.35), ui.Black(.45)
		p.Colors["popupShadow"] = ui.Black(.45)
		p.SurfaceHover, p.SurfacePressed = ui.White(.09), ui.White(.16)
		p.Colors["treeHover"], p.Scrollbar = ui.White(.063), ui.White(.2)
	case highContrast:
		p.Colors["islandBorder"] = core.RGB(0x63666f)
		p.Colors["dialogRim"], p.Colors["dialogNearShadow"], p.Colors["dialogFarShadow"] = ui.Black(.6), ui.Black(.35), ui.Black(.45)
		p.Colors["popupShadow"] = ui.Black(.45)
		p.SurfaceHover, p.SurfacePressed = ui.White(.14), ui.White(.22)
		p.Colors["treeHover"], p.Scrollbar = ui.White(.1), ui.White(.3)
	case solarizedLight, solarizedDark:
		p.Colors["diagnosticWarningBackground"] = ui.Mix(p.Colors["editorSurface"], p.Colors["diagnosticWarning"], .12)
		p.Colors["dialogNearShadow"] = ui.Black(.2)
		p.Colors["popupShadow"] = ui.Black(.14)
		p.SurfaceHover, p.SurfacePressed = p.Colors["inactiveRow"], p.Selection
		p.Colors["treeHover"], p.Scrollbar = p.SurfaceHover, p.Text.Faded(.24)
	}
}

func dialogShadows(p core.Palette) []core.BoxShadow {
	c := p.Colors
	if _, layered := c["dialogFarShadow"]; !layered {
		return []core.BoxShadow{ui.Shadow(0, 10, 36, 0, c["dialogNearShadow"])}
	}
	return []core.BoxShadow{ui.Shadow(0, 0, 0, .5, c["dialogRim"]), ui.Shadow(0, 10, 24, 0, c["dialogNearShadow"]), ui.Shadow(0, 24, 72, 0, c["dialogFarShadow"])}
}

func balloonShadows(p core.Palette) []core.BoxShadow {
	if shadow := p.Colors["popupShadow"]; shadow != 0 {
		return []core.BoxShadow{ui.Shadow(0, 8, 24, 0, shadow)}
	}
	return dialogShadows(p)
}

func resolveAccentRGB(cx *core.Scope, accent uint32) uint32 {
	if accent != systemAccent {
		return accent
	}
	if cx != nil {
		if c := cx.Env().AccentColor(); c != 0 {
			return uint32(c) >> 8
		}
	}
	return defaultAccent
}

func (w *workbench) applyAppearance(cx *core.Scope) {
	// Keep Env.Dark tied to the system, including while Settings previews synchronization.
	accent := resolveAccentRGB(cx, w.accent.Get())
	theme, appearance := workbenchTheme(w.activeTheme(cx), accent, w.appearanceAccessibility.Get().RedGreenVision)
	if w.currentAppearance() != followSystem {
		merged := w.mergedUIThemes(w.customUIThemes.Get())
		if imported, ok := merged[w.uiThemeID.Get()]; ok &&
			ideaUIThemeAvailable(w.uiThemeID.Get(), merged, w.uiThemePlugins.Get()) {
			theme, appearance = ideaUIThemePalette(imported, accent, w.appearanceAccessibility.Get().RedGreenVision)
		}
	}
	cx.SetTheme(theme)
	cx.SetSubtreeAppearance(appearance)
}

func workbenchTheme(scheme appearanceSetting, accent uint32, redGreen bool) (*core.Theme, core.Appearance) {
	theme, appearance := islandsTheme, core.AppearanceLight
	switch scheme {
	case islandsDark:
		appearance = core.AppearanceDark
	case highContrast:
		theme, appearance = contrastTheme, core.AppearanceDark
	case solarizedLight:
		theme = solarizedTheme
	case solarizedDark:
		theme, appearance = solarizedTheme, core.AppearanceDark
	}
	if accent != defaultAccent || redGreen {
		theme = theme.Clone()
	}
	if redGreen {
		theme.Light.SetColor("vcsAdded", core.RGB(0x0a5bd1))
		theme.Dark.SetColor("vcsAdded", core.RGB(0x5ea4f2))
		theme.Light.SetColor("vcsModified", core.RGB(0x8c5a00))
		theme.Dark.SetColor("vcsModified", core.RGB(0xd6a24a))
		theme.Light.SetColor("success", core.RGB(0x1f66cc))
		theme.Dark.SetColor("success", core.RGB(0x6aa6f0))
		if scheme == followSystem || scheme == islandsLight || scheme == islandsDark {
			theme.Light.SetColor("syntaxKeyword", core.RGB(0x00428c))
			theme.Light.SetColor("syntaxString", core.RGB(0x6a84db))
			theme.Light.SetColor("syntaxNumber", core.RGB(0x3777e6))
			theme.Light.SetColor("syntaxConstant", core.RGB(0x004b9f))
			theme.Light.SetColor("syntaxProperty", core.RGB(0x004b9f))
			theme.Light.SetColor("syntaxStaticField", core.RGB(0x004b9f))
			theme.Light.SetColor("syntaxFunction", core.RGB(0x121314))
			theme.Light.SetColor("syntaxDecorator", core.RGB(0x3381ff))
			theme.Light.SetColor("syntaxTodo", core.RGB(0x3777e6))
			theme.Light.SetColor("syntaxInvalid", core.RGB(0xd95716))
			theme.Light.SetColor("syntaxMarkupHeading", core.RGB(0x00428c))
			theme.Light.SetColor("syntaxMarkupCode", core.RGB(0x6a84db))
			theme.Dark.SetColor("syntaxKeyword", core.RGB(0x597cc2))
			theme.Dark.SetColor("syntaxString", core.RGB(0x94907f))
			theme.Dark.SetColor("syntaxNumber", core.RGB(0x66a6ff))
			theme.Dark.SetColor("syntaxConstant", core.RGB(0x828eba))
			theme.Dark.SetColor("syntaxProperty", core.RGB(0x828eba))
			theme.Dark.SetColor("syntaxStaticField", core.RGB(0x828eba))
			theme.Dark.SetColor("syntaxFunction", core.RGB(0xd9af6c))
			theme.Dark.SetColor("syntaxDecorator", core.RGB(0x66a6ff))
			theme.Dark.SetColor("syntaxEscape", core.RGB(0x597cc2))
			theme.Dark.SetColor("syntaxTodo", core.RGB(0xbfa222))
			theme.Dark.SetColor("syntaxInvalid", core.RGB(0xbd693c))
			theme.Dark.SetColor("syntaxMarkupHeading", core.RGB(0x597cc2))
			theme.Dark.SetColor("syntaxMarkupCode", core.RGB(0x94907f))
		}
	}
	if accent != defaultAccent {
		for _, p := range []*core.Palette{&theme.Light, &theme.Dark} {
			p.Accent = core.RGB(accent)
			p.AccentHover = ui.Mix(p.Accent, p.Colors["strong"], .14)
			p.AccentPressed = ui.Mix(p.Accent, p.Colors["strong"], .24)
			p.Focus = p.Accent
			p.Colors["accentFill"] = p.Accent
		}
	}
	return theme, appearance
}

func (w *workbench) metrics() density {
	if w.compact.Get() {
		return compact
	}
	return regular
}

func (w *workbench) chromeIcon(icon glyph) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		size := core.Points(20)
		if w.compact.Get() {
			size = 16
		}
		return icons.View(icon, size, nil)
	})
}

func (w *workbench) interfaceStyle(size core.Points) core.Style {
	return core.Style{FontFamily: w.interfaceFont.Get().fontFamily(), FontSize: size + core.Points(w.uiSize()-bodySize)}
}

func (w *workbench) uiSize() int {
	if !w.interfaceFont.Get().Custom {
		return bodySize
	}
	return w.savedUISize()
}

func (w *workbench) savedUISize() int {
	return min(18, max(10, w.interfaceFontSize.Get()))
}

func (w *workbench) setUISize(size int) {
	if err := w.interfaceFontSize.Set(size); err != nil {
		w.storeSetting(err)
		return
	}
	w.storeSetting(w.interfaceFont.Update(func(p interfaceFontPreferences) interfaceFontPreferences {
		p.Custom = true
		return p
	}))
}

func (w *workbench) textStyle(size core.Points) core.Style {
	if w.compact.Get() {
		size--
	}
	return w.interfaceStyle(size)
}

func role(cx *core.Scope, name string) func() core.Color {
	return func() core.Color {
		p := cx.Palette()
		color, _ := p.Color(name)
		return color
	}
}

var semanticHoverStyle = core.Style{
	Color:        core.ThemeColor("icon"),
	Hover:        &core.Style{Background: core.ColorSurfaceHover, Color: core.ColorText},
	Active:       &core.Style{Background: core.ColorSurfacePressed},
	Disabled:     &core.Style{Color: core.ThemeColor("faint")},
	FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: -2, OutlineColor: core.ColorFocus},
}

func hoverStyle(_ *core.Scope) core.Style {
	return semanticHoverStyle
}

func splitHandleStyle(h base.ResizeHandleContext) core.Style {
	switch h.State {
	case base.HandlePressed, base.HandleDragging:
		return core.Style{Background: core.ColorAccent}
	case base.HandleHovered:
		return core.Style{Background: core.ColorBorder}
	default:
		return core.Style{Background: core.ThemeColor("line")}
	}
}

func dockHandleStyle(h base.ResizeHandleContext) core.Style {
	switch h.State {
	case base.HandlePressed, base.HandleDragging:
		return core.Style{Background: core.ColorAccent}
	case base.HandleHovered:
		return core.Style{Background: core.ColorBorder}
	default:
		return core.Style{Background: core.ColorBackground}
	}
}

type glyph = icons.Name

func iconButton(_ *core.Scope, id string, label func() string, icon glyph, size core.Points, action func()) base.Button {
	return base.Button{TestID: id, LabelFunc: label, OnPress: func(core.PressEvent) { action() },
		Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff},
		Style:   center.Merge(core.Style{Width: core.Pt(size), Height: core.Pt(size), CornerRadius: 6}).Merge(semanticHoverStyle),
		Tooltip: core.Text{ContentFunc: label}, Children: []core.Node{icons.View(icon, 16, nil)}}
}

func fileIcon(name string) glyph { return icons.File(name) }

var projectColours = [][2]uint32{
	{0xe08855, 0xe9806f}, {0xb08b14, 0xbb7f19}, {0xa1a359, 0x87aa59},
	{0x3b92b8, 0x6183ec}, {0x3574f0, 0x7a64f0}, {0xc84d8f, 0xa956cf},
	{0x955ae0, 0xa84de0}, {0x24a394, 0x279ccd}, {0x5fad65, 0x3d968b},
}

func projectColour(name string) [2]uint32 {
	var hash int32
	for _, c := range utf16.Encode([]rune(name)) {
		hash = hash*31 + int32(c)
	}
	index := int64(hash)
	if index < 0 {
		index = -index
	}
	return projectColours[index%int64(len(projectColours))]
}

func initials(name string) string {
	words := strings.FieldsFunc(name, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsNumber(c) })
	if len(words) == 0 {
		return "?"
	}
	first := []rune(words[0])
	result := first[:1:1]
	for _, c := range first[1:] {
		if unicode.IsUpper(c) {
			return strings.ToUpper(string(append(result, c)))
		}
	}
	if len(words) > 1 {
		result = append(result, []rune(words[len(words)-1])[0])
	}
	return strings.ToUpper(string(result))
}

func projectInitials(cx *core.Scope, name string, size, font core.Points, colors func() [2]uint32) core.Node {
	radius := core.Points(4)
	if size >= 24 {
		radius = 5
	}
	return core.View{Style: center.Merge(core.Style{Width: core.Pt(size), Height: core.Pt(size), CornerRadius: radius}),
		StyleFunc: func() core.Style {
			pair := colors()
			return core.Style{Gradients: []core.Gradient{core.LinearGradient(135, core.RGB(pair[0]), core.RGB(pair[1]))}}
		},
		Children: []core.Node{core.Text{Content: initials(name), Style: core.Style{FontFamily: uiFont, FontSize: font, FontWeight: ui.Semibold, Color: core.RGB(0xffffff)}}}}
}
