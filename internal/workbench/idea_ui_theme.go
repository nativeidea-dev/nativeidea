package workbench

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

const (
	maxIdeaUIThemeFileBytes    = 64 << 20
	maxIdeaUIThemeEntryBytes   = 8 << 20
	maxIdeaUIThemeTotalBytes   = 32 << 20
	maxIdeaUIThemeArchiveCount = 32
)

type importedIdeaUITheme struct {
	Name   string                `json:"name"`
	Base   appearanceSetting     `json:"base"`
	Colors map[string]core.Color `json:"colors"`
}

type importedIdeaUIThemePlugin struct {
	Name     string   `json:"name"`
	ThemeIDs []string `json:"themeIds"`
	Enabled  bool     `json:"enabled"`
}

type ideaUIThemeDocument struct {
	Name   string         `json:"name"`
	Dark   *bool          `json:"dark"`
	Colors map[string]any `json:"colors"`
	UI     any            `json:"ui"`
}

type ideaUIThemeColorMapping struct {
	role string
	keys []string
}

var ideaUIThemeColorMappings = []ideaUIThemeColorMapping{
	{role: "background", keys: []string{"MainWindow.background", "Panel.background"}},
	{role: "surface", keys: []string{"ToolWindow.background", "Panel.background"}},
	{role: "raised", keys: []string{"SidePanel.background", "ToolWindow.background", "MainToolbar.background"}},
	{role: "dialog", keys: []string{"Dialog.background", "Panel.background"}},
	{role: "popup", keys: []string{"Popup.background", "PopupMenu.background"}},
	{role: "popupBorder", keys: []string{"Popup.borderColor", "Popup.Border.color"}},
	{role: "border", keys: []string{"Borders.color", "Component.borderColor"}},
	{role: "line", keys: []string{"Borders.color"}},
	{role: "text", keys: []string{"Label.foreground", "List.foreground"}},
	{role: "strong", keys: []string{"Label.selectedForeground", "Label.foreground"}},
	{role: "secondary", keys: []string{"Label.infoForeground", "Component.infoForeground"}},
	{role: "textMuted", keys: []string{"Label.infoForeground", "Component.infoForeground", "Label.disabledForeground"}},
	{role: "faint", keys: []string{"Label.disabledForeground"}},
	{role: "icon", keys: []string{"Actions.*.iconColor", "Button.foreground"}},
	{role: "accent", keys: []string{"Button.default.startBackground", "Button.default.background", "Component.focusColor"}},
	{role: "accentFill", keys: []string{"Button.default.startBackground", "Button.default.background", "Component.focusColor"}},
	{role: "accentText", keys: []string{"Button.default.foreground"}},
	{role: "link", keys: []string{"Link.activeForeground", "Hyperlink.linkColor"}},
	{role: "danger", keys: []string{"Component.errorFocusColor"}},
	{role: "warning", keys: []string{"Component.warningFocusColor"}},
	{role: "success", keys: []string{"Banner.successBackground", "Component.successFocusColor"}},
	{role: "selection", keys: []string{"List.selectionBackground", "Tree.selectionBackground"}},
	{role: "treeHover", keys: []string{"List.hoverBackground", "Tree.hoverBackground"}},
	{role: "inactiveRow", keys: []string{"List.selectionInactiveBackground", "Tree.selectionInactiveBackground"}},
	{role: "field", keys: []string{"TextField.background"}},
	{role: "fieldBorder", keys: []string{"TextField.borderColor", "Component.borderColor"}},
	{role: "tabFill", keys: []string{"EditorTabs.underlinedTabBackground", "EditorTabs.selectedBackground"}},
	{role: "tabEdge", keys: []string{"EditorTabs.underlinedBorderColor", "EditorTabs.underlineColor"}},
	{role: "inactiveTabFill", keys: []string{"EditorTabs.inactiveUnderlinedTabBackground"}},
	{role: "inactiveTabEdge", keys: []string{"EditorTabs.inactiveUnderlinedTabBorderColor", "EditorTabs.inactiveUnderlineColor"}},
	{role: "tabHover", keys: []string{"EditorTabs.hoverBackground"}},
	{role: "toolbarSelected", keys: []string{"ActionButton.selectedBackground", "ToolWindow.Button.selectedBackground"}},
	{role: "toolbarSelectedHover", keys: []string{"ActionButton.hoverBackground"}},
	{role: "toolbarPressed", keys: []string{"ActionButton.pressedBackground"}},
	{role: "stripeHover", keys: []string{"ToolWindow.Button.hoverBackground"}},
	{role: "scrollbar", keys: []string{"ScrollBar.Mac.thumbColor", "ScrollBar.thumbColor"}},
	{role: "scrollbarHover", keys: []string{"ScrollBar.Mac.hoverThumbColor", "ScrollBar.hoverThumbColor"}},
	{role: "progressTrack", keys: []string{"ProgressBar.trackColor"}},
	{role: "counter", keys: []string{"Counter.background"}},
	{role: "counterText", keys: []string{"Counter.foreground"}},
	{role: "searchMatch", keys: []string{"SearchMatch.startBackground", "SearchMatch.endBackground"}},
	{role: "feedbackError", keys: []string{"Banner.errorBackground"}},
	{role: "feedbackWarning", keys: []string{"Banner.warningBackground"}},
	{role: "feedbackInfo", keys: []string{"Banner.infoBackground"}},
	{role: "feedbackSuccess", keys: []string{"Banner.successBackground"}},
	{role: "editorSurface", keys: []string{"Editor.background", "TextArea.background"}},
	{role: "editorText", keys: []string{"Editor.foreground", "TextArea.foreground"}},
}

