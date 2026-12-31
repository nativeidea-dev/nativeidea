package workbench

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const maxEditorSchemeBytes = 8 << 20

const defaultEditorSchemeID = "system"

type importedEditorScheme struct {
	Name              string                           `json:"name"`
	Base              appearanceSetting                `json:"base"`
	Colors            map[string]core.Color            `json:"colors"`
	Attributes        map[string]editorSchemeAttribute `json:"attributes,omitempty"`
	DefaultColors     map[string]core.Color            `json:"defaultColors,omitempty"`
	DefaultAttributes map[string]editorSchemeAttribute `json:"defaultAttributes,omitempty"`
}

// editorSchemeAttribute is the subset of an IntelliJ text attribute that the
// native editor can render. Has* fields distinguish a value explicitly set by
// a scheme from an omitted option, which is important when FONT_TYPE=0 resets
// an inherited bold or italic style.
type editorSchemeAttribute struct {
	Name             string     `json:"name,omitempty"`
	Role             string     `json:"role,omitempty"`
	Language         string     `json:"language,omitempty"`
	Foreground       core.Color `json:"foreground,omitempty"`
	Background       core.Color `json:"background,omitempty"`
	EffectColor      core.Color `json:"effectColor,omitempty"`
	ErrorStripeColor core.Color `json:"errorStripeColor,omitempty"`
	FontType         int        `json:"fontType,omitempty"`
	EffectType       int        `json:"effectType,omitempty"`
	HasForeground    bool       `json:"hasForeground,omitempty"`
	HasBackground    bool       `json:"hasBackground,omitempty"`
	HasEffectColor   bool       `json:"hasEffectColor,omitempty"`
	HasErrorStripe   bool       `json:"hasErrorStripe,omitempty"`
	HasFontType      bool       `json:"hasFontType,omitempty"`
	HasEffectType    bool       `json:"hasEffectType,omitempty"`
}

type ideaColorSchemeXML struct {
	XMLName xml.Name               `xml:"scheme"`
	Name    string                 `xml:"name,attr"`
	Version string                 `xml:"version,attr,omitempty"`
	Parent  string                 `xml:"parent_scheme,attr"`
	Colors  []ideaColorOption      `xml:"colors>option"`
	Attrs   []ideaTextAttributeXML `xml:"attributes>option"`
}

type ideaTextAttributeXML struct {
	Name    string            `xml:"name,attr"`
	Options []ideaColorOption `xml:"value>option"`
}

type ideaColorOption struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

var ideaEditorColorNames = map[string]string{
	"CARET_COLOR":                    "caret",
	"CARET_ROW_COLOR":                "currentLine",
	"SELECTION_BACKGROUND":           "editorSelection",
	"SELECTION_FOREGROUND":           "editorSelectionText",
	"INACTIVE_SELECTION_BACKGROUND":  "inactiveEditorSelection",
	"GUTTER_BACKGROUND":              "editorGutterBackground",
	"LINE_NUMBERS_COLOR":             "gutter",
	"LINE_NUMBER_ON_CARET_ROW_COLOR": "currentLineNumber",
	"WHITESPACES":                    "editorUsageHint",
	"INDENT_GUIDE":                   "indentGuide",
	"RIGHT_MARGIN_COLOR":             "editorGutterBorder",
	"METHOD_SEPARATORS_COLOR":        "editorGutterBorder",
}

