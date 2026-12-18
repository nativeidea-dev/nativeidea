package resources

import "embed"

const (
	InterfaceFont            = "Inter"
	CodeFont                 = "JetBrains Mono"
	CodeFontWithoutLigatures = "NativeIDEA Mono"
)

//go:embed fonts/*.ttf
var Fonts embed.FS