type ideaUIThemeSource struct {
	name string
	data []byte
}

func readThemeFile(file core.File, limit int64) ([]byte, error) {
	tooLarge := func() error { return fmt.Errorf("theme file exceeds %d MiB", limit>>20) }
	if file.Size > limit {
		return nil, tooLarge()
	}
	if file.Path != "" {
		info, err := os.Stat(file.Path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("theme selection is not a regular file")
		}
		if info.Size() > limit {
			return nil, tooLarge()
		}
	}
	input, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, tooLarge()
	}
	return data, nil
}

func parseIdeaUIThemeFile(path string, data []byte) (map[string]importedIdeaUITheme, int, error) {
	if strings.HasSuffix(strings.ToLower(path), ".theme.json") {
		name := strings.TrimSuffix(filepath.Base(path), ".theme.json")
		theme, applied, err := parseIdeaUITheme(data, name)
		if err != nil {
			return nil, 0, err
		}
		return map[string]importedIdeaUITheme{ideaUIThemeID(data): theme}, applied, nil
	}
	if !strings.HasSuffix(strings.ToLower(path), ".jar") && !strings.HasSuffix(strings.ToLower(path), ".zip") {
		return nil, 0, errors.New("choose an IntelliJ .theme.json, .jar or .zip file")
	}

	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, 0, fmt.Errorf("read theme archive: %w", err)
	}
	var sources []ideaUIThemeSource
	var total int64
	if err := collectIdeaUIThemeSources(reader, 0, &total, &sources); err != nil {
		return nil, 0, err
	}
	if len(sources) == 0 {
		return nil, 0, errors.New("theme archive contains no .theme.json files")
	}
	if len(sources) > maxIdeaUIThemeArchiveCount {
		return nil, 0, fmt.Errorf("theme archive contains more than %d themes", maxIdeaUIThemeArchiveCount)
	}

	themes := make(map[string]importedIdeaUITheme, len(sources))
	count := 0
	for _, source := range sources {
		theme, applied, err := parseIdeaUITheme(source.data, source.name)
		if err != nil {
			return nil, 0, fmt.Errorf("parse %s: %w", source.name, err)
		}
		themes[ideaUIThemeID(source.data)] = theme
		count += applied
	}
	return themes, count, nil
}