var ideaEditorAttributeRoles = map[string]string{
	"TEXT":                         "editorText",
	"DEFAULT_KEY":                  "editorText",
	"DEFAULT_TEXT":                 "editorText",
	"DEFAULT_KEYWORD":              "syntaxKeyword",
	"KEYWORD":                      "syntaxKeyword",
	"DEFAULT_STRING":               "syntaxString",
	"STRING":                       "syntaxString",
	"STRING_TEXT":                  "syntaxString",
	"DEFAULT_NUMBER":               "syntaxNumber",
	"NUMBER":                       "syntaxNumber",
	"DEFAULT_LINE_COMMENT":         "syntaxComment",
	"LINE_COMMENT":                 "syntaxComment",
	"BLOCK_COMMENT":                "syntaxComment",
	"DEFAULT_DOC_COMMENT":          "syntaxDocComment",
	"DOC_COMMENT":                  "syntaxDocComment",
	"DEFAULT_FUNCTION_DECLARATION": "syntaxFunction",
	"FUNCTION_DECLARATION":         "syntaxFunction",
	"METHOD_DECLARATION":           "syntaxFunction",
	"DEFAULT_FUNCTION_CALL":        "syntaxFunctionCall",
	"FUNCTION_CALL":                "syntaxFunctionCall",
	"METHOD_CALL":                  "syntaxFunctionCall",
	"DEFAULT_CLASS_NAME":           "syntaxType",
	"CLASS":                        "syntaxType",
	"CLASS_NAME":                   "syntaxType",
	"INTERFACE":                    "syntaxInterface",
	"INTERFACE_NAME":               "syntaxInterface",
	"ABSTRACT_CLASS":               "syntaxAbstractClass",
	"ABSTRACT_CLASS_NAME":          "syntaxAbstractClass",
	"ENUM":                         "syntaxEnum",
	"ENUM_NAME":                    "syntaxEnum",
	"TYPE_PARAMETER":               "syntaxTypeParameter",
	"TYPE_PARAMETER_NAME":          "syntaxTypeParameter",
	"DEFAULT_PREDEFINED_SYMBOL":    "syntaxBuiltin",
	"PREDEFINED_SYMBOL":            "syntaxBuiltin",
	"DEFAULT_INSTANCE_FIELD":       "syntaxProperty",
	"INSTANCE_FIELD":               "syntaxProperty",
	"PROPERTY":                     "syntaxProperty",
	"DEFAULT_CONSTANT":             "syntaxConstant",
	"DEFAULT_STATIC_FIELD":         "syntaxStaticField",
	"STATIC_FIELD":                 "syntaxStaticField",
	"STATIC_FINAL_FIELD":           "syntaxConstant",
	"VALID_STRING_ESCAPE":          "syntaxEscape",
	"INVALID_STRING_ESCAPE":        "syntaxEscape",
	"REGEXP":                       "syntaxRegexp",
	"ANNOTATION_NAME":              "syntaxDecorator",
	"ANNOTATION":                   "syntaxDecorator",
	"DECORATOR":                    "syntaxDecorator",
	"PACKAGE_NAME":                 "syntaxPackage",
	"PACKAGE":                      "syntaxPackage",
	"BUILTIN_TYPE":                 "syntaxBuiltinType",
	"SELF_PARAMETER":               "syntaxSelf",
	"PREDEFINED_DEFINITION":        "syntaxMagic",
	"PREDEFINED_USAGE":             "syntaxMagic",
	"KEYWORD_ARGUMENT":             "syntaxKeywordArg",
	"FSTRING":                      "syntaxPythonFString",
	"BYTES":                        "syntaxPythonBytes",
	"DOC_COMMENT_TAG":              "syntaxDocTag",
	"DOC_COMMENT_TAG_VALUE":        "syntaxDocTagValue",
	"DOC_COMMENT_MARKUP":           "syntaxDocMarkup",
	"SHELL_COMMAND":                "syntaxShellCommand",
	"LIFETIME":                     "syntaxLifetime",
	"MACRO":                        "syntaxMacro",
	"PREPROCESSOR":                 "syntaxPreprocessor",
	"BAD_CHARACTER":                "syntaxInvalid",
	"TODO_DEFAULT_ATTRIBUTES":      "syntaxTodo",
	"DEFAULT_MARKUP_TAG":           "syntaxTag",
	"MARKUP_TAG":                   "syntaxTag",
	"DEFAULT_MARKUP_ATTRIBUTE":     "syntaxAttribute",
	"MARKUP_ATTRIBUTE":             "syntaxAttribute",
	"ERRORS_ATTRIBUTES":            "diagnosticError",
	"WARNING_ATTRIBUTES":           "diagnosticWarning",
	"INFO_ATTRIBUTES":              "diagnosticWeakWarning",
	"WEAK_WARNING_ATTRIBUTES":      "diagnosticWeakWarning",
	"TYPO":                         "diagnosticTypo",
	"NATIVEIDEA_TYPO":              "diagnosticTypo",
}

