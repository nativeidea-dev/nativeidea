package icons

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
)

const (
	HideFilesOption     = "hideFiles"
	HideFoldersOption   = "hideFolders"
	HideUIIconsOption   = "hideUiIcons"
	HidePSIIconsOption  = "hidePsiIcons"
	HollowFoldersOption = "hollowFolders"
	GroupsOption        = "groups"
	ChoiceOption        = "choice"
	AccentOption        = "accent"
	MonochromeOption    = "monochrome"
	SaturationOption    = "saturation"
	IconSizeOption      = "iconSize"
	RowHeightOption     = "rowHeight"
	OpacityOption       = "opacity"
)

var iconColorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

type FileIconThemeGroup struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled *bool  `json:"enabled,omitempty"`
}

func (g FileIconThemeGroup) Checked(options FileIconThemeOptions) bool {
	if value, ok := options.Groups[g.ID]; ok {
		return value
	}
	return g.Enabled == nil || *g.Enabled
}

type FileIconThemeSection struct {
	Title string                 `json:"title"`
	Items []FileIconThemeSetting `json:"items"`
}

type FileIconThemeChoice struct {
	ID      string                 `json:"id"`
	Name    string                 `json:"name"`
	Default string                 `json:"default"`
	Options []FileIconThemeVariant `json:"options"`
}

type FileIconThemeVariant struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Overrides map[string]string `json:"overrides,omitempty"`
}

type FileIconThemeSetting struct {
	Option  string `json:"option"`
	Label   string `json:"label,omitempty"`
	Hint    string `json:"hint,omitempty"`
	Invert  bool   `json:"invert,omitempty"`
	Default any    `json:"default,omitempty"`
	Columns int    `json:"columns,omitempty"`
	Choice  string `json:"choice,omitempty"`
}

func FileIconThemeNumberRange(option string) (low, high int) {
	switch option {
	case SaturationOption:
		return 0, 20
	case IconSizeOption:
		return 12, 32
	case RowHeightOption:
		return 16, 48
	case OpacityOption:
		return 10, 100
	}
	return 0, 0
}

type FileIconThemeOptions struct {
	Groups  map[string]bool   `json:"groups,omitempty"`
	Toggles map[string]bool   `json:"toggles,omitempty"`
	Numbers map[string]int    `json:"numbers,omitempty"`
	Choices map[string]string `json:"choices,omitempty"`
	Colors  map[string]string `json:"colors,omitempty"`
}

func (o FileIconThemeOptions) Number(option string) (int, bool) {
	value, set := o.Numbers[option]
	if !set {
		return 0, false
	}
	low, high := FileIconThemeNumberRange(option)
	return min(high, max(low, value)), true
}

func (o FileIconThemeOptions) Color(option string) string {
	value := o.Colors[option]
	if iconColorPattern.MatchString(value) {
		return value
	}
	return ""
}

func FileIconThemeColor(hex string) core.Color {
	if !iconColorPattern.MatchString(hex) {
		return 0
	}
	value, _ := strconv.ParseUint(hex[1:], 16, 24)
	return core.RGB(uint32(value))
}

type fileIconPattern struct {
	FileIconThemePattern
	regex *regexp.Regexp
}

func (p FileIconThemePattern) compile() (*regexp.Regexp, error) {
	source := p.Pattern
	if p.IgnoreCase {
		source = "(?i)" + source
	}
	return regexp.Compile(source)
}

type resolvedIcon struct{ light, dark *core.SVG }

// ResolvedFileIconTheme holds parsed documents and compiled matchers for one theme.
type ResolvedFileIconTheme struct {
	mappings       fileIconMappings
	assets         map[string]resolvedIcon
	files, folders []fileIconPattern
	groups         map[string]FileIconThemeGroup
}