func collectIdeaUIThemeSources(reader *zip.Reader, nested int, total *int64, output *[]ideaUIThemeSource) error {
	files := slices.Clone(reader.File)
	slices.SortFunc(files, func(a, b *zip.File) int { return strings.Compare(a.Name, b.Name) })
	for _, file := range files {
		name := strings.ToLower(file.Name)
		switch {
		case strings.HasSuffix(name, ".theme.json"):
			if len(*output) >= maxIdeaUIThemeArchiveCount {
				return fmt.Errorf("theme archive contains more than %d themes", maxIdeaUIThemeArchiveCount)
			}
			if file.UncompressedSize64 > maxIdeaUIThemeEntryBytes {
				return fmt.Errorf("theme entry %s exceeds %d MiB", file.Name, maxIdeaUIThemeEntryBytes>>20)
			}
			if *total+int64(file.UncompressedSize64) > maxIdeaUIThemeTotalBytes {
				return fmt.Errorf("theme archive exceeds %d MiB of theme data", maxIdeaUIThemeTotalBytes>>20)
			}
			input, err := file.Open()
			if err != nil {
				return fmt.Errorf("open theme entry %s: %w", file.Name, err)
			}
			data, readErr := io.ReadAll(io.LimitReader(input, maxIdeaUIThemeEntryBytes+1))
			closeErr := input.Close()
			if readErr != nil {
				return fmt.Errorf("read theme entry %s: %w", file.Name, readErr)
			}
			if closeErr != nil {
				return fmt.Errorf("close theme entry %s: %w", file.Name, closeErr)
			}
			if len(data) > maxIdeaUIThemeEntryBytes {
				return fmt.Errorf("theme entry %s exceeds %d MiB", file.Name, maxIdeaUIThemeEntryBytes>>20)
			}
			*total += int64(len(data))
			*output = append(*output, ideaUIThemeSource{name: filepath.Base(file.Name), data: data})
		case nested == 0 && strings.HasSuffix(name, ".jar"):
			if file.UncompressedSize64 > maxIdeaUIThemeFileBytes {
				return fmt.Errorf("nested archive %s exceeds %d MiB", file.Name, maxIdeaUIThemeFileBytes>>20)
			}
			input, err := file.Open()
			if err != nil {
				return fmt.Errorf("open nested archive %s: %w", file.Name, err)
			}
			data, readErr := io.ReadAll(io.LimitReader(input, maxIdeaUIThemeFileBytes+1))
			closeErr := input.Close()
			if readErr != nil {
				return fmt.Errorf("read nested archive %s: %w", file.Name, readErr)
			}
			if closeErr != nil {
				return fmt.Errorf("close nested archive %s: %w", file.Name, closeErr)
			}
			if len(data) > maxIdeaUIThemeFileBytes {
				return fmt.Errorf("nested archive %s exceeds %d MiB", file.Name, maxIdeaUIThemeFileBytes>>20)
			}
			nestedReader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				return fmt.Errorf("read nested archive %s: %w", file.Name, err)
			}
			if err := collectIdeaUIThemeSources(nestedReader, 1, total, output); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseIdeaUITheme(data []byte, fallbackName string) (importedIdeaUITheme, int, error) {
	var document ideaUIThemeDocument
	if err := json.Unmarshal(stripIdeaJSONComments(data), &document); err != nil {
		return importedIdeaUITheme{}, 0, err
	}
	name := strings.TrimSpace(document.Name)
	if name == "" {
		name = strings.TrimSpace(fallbackName)
	}
	if name == "" {
		return importedIdeaUITheme{}, 0, errors.New("theme name is missing")
	}
	if len(name) > 160 {
		return importedIdeaUITheme{}, 0, errors.New("theme name exceeds 160 characters")
	}

	uiValues := make(map[string]string)
	flattenIdeaUITheme(document.UI, "", uiValues)
	namedColors := make(map[string]string, len(document.Colors))
	for key, value := range document.Colors {
		if text, ok := value.(string); ok {
			namedColors[key] = text
		}
	}

	colors := make(map[string]core.Color)
	for _, mapping := range ideaUIThemeColorMappings {
		for _, key := range mapping.keys {
			value, ok := uiValues[key]
			if !ok {
				value, ok = uiValues["*."+key[strings.LastIndexByte(key, '.')+1:]]
			}
			if !ok {
				continue
			}
			color, valid := resolveIdeaUIThemeColor(value, namedColors, 0)
			if valid {
				colors[mapping.role] = color
				break
			}
		}
	}
	if len(colors) == 0 {
		return importedIdeaUITheme{}, 0, errors.New("theme contains no supported workbench colors")
	}

	base := islandsDark
	if document.Dark != nil {
		if !*document.Dark {
			base = islandsLight
		}
	} else if background, ok := colors["background"]; ok && ideaThemeColorIsLight(background) {
		base = islandsLight
	}
	return importedIdeaUITheme{Name: name, Base: base, Colors: colors}, len(colors), nil
}

func flattenIdeaUITheme(value any, prefix string, output map[string]string) {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			name := key
			if prefix != "" {
				name = prefix + "." + key
			}
			flattenIdeaUITheme(child, name, output)
		}
	case string:
		if prefix != "" {
			output[prefix] = value
		}
	}
}