func readIdeaEditorSchemeFile(file core.File) ([]byte, error) {
	if file.Size > maxEditorSchemeBytes {
		return nil, fmt.Errorf("editor scheme exceeds %d MiB", maxEditorSchemeBytes>>20)
	}
	if file.Path != "" {
		info, err := os.Stat(file.Path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("editor scheme selection is not a regular file")
		}
		if info.Size() > maxEditorSchemeBytes {
			return nil, fmt.Errorf("editor scheme exceeds %d MiB", maxEditorSchemeBytes>>20)
		}
	}
	input, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, maxEditorSchemeBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxEditorSchemeBytes {
		return nil, fmt.Errorf("editor scheme exceeds %d MiB", maxEditorSchemeBytes>>20)
	}
	return data, nil
}

func parseIdeaEditorScheme(data []byte, fallbackName string) (string, importedEditorScheme, int, error) {
	var document ideaColorSchemeXML
	decoder := xml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&document); err != nil {
		return "", importedEditorScheme{}, 0, err
	}
	if document.XMLName.Local != "scheme" {
		return "", importedEditorScheme{}, 0, errors.New("root element must be <scheme>")
	}
	name := strings.TrimSpace(document.Name)
	if name == "" {
		name = strings.TrimSpace(fallbackName)
	}
	if name == "" {
		return "", importedEditorScheme{}, 0, errors.New("scheme name is missing")
	}

	scheme := importedEditorScheme{Name: name, Base: islandsLight, Colors: make(map[string]core.Color), Attributes: make(map[string]editorSchemeAttribute)}
	applied := 0
	for _, option := range document.Colors {
		role, ok := ideaEditorColorNames[strings.ToUpper(option.Name)]
		color, valid := parseIdeaColor(option.Value)
		if ok && valid {
			scheme.Colors[role] = color
			applied++
		}
	}
	for _, attribute := range document.Attrs {
		attributeName := strings.ToUpper(strings.TrimSpace(attribute.Name))
		if attributeName == "" {
			continue
		}
		role, language := ideaEditorAttributeInfo(attributeName)
		parsed := editorSchemeAttribute{Name: attributeName, Role: role, Language: language}
		hasValue := false
		for _, option := range attribute.Options {
			switch strings.ToUpper(option.Name) {
			case "FOREGROUND":
				if color, valid := parseIdeaColor(option.Value); valid {
					parsed.Foreground, parsed.HasForeground, hasValue = color, true, true
					applied++
					if role != "" && language == "" && !strings.HasPrefix(role, "diagnostic") {
						scheme.Colors[role] = color
					}
				}
			case "BACKGROUND":
				if color, valid := parseIdeaColor(option.Value); valid {
					parsed.Background, parsed.HasBackground, hasValue = color, true, true
					applied++
					if role == "editorText" && language == "" {
						scheme.Colors["editorSurface"] = color
					}
				}
			case "EFFECT_COLOR":
				if color, valid := parseIdeaColor(option.Value); valid {
					parsed.EffectColor, parsed.HasEffectColor, hasValue = color, true, true
					applied++
				}
			case "ERROR_STRIPE_COLOR":
				if color, valid := parseIdeaColor(option.Value); valid {
					parsed.ErrorStripeColor, parsed.HasErrorStripe, hasValue = color, true, true
					applied++
				}
			case "FONT_TYPE":
				if value, valid := parseIdeaInteger(option.Value); valid && value >= 0 && value <= 3 {
					parsed.FontType, parsed.HasFontType, hasValue = value, true, true
					applied++
				}
			case "EFFECT_TYPE":
				if value, valid := parseIdeaInteger(option.Value); valid && value >= 0 {
					parsed.EffectType, parsed.HasEffectType, hasValue = value, true, true
					applied++
				}
			}
		}
		if hasValue {
			scheme.Attributes[attributeName] = parsed
		}
	}
	scheme.Base = ideaEditorSchemeBase(document.Parent, scheme.Colors)
	if applied == 0 {
		return "", importedEditorScheme{}, 0, errors.New("scheme contains no supported editor colors")
	}
	scheme.DefaultColors = maps.Clone(scheme.Colors)
	scheme.DefaultAttributes = maps.Clone(scheme.Attributes)
	digest := sha256.Sum256(data)
	id := "custom:" + hex.EncodeToString(digest[:12])
	return id, scheme, applied, nil
}

