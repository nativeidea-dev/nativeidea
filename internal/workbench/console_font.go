package workbench

import (
	"maps"
	"math"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
)

const (
	consoleFontMinSize           = 6
	consoleFontMaxSize           = 72
	consoleFontMinRowHeight      = 16
	consoleFontMinWeight         = 100
	consoleFontMaxWeight         = 900
	consoleFontDefaultWeight     = core.FontWeight(400)
	consoleFontDefaultBoldWeight = core.FontWeight(700)
)

type consoleFontSpec struct {
	Family     string
	Size       core.Points
	RowHeight  core.Points
	Weight     core.FontWeight
	BoldWeight core.FontWeight
	Features   map[string]int
}

func (s consoleFontSpec) equal(other consoleFontSpec) bool {
	return s.Family == other.Family &&
		s.Size == other.Size &&
		s.RowHeight == other.RowHeight &&
		s.Weight == other.Weight &&
		s.BoldWeight == other.BoldWeight &&
		(s.Features == nil) == (other.Features == nil) &&
		maps.Equal(s.Features, other.Features)
}

func (s consoleFontSpec) textStyle() core.Style {
	return core.Style{
		FontFamily:   s.Family,
		FontSize:     s.Size,
		LineHeight:   s.RowHeight,
		FontWeight:   s.Weight,
		FontFeatures: s.Features,
	}
}

func (s consoleFontSpec) measureFont(italic bool) core.Font {
	return core.Font{
		Family:   s.Family,
		Size:     s.Size,
		Weight:   s.Weight,
		Italic:   italic,
		Features: s.Features,
	}
}

func consoleFontRowHeight(size int) core.Points {
	return core.Points(max(consoleFontMinRowHeight, int(math.Round(float64(size)*1.5))))
}

func consoleFontWeight(weight int, fallback core.FontWeight) core.FontWeight {
	if weight <= 0 {
		return fallback
	}
	return core.FontWeight(min(consoleFontMaxWeight, max(consoleFontMinWeight, weight)))
}

func consoleFontFamilyStack(primary, fallback string) string {
	family := strings.TrimSpace(primary)
	if family == "" {
		family = codeFont
	}
	if fb := strings.TrimSpace(fallback); fb != "" {
		return family + ", " + fb + ", " + core.FontMonospace
	}
	return family + ", " + core.FontMonospace
}

func resolveConsoleFont(term terminalPreferences, editor editorFontPreferences) consoleFontSpec {
	var family, fallback string
	var rawSize int
	weight := consoleFontDefaultWeight
	boldWeight := consoleFontDefaultBoldWeight

	if term.UseEditorFont {
		family = editor.Family
		fallback = strings.TrimSpace(term.FontFallback)
		if fallback == "" {
			fallback = editor.Fallback
		}
		rawSize = editor.Size
		weight = consoleFontWeight(editor.MainWeight, consoleFontDefaultWeight)
		boldWeight = consoleFontWeight(editor.BoldWeight, consoleFontDefaultBoldWeight)
	} else {
		family = term.FontFamily
		fallback = term.FontFallback
		rawSize = term.FontSize
	}

	size := min(consoleFontMaxSize, max(consoleFontMinSize, rawSize))
	return consoleFontSpec{
		Family:     consoleFontFamilyStack(family, fallback),
		Size:       core.Points(size),
		RowHeight:  consoleFontRowHeight(size),
		Weight:     weight,
		BoldWeight: boldWeight,
		Features:   editor.fontFeatures(),
	}
}

func (w *workbench) currentConsoleFont() consoleFontSpec {
	root := ""
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
	}
	return resolveConsoleFont(w.effectiveTerminalPreferences(root), w.currentEditorFont.Get())
}