func (t FileIconTheme) Resolve(ctx context.Context, paletteAccent, customAccent string) *ResolvedFileIconTheme {
	if len(t.Assets) == 0 {
		return nil
	}
	r := &ResolvedFileIconTheme{
		mappings: t.fileIconMappings,
		assets:   make(map[string]resolvedIcon, len(t.Assets)),
		groups:   make(map[string]FileIconThemeGroup, len(t.Groups)),
	}
	if !t.Accent || !iconColorPattern.MatchString(customAccent) {
		customAccent = ""
	}
	themeColor := paletteAccent
	if customAccent != "" {
		themeColor = customAccent
	}
	parsed := make(map[string]*core.SVG)
	parse := func(source string) *core.SVG {
		if source == "" {
			return nil
		}
		if svg, ok := parsed[source]; ok {
			return svg
		}
		data := source
		if strings.Contains(source, "data-themed=") || customAccent != "" && strings.Contains(source, "data-tint=") {
			var err error
			data, err = sanitizeThemeSVG([]byte(source), themeColor, customAccent, false)
			if err != nil {
				return nil
			}
		}
		svg, _ := core.ParseSVG([]byte(data))
		parsed[source] = svg
		return svg
	}
	for id, asset := range t.Assets {
		if ctx.Err() != nil {
			return nil
		}
		r.assets[id] = resolvedIcon{light: parse(asset.Light), dark: parse(asset.Dark)}
	}
	for _, group := range t.Groups {
		r.groups[group.ID] = group
	}
	for _, pattern := range t.Patterns {
		if ctx.Err() != nil {
			return nil
		}
		expr, err := pattern.compile()
		if err != nil {
			continue
		}
		compiled := fileIconPattern{FileIconThemePattern: pattern, regex: expr}
		if pattern.Target == "folder" {
			r.folders = append(r.folders, compiled)
		} else {
			r.files = append(r.files, compiled)
		}
	}
	return r
}

func (r *ResolvedFileIconTheme) match(patterns []fileIconPattern, name, path string, options FileIconThemeOptions) fileIconPattern {
	for _, pattern := range patterns {
		if pattern.Group != "" && !r.groups[pattern.Group].Checked(options) {
			continue
		}
		subject, limit := name, 255
		if pattern.Path {
			subject, limit = path, 1024
		}
		if len(subject) > 0 && len(subject) <= limit && pattern.regex.MatchString(subject) {
			return pattern
		}
	}
	return fileIconPattern{}
}

func (r *ResolvedFileIconTheme) svg(id string, dark bool) *core.SVG {
	asset := r.assets[id]
	if dark && asset.dark != nil {
		return asset.dark
	}
	return asset.light
}

// override resolves a released icon name. A selected variant takes precedence
// over the theme's common overrides.
func (r *ResolvedFileIconTheme) override(name string, dark bool, options FileIconThemeOptions) *core.SVG {
	if r == nil {
		return nil
	}
	hide := HideUIIconsOption
	if isSymbolOverride(name) {
		hide = HidePSIIconsOption
	}
	if options.Toggles[hide] {
		return nil
	}
	id := r.mappings.Overrides[name]
	for _, choice := range r.mappings.Choices {
		index := choice.Index(options)
		if len(choice.Options) == 0 {
			continue
		}
		if icon, ok := choice.Options[index].Overrides[name]; ok {
			id = icon
		}
	}
	return r.svg(id, dark)
}

func isSymbolOverride(name string) bool {
	switch name {
	case "class", "interface", "enum", "struct", "trait", "method", "function", "constructor",
		"field", "property", "variable", "constant", "parameter", "module", "namespace", "package",
		"type", "annotation", "snippet":
		return true
	}
	return strings.HasPrefix(name, "symbol-")
}

func (c FileIconThemeChoice) Index(options FileIconThemeOptions) int {
	index := slices.IndexFunc(c.Options, func(v FileIconThemeVariant) bool { return v.ID == options.Choices[c.ID] })
	if index < 0 {
		index = slices.IndexFunc(c.Options, func(v FileIconThemeVariant) bool { return v.ID == c.Default })
	}
	return max(0, index)
}

// File uses ordered patterns, names, the longest matching extension and the file default.
func (r *ResolvedFileIconTheme) File(name, path string, dark bool, options FileIconThemeOptions) *core.SVG {
	if r == nil {
		return nil
	}
	id := r.match(r.files, name, path, options).Icon
	lower := strings.ToLower(name)
	if id == "" {
		id = r.mappings.FileNames[lower]
	}
	for id == "" {
		_, rest, found := strings.Cut(lower, ".")
		if !found {
			break
		}
		lower = rest
		id = r.mappings.FileExtensions[lower]
	}
	if id == "" {
		id = r.mappings.File
	}
	return r.svg(id, dark)
}