// exportIdeaEditorScheme writes the supported portion of a native scheme back
// to IntelliJ's .icls exchange format. The persisted representation keeps
// explicit values separate from inherited defaults, so an export can retain
// FONT_TYPE=0 and EFFECT_TYPE=0 instead of dropping those resets.
func exportIdeaEditorScheme(scheme importedEditorScheme) ([]byte, error) {
	scheme = normalizeImportedEditorScheme(scheme)
	document := ideaColorSchemeXML{
		Name:    scheme.Name,
		Version: "142",
		Parent:  ideaEditorSchemeParent(scheme.Base),
	}

	colorNames := make(map[string]string, len(ideaEditorColorNames))
	for name, role := range ideaEditorColorNames {
		if _, exists := colorNames[role]; !exists {
			colorNames[role] = name
		}
	}
	roles := make([]string, 0, len(scheme.Colors))
	for role := range scheme.Colors {
		if colorNames[role] != "" {
			roles = append(roles, role)
		}
	}
	slices.Sort(roles)
	for _, role := range roles {
		document.Colors = append(document.Colors, ideaColorOption{Name: colorNames[role], Value: ideaEditorColorValue(scheme.Colors[role])})
	}

	attrs := maps.Clone(scheme.Attributes)
	if attrs == nil {
		attrs = make(map[string]editorSchemeAttribute)
	}
	if surface, ok := scheme.Colors["editorSurface"]; ok && surface != 0 {
		hasTextBackground := false
		for name, attribute := range attrs {
			role, language := attribute.Role, attribute.Language
			if role == "" {
				role, language = ideaEditorAttributeInfo(name)
			}
			if role == "editorText" && language == "" && attribute.HasBackground {
				hasTextBackground = true
				break
			}
		}
		if !hasTextBackground {
			textAttr := attrs["TEXT"]
			if strings.TrimSpace(textAttr.Name) == "" {
				textAttr.Name = "TEXT"
			}
			textAttr.Role = "editorText"
			textAttr.Background = surface
			textAttr.HasBackground = true
			attrs["TEXT"] = textAttr
		}
	}

	attributeNames := make([]string, 0, len(attrs))
	for name, attribute := range attrs {
		if editorSchemeAttributeHasValues(attribute) {
			attributeNames = append(attributeNames, name)
		}
	}
	slices.Sort(attributeNames)
	for _, name := range attributeNames {
		attribute := attrs[name]
		exchangeName := strings.TrimSpace(attribute.Name)
		if exchangeName == "" {
			exchangeName = name
		}
		options := make([]ideaColorOption, 0, 6)
		if attribute.HasForeground {
			options = append(options, ideaColorOption{Name: "FOREGROUND", Value: ideaEditorColorValue(attribute.Foreground)})
		}
		if attribute.HasBackground {
			options = append(options, ideaColorOption{Name: "BACKGROUND", Value: ideaEditorColorValue(attribute.Background)})
		}
		if attribute.HasEffectColor {
			options = append(options, ideaColorOption{Name: "EFFECT_COLOR", Value: ideaEditorColorValue(attribute.EffectColor)})
		}
		if attribute.HasErrorStripe {
			options = append(options, ideaColorOption{Name: "ERROR_STRIPE_COLOR", Value: ideaEditorColorValue(attribute.ErrorStripeColor)})
		}
		if attribute.HasFontType {
			options = append(options, ideaColorOption{Name: "FONT_TYPE", Value: strconv.Itoa(attribute.FontType)})
		}
		if attribute.HasEffectType {
			options = append(options, ideaColorOption{Name: "EFFECT_TYPE", Value: strconv.Itoa(attribute.EffectType)})
		}
		document.Attrs = append(document.Attrs, ideaTextAttributeXML{Name: exchangeName, Options: options})
	}

	data, err := xml.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"), data...), nil
}