func resolveIdeaUIThemeColor(value string, named map[string]string, depth int) (core.Color, bool) {
	if depth > 8 {
		return 0, false
	}
	if color, ok := parseIdeaUIThemeColor(value); ok {
		return color, true
	}
	value = strings.TrimSpace(value)
	namedValue, ok := named[value]
	if !ok || namedValue == value {
		return 0, false
	}
	return resolveIdeaUIThemeColor(namedValue, named, depth+1)
}

func parseIdeaUIThemeColor(value string) (core.Color, bool) {
	value = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(value), "#"), "0x"))
	if len(value) == 3 {
		value = strings.Repeat(string(value[0]), 2) + strings.Repeat(string(value[1]), 2) + strings.Repeat(string(value[2]), 2)
	}
	if len(value) != 6 && len(value) != 8 {
		return 0, false
	}
	for _, digit := range value {
		if !(digit >= '0' && digit <= '9' || digit >= 'a' && digit <= 'f') {
			return 0, false
		}
	}
	if len(value) == 8 {
		rgb, rgbErr := hex.DecodeString(value[:6])
		alpha, alphaErr := hex.DecodeString(value[6:])
		if rgbErr != nil || alphaErr != nil {
			return 0, false
		}
		return core.RGBA(uint32(rgb[0])<<16|uint32(rgb[1])<<8|uint32(rgb[2]), float32(alpha[0])/255), true
	}
	rgb, err := hex.DecodeString(value)
	if err != nil {
		return 0, false
	}
	return core.RGB(uint32(rgb[0])<<16 | uint32(rgb[1])<<8 | uint32(rgb[2])), true
}

func ideaThemeColorIsLight(color core.Color) bool {
	rgb := uint32(color) >> 8
	luminance := ((rgb>>16)*299 + (rgb>>8&0xff)*587 + (rgb&0xff)*114) / 1000
	return luminance >= 128
}

func stripIdeaJSONComments(data []byte) []byte {
	output := bytes.Clone(data)
	inString, escaped, lineComment, blockComment := false, false, false, false
	for index := 0; index < len(output); index++ {
		current := output[index]
		if lineComment {
			if current == '\n' || current == '\r' {
				lineComment = false
			} else {
				output[index] = ' '
			}
			continue
		}
		if blockComment {
			if current == '*' && index+1 < len(output) && output[index+1] == '/' {
				output[index], output[index+1] = ' ', ' '
				index++
				blockComment = false
			} else if current != '\n' && current != '\r' {
				output[index] = ' '
			}
			continue
		}
		if inString {
			if escaped {
				escaped = false
			} else if current == '\\' {
				escaped = true
			} else if current == '"' {
				inString = false
			}
			continue
		}
		if current == '"' {
			inString = true
			continue
		}
		if current == '/' && index+1 < len(output) {
			switch output[index+1] {
			case '/':
				output[index], output[index+1] = ' ', ' '
				index++
				lineComment = true
			case '*':
				output[index], output[index+1] = ' ', ' '
				index++
				blockComment = true
			}
		}
	}
	return output
}

func ideaUIThemeID(data []byte) string {
	digest := sha256.Sum256(data)
	return "idea-ui:" + hex.EncodeToString(digest[:12])
}

func uniqueIdeaUIThemeName(name string, themes map[string]importedIdeaUITheme) string {
	used := func(candidate string) bool {
		for _, theme := range themes {
			if strings.EqualFold(theme.Name, candidate) {
				return true
			}
		}
		return false
	}
	if !used(name) {
		return name
	}
	for suffix := 2; ; suffix++ {
		candidate := fmt.Sprintf("%s (%d)", name, suffix)
		if !used(candidate) {
			return candidate
		}
	}
}