func (r *ResolvedFileIconTheme) Folder(name, path string, expanded, holdsOpenFile, dark bool, options FileIconThemeOptions) *core.SVG {
	if r == nil {
		return nil
	}
	hollow := holdsOpenFile && options.Toggles[HollowFoldersOption]
	pattern := r.match(r.folders, name, path, options)
	switch {
	case hollow && pattern.OpenIcon != "":
		return r.svg(pattern.OpenIcon, dark)
	case pattern.Icon != "":
		return r.svg(pattern.Icon, dark)
	case r.mappings.FolderNames[strings.ToLower(name)] != "":
		return r.svg(r.mappings.FolderNames[strings.ToLower(name)], dark)
	case hollow && r.mappings.FolderOpen != "":
		return r.svg(r.mappings.FolderOpen, dark)
	case expanded && r.mappings.FolderExpanded != "":
		return r.svg(r.mappings.FolderExpanded, dark)
	default:
		return r.svg(r.mappings.Folder, dark)
	}
}

func validateFileIconSettings(theme FileIconTheme) (map[string]bool, error) {
	if len(theme.Groups) > 64 || len(theme.Choices) > 32 || len(theme.Settings) > 16 {
		return nil, fmt.Errorf("theme contains too many groups, choices or settings sections")
	}
	known := make(map[string]bool, len(theme.Groups))
	for _, group := range theme.Groups {
		if !fileIconThemeIDPattern.MatchString(group.ID) || known[group.ID] || len(group.Name) == 0 || len(group.Name) > 160 {
			return nil, fmt.Errorf("invalid or duplicate icon group %q", group.ID)
		}
		known[group.ID] = true
	}
	choices := make(map[string]bool, len(theme.Choices))
	for _, choice := range theme.Choices {
		if !fileIconThemeIDPattern.MatchString(choice.ID) || choices[choice.ID] || len(choice.Name) == 0 || len(choice.Name) > 160 ||
			len(choice.Options) == 0 || len(choice.Options) > 32 {
			return nil, fmt.Errorf("invalid or duplicate icon choice %q", choice.ID)
		}
		choices[choice.ID] = true
		variants := make(map[string]bool, len(choice.Options))
		for _, variant := range choice.Options {
			if !fileIconThemeIDPattern.MatchString(variant.ID) || variants[variant.ID] || len(variant.Name) == 0 || len(variant.Name) > 160 {
				return nil, fmt.Errorf("invalid or duplicate icon variant %q", variant.ID)
			}
			variants[variant.ID] = true
		}
		if !variants[choice.Default] {
			return nil, fmt.Errorf("choice %q refers to an unknown default %q", choice.ID, choice.Default)
		}
	}
	for _, section := range theme.Settings {
		if len(section.Title) > 160 || len(section.Items) > 32 {
			return nil, fmt.Errorf("invalid icon theme settings section")
		}
		for _, item := range section.Items {
			if len(item.Label) > 160 || len(item.Hint) > 512 || item.Columns < 0 || item.Columns > 4 {
				return nil, fmt.Errorf("invalid icon theme setting %q", item.Option)
			}
			switch item.Option {
			case HideFilesOption, HideFoldersOption, HideUIIconsOption, HidePSIIconsOption, HollowFoldersOption, GroupsOption:
			case ChoiceOption:
				if !choices[item.Choice] {
					return nil, fmt.Errorf("settings refer to unknown icon choice %q", item.Choice)
				}
			case AccentOption, MonochromeOption:
				hex, ok := item.Default.(string)
				if !ok || !iconColorPattern.MatchString(hex) || item.Option == AccentOption && !theme.Accent {
					return nil, fmt.Errorf("invalid default for icon theme setting %q", item.Option)
				}
			case SaturationOption, OpacityOption, IconSizeOption, RowHeightOption:
				lo, hi := FileIconThemeNumberRange(item.Option)
				if item.Default != nil {
					n, ok := item.Default.(float64)
					if !ok || n < float64(lo) || n > float64(hi) || n != float64(int(n)) {
						return nil, fmt.Errorf("invalid default for icon theme setting %q", item.Option)
					}
				}
			default:
				return nil, fmt.Errorf("unsupported icon theme setting %q", item.Option)
			}
		}
	}
	return known, nil
}