func editorSchemeAttributeHasValues(attribute editorSchemeAttribute) bool {
	return attribute.HasForeground || attribute.HasBackground || attribute.HasEffectColor || attribute.HasErrorStripe ||
		attribute.HasFontType || attribute.HasEffectType
}

func ideaEditorColorValue(color core.Color) string {
	return fmt.Sprintf("%06x", uint32(color)>>8&0xffffff)
}

func ideaEditorSchemeParent(base appearanceSetting) string {
	switch base {
	case islandsDark, highContrast, solarizedDark:
		return "Darcula"
	default:
		return "Default"
	}
}

// normalizeImportedEditorScheme upgrades schemes saved before default values
// were retained. A missing snapshot means that the current values are the
// only known defaults, which keeps older persisted settings readable.
func normalizeImportedEditorScheme(scheme importedEditorScheme) importedEditorScheme {
	if scheme.Colors == nil {
		scheme.Colors = make(map[string]core.Color)
	}
	if scheme.Attributes == nil {
		scheme.Attributes = make(map[string]editorSchemeAttribute)
	}
	if scheme.DefaultColors == nil {
		scheme.DefaultColors = maps.Clone(scheme.Colors)
	}
	if scheme.DefaultAttributes == nil {
		scheme.DefaultAttributes = maps.Clone(scheme.Attributes)
	}
	return scheme
}

func resetImportedEditorScheme(scheme importedEditorScheme) importedEditorScheme {
	scheme = normalizeImportedEditorScheme(scheme)
	scheme.Colors = maps.Clone(scheme.DefaultColors)
	scheme.Attributes = maps.Clone(scheme.DefaultAttributes)
	return scheme
}

func importedEditorSchemeChangedFromDefaults(scheme importedEditorScheme) bool {
	scheme = normalizeImportedEditorScheme(scheme)
	return !maps.Equal(scheme.Colors, scheme.DefaultColors) || !maps.Equal(scheme.Attributes, scheme.DefaultAttributes)
}

// IntelliJ prefixes language-specific text attributes with the language name,
// for example GO_KEYWORD or JAVA_DEFAULT_STRING. Keep the catalog broad enough
// for imported schemes while retaining unknown attributes for editing in the
// Color Scheme page.
var ideaEditorLanguagePrefixes = map[string]string{
	"C": "C", "CPP": "C++", "CSHARP": "C#", "CSS": "CSS", "DART": "Dart", "GO": "Go",
	"GROOVY": "Groovy", "HTML": "HTML", "JAVA": "Java", "JAVASCRIPT": "JavaScript", "JSON": "JSON",
	"KOTLIN": "Kotlin", "MARKDOWN": "Markdown", "PHP": "PHP", "PLAIN_TEXT": "Plain Text", "PROPERTIES": "Properties",
	"PYTHON": "Python", "RUBY": "Ruby", "RUST": "Rust", "SHELL_SCRIPT": "Shell Script", "SQL": "SQL", "TOML": "TOML",
	"TYPESCRIPT": "TypeScript", "XML": "XML", "YAML": "YAML",
}

func ideaEditorAttributeInfo(name string) (role, language string) {
	name = strings.ToUpper(strings.TrimSpace(name))
	if role, ok := ideaEditorAttributeRoles[name]; ok {
		return role, ""
	}
	for prefix, label := range ideaEditorLanguagePrefixes {
		prefix += "_"
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if role, ok := ideaEditorAttributeRoles[strings.TrimPrefix(name, prefix)]; ok {
			return role, label
		}
		return "", label
	}
	return "", ""
}