func ideaUIThemePluginID(data []byte) string {
	digest := sha256.Sum256(data)
	return "idea-ui-plugin:" + hex.EncodeToString(digest[:12])
}

func ideaUIThemePluginKey(id string) string {
	return strings.TrimPrefix(id, "idea-ui-plugin:")
}

func ideaUIThemePluginName(path string, themes map[string]importedIdeaUITheme) string {
	if len(themes) == 1 {
		for _, theme := range themes {
			return theme.Name
		}
	}
	name := filepath.Base(path)
	return strings.TrimSuffix(name, filepath.Ext(name))
}

func ideaUIThemePluginThemeIDs(themes map[string]importedIdeaUITheme) []string {
	ids := make([]string, 0, len(themes))
	for id := range themes {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		if order := strings.Compare(themes[a].Name, themes[b].Name); order != 0 {
			return order
		}
		return strings.Compare(a, b)
	})
	return ids
}

func uniqueIdeaUIThemePluginName(name, id string, plugins map[string]importedIdeaUIThemePlugin) string {
	used := func(candidate string) bool {
		for pluginID, plugin := range plugins {
			if pluginID != id && strings.EqualFold(plugin.Name, candidate) {
				return true
			}
		}
		return false
	}
	if !used(name) {
		return name
	}
	for suffix := 2; ; suffix++ {
		candidate := fmt.Sprintf("%s (%d)", name, suffix)
		if !used(candidate) {
			return candidate
		}
	}
}

func ideaUIThemePluginOwns(plugin importedIdeaUIThemePlugin, themeID string) bool {
	return slices.Contains(plugin.ThemeIDs, themeID)
}

func ideaUIThemePluginOwnsAny(plugins map[string]importedIdeaUIThemePlugin, themeID string) bool {
	for _, plugin := range plugins {
		if ideaUIThemePluginOwns(plugin, themeID) {
			return true
		}
	}
	return false
}

func ideaUIThemeAvailable(themeID string, themes map[string]importedIdeaUITheme,
	plugins map[string]importedIdeaUIThemePlugin) bool {
	if _, exists := themes[themeID]; !exists {
		return false
	}
	hasOwner := false
	for _, plugin := range plugins {
		if !ideaUIThemePluginOwns(plugin, themeID) {
			continue
		}
		hasOwner = true
		if plugin.Enabled {
			return true
		}
	}
	return !hasOwner
}

func availableIdeaUIThemeIDs(themes map[string]importedIdeaUITheme,
	plugins map[string]importedIdeaUIThemePlugin) []string {
	ids := make([]string, 0, len(themes))
	for id := range themes {
		if ideaUIThemeAvailable(id, themes, plugins) {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		if order := strings.Compare(themes[a].Name, themes[b].Name); order != 0 {
			return order
		}
		return strings.Compare(a, b)
	})
	return ids
}

func ideaUIThemePalette(theme importedIdeaUITheme, accent uint32, redGreen bool) (*core.Theme, core.Appearance) {
	paletteTheme, appearance := workbenchTheme(theme.Base, defaultAccent, false)
	paletteTheme = paletteTheme.Clone()
	palette := &paletteTheme.Light
	if theme.Base == islandsDark {
		palette = &paletteTheme.Dark
	}
	for role, color := range theme.Colors {
		palette.SetColor(role, color)
		if role == "accentText" {
			palette.AccentText = color
		}
	}
	if redGreen {
		if theme.Base == islandsDark {
			palette.SetColor("vcsAdded", core.RGB(0x5ea4f2))
			palette.SetColor("vcsModified", core.RGB(0xd6a24a))
			palette.SetColor("success", core.RGB(0x6aa6f0))
		} else {
			palette.SetColor("vcsAdded", core.RGB(0x0a5bd1))
			palette.SetColor("vcsModified", core.RGB(0x8c5a00))
			palette.SetColor("success", core.RGB(0x1f66cc))
		}
	}
	if accent != defaultAccent {
		palette.Accent = core.RGB(accent)
		palette.AccentHover = ui.Mix(palette.Accent, palette.Colors["strong"], .14)
		palette.AccentPressed = ui.Mix(palette.Accent, palette.Colors["strong"], .24)
		palette.Focus = palette.Accent
		palette.Colors["accentFill"] = palette.Accent
	}
	return paletteTheme, appearance
}