func parseIdeaInteger(value string) (int, bool) {
	value = strings.TrimSpace(strings.ToLower(value))
	base := 10
	if strings.HasPrefix(value, "0x") {
		value, base = strings.TrimPrefix(value, "0x"), 16
	}
	if value == "" {
		return 0, false
	}
	parsed, err := strconv.ParseInt(value, base, 32)
	return int(parsed), err == nil
}

func editorSchemeAttributeNamesForRole(role string) []string {
	names := make([]string, 0, 4)
	for name, mapped := range ideaEditorAttributeRoles {
		if mapped == role {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func editorSchemeLanguagePrefix(language string) string {
	language = strings.TrimSpace(strings.ToLower(language))
	switch language {
	case "go.mod", "go.work":
		return "GO"
	case "shell", "bash", "zsh", "fish":
		return "SHELL_SCRIPT"
	case "javascriptreact":
		return "JAVASCRIPT"
	case "typescriptreact":
		return "TYPESCRIPT"
	}
	for prefix, label := range ideaEditorLanguagePrefixes {
		if strings.EqualFold(label, language) || strings.EqualFold(prefix, language) {
			return prefix
		}
	}
	return strings.ToUpper(language)
}

func editorSchemeAttributeFor(scheme importedEditorScheme, role, language string) (editorSchemeAttribute, bool) {
	if len(scheme.Attributes) == 0 {
		return editorSchemeAttribute{}, false
	}
	prefix := editorSchemeLanguagePrefix(language)
	names := editorSchemeAttributeNamesForRole(role)
	if prefix != "" {
		for _, name := range names {
			if attribute, ok := scheme.Attributes[prefix+"_"+name]; ok {
				return attribute, true
			}
		}
	}
	for _, name := range names {
		if attribute, ok := scheme.Attributes[name]; ok {
			return attribute, true
		}
	}
	for name, attribute := range scheme.Attributes {
		mappedRole, mappedLanguage := attribute.Role, attribute.Language
		if mappedRole == "" {
			mappedRole, mappedLanguage = ideaEditorAttributeInfo(name)
		}
		if mappedRole == role && (mappedLanguage == "" || strings.EqualFold(mappedLanguage, language)) {
			return attribute, true
		}
	}
	return editorSchemeAttribute{}, false
}

func (attribute editorSchemeAttribute) style() core.Style {
	style := core.Style{}
	if attribute.HasForeground {
		style.Color = attribute.Foreground
	}
	if attribute.HasBackground {
		style.Background = attribute.Background
	}
	if attribute.HasFontType {
		if attribute.FontType&1 != 0 {
			style.FontWeight = core.FontWeightBold
		} else {
			style.FontWeight = core.FontWeightNormal
		}
		if attribute.FontType&2 != 0 {
			style.FontStyle = core.FontStyleItalic
		} else {
			style.FontStyle = core.FontStyleNormal
		}
	}
	if attribute.HasEffectType {
		switch attribute.EffectType {
		case 0:
			style.TextDecoration = core.TextDecorationNone
		case 1:
			style.TextDecoration = core.TextDecorationUnderline
			style.TextDecorationStyle = core.DecorationSolid
		case 2:
			style.TextDecoration = core.TextDecorationUnderline
			style.TextDecorationStyle = core.DecorationSolid
		case 3:
			style.TextDecoration = core.TextDecorationUnderline
			style.TextDecorationStyle = core.DecorationZigzag
			style.TextDecorationThickness = core.Pt(diagnosticWavyThickness)
			style.TextUnderlineOffset = core.Pt(diagnosticUnderlineOffset)
		case 5:
			style.TextDecoration = core.TextDecorationLineThrough
			style.TextDecorationStyle = core.DecorationSolid
		}
		if attribute.HasEffectColor {
			style.TextDecorationColor = attribute.EffectColor
		}
	}
	return style
}

func parseIdeaColor(value string) (core.Color, bool) {
	value = strings.TrimSpace(strings.ToLower(value))
	value = strings.TrimPrefix(strings.TrimPrefix(value, "#"), "0x")
	if len(value) > 8 || value == "" {
		return 0, false
	}
	for _, digit := range value {
		if !(digit >= '0' && digit <= '9' || digit >= 'a' && digit <= 'f') {
			return 0, false
		}
	}
	if len(value) == 8 {
		rgb, rgbErr := strconv.ParseUint(value[:6], 16, 24)
		alpha, alphaErr := strconv.ParseUint(value[6:], 16, 8)
		if rgbErr != nil || alphaErr != nil {
			return 0, false
		}
		return core.RGBA(uint32(rgb), float32(alpha)/255), true
	}
	if len(value) <= 5 {
		value = strings.Repeat("0", 6-len(value)) + value
	}
	if len(value) != 6 {
		return 0, false
	}
	parsed, err := strconv.ParseUint(value, 16, 24)
	return core.RGB(uint32(parsed)), err == nil
}

func ideaEditorSchemeBase(parent string, colors map[string]core.Color) appearanceSetting {
	parent = strings.ToLower(parent)
	if strings.Contains(parent, "dark") || strings.Contains(parent, "darcula") || strings.Contains(parent, "monokai") {
		return islandsDark
	}
	background, ok := colors["editorSurface"]
	if !ok {
		background, ok = colors["editorGutterBackground"]
	}
	if ok {
		rgb := uint32(background) >> 8
		if (rgb>>16)*299+(rgb>>8&0xff)*587+(rgb&0xff)*114 < 128000 {
			return islandsDark
		}
	}
	return islandsLight
}

func editorSchemeID(scheme appearanceSetting) string {
	if scheme < followSystem || scheme > solarizedDark {
		return defaultEditorSchemeID
	}
	return themeOptions[scheme].id
}

func editorSchemeFromID(id string) (appearanceSetting, bool) {
	for scheme := followSystem; scheme <= solarizedDark; scheme++ {
		if editorSchemeID(scheme) == id {
			return scheme, true
		}
	}
	return followSystem, false
}

func editorSchemeHasTheme(id string, custom map[string]importedEditorScheme, fallback appearanceSetting) bool {
	if scheme, ok := custom[id]; ok && len(scheme.Colors) > 0 {
		return true
	}
	if id == defaultEditorSchemeID {
		return false
	}
	if scheme, ok := editorSchemeFromID(id); ok {
		return scheme != followSystem
	}
	if _, ok := custom[id]; ok {
		return true
	}
	return fallback != followSystem
}

func editorSchemeTheme(id string, custom map[string]importedEditorScheme, fallback appearanceSetting, accent uint32, redGreen bool) (*core.Theme, core.Appearance, bool) {
	if scheme, ok := custom[id]; ok {
		base := scheme.Base
		if base == followSystem {
			base = fallback
		}
		if base == followSystem {
			base = islandsLight
		}
		theme, look := workbenchTheme(base, accent, redGreen)
		theme = theme.Clone()
		for role, color := range scheme.Colors {
			theme.Light.SetColor(role, color)
			theme.Dark.SetColor(role, color)
		}
		return theme, look, true
	}
	if id == defaultEditorSchemeID {
		return nil, core.AppearanceSystem, false
	}
	if base, ok := editorSchemeFromID(id); ok {
		theme, look := workbenchTheme(base, accent, redGreen)
		return theme, look, true
	}
	if fallback == followSystem {
		return nil, core.AppearanceSystem, false
	}
	theme, look := workbenchTheme(fallback, accent, redGreen)
	return theme, look, true
}

func editorSchemeName(id string, custom map[string]importedEditorScheme, tr locales.Messages) string {
	if scheme, ok := editorSchemeFromID(id); ok {
		if scheme == followSystem {
			return tr.EditorThemeDefault()
		}
		return themeOptions[scheme].label(tr)
	}
	return custom[id].Name
}

func editorSchemeFilenameName(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if name == "." || name == string(filepath.Separator) || strings.TrimSpace(name) == "" {
		return "Imported scheme"
	}
	return name
}

func editorSchemeExportFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Color Scheme"
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`/\\:*?"<>|`, r) {
			return '-'
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if name == "" {
		name = "Color Scheme"
	}
	return name + ".icls"
}
