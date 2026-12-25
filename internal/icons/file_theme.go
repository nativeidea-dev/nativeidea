package icons

import (
	"archive/zip"
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/pelletier/go-toml/v2"
)

const (
	MaxFileIconThemeArchiveBytes = 16 << 20
	maxFileIconThemeJSONBytes    = 1 << 20
	maxFileIconThemeSVGBytes     = 64 << 10
	maxFileIconThemeSVGTotal     = 4 << 20
	maxFileIconThemeIcons        = 5000
	maxFileIconThemeMappings     = 20_000
	maxFileIconThemeEntries      = 20_000
	maxFileIconThemesPerPackage  = 16
	maxSVGUseElements            = 32
)

const (
	svgNamespace   = "http://www.w3.org/2000/svg"
	xlinkNamespace = "http://www.w3.org/1999/xlink"
)

var (
	fileIconThemeIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	localSVGURLPattern     = regexp.MustCompile(`(?i)^url\(\s*#[A-Za-z0-9_.-]+\s*\)$`)
	localSVGFragment       = regexp.MustCompile(`^#[A-Za-z0-9_.-]+$`)
	allowedSVGElements     = stringSet(
		"svg g path rect circle ellipse line polyline polygon defs linearGradient radialGradient stop clipPath use symbol text tspan title desc",
	)
	allowedSVGAttributes = stringSet(
		"id viewBox width height x y x1 y1 x2 y2 cx cy r rx ry fx fy fr d points fill fill-opacity fill-rule stroke stroke-width stroke-linecap stroke-linejoin stroke-miterlimit stroke-dasharray stroke-dashoffset stroke-opacity opacity transform gradientUnits gradientTransform offset stop-color stop-opacity clipPathUnits clip-rule clip-path preserveAspectRatio href data-tint data-themed font-family font-size font-weight font-style letter-spacing text-anchor dx dy",
	)
)

// FileIconTheme contains the data needed to map names to sanitised SVG assets.
// It is safe to persist in application settings.
type FileIconTheme struct {
	Name string `json:"name"`
	fileIconMappings
	Assets map[string]fileIconAsset `json:"assets"`
}

type fileIconAsset struct {
	Light string `json:"light"`
	Dark  string `json:"dark,omitempty"`
}

type FileIconThemePattern struct {
	Pattern    string `json:"pattern"`
	Icon       string `json:"icon"`
	Target     string `json:"target,omitempty"`
	Path       bool   `json:"path,omitempty"`
	IgnoreCase bool   `json:"ignoreCase,omitempty"`
	Group      string `json:"group,omitempty"`
	OpenIcon   string `json:"openIcon,omitempty"`
}

type fileIconMappings struct {
	File           string                 `json:"file,omitempty"`
	Folder         string                 `json:"folder,omitempty"`
	FolderExpanded string                 `json:"folderExpanded,omitempty"`
	FolderOpen     string                 `json:"folderOpen,omitempty"`
	FileExtensions map[string]string      `json:"fileExtensions,omitempty"`
	FileNames      map[string]string      `json:"fileNames,omitempty"`
	FolderNames    map[string]string      `json:"folderNames,omitempty"`
	Patterns       []FileIconThemePattern `json:"patterns,omitempty"`
	Overrides      map[string]string      `json:"overrides,omitempty"`
	Groups         []FileIconThemeGroup   `json:"groups,omitempty"`
	Choices        []FileIconThemeChoice  `json:"choices,omitempty"`
	Accent         bool                   `json:"accent,omitempty"`
	Settings       []FileIconThemeSection `json:"settings,omitempty"`
}

type fileIconThemeDocument struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	fileIconMappings
	IconDefinitions map[string]jsontext.Value `json:"iconDefinitions"`
}

type fileIconThemeDefinition struct {
	Light string `json:"light"`
	Dark  string `json:"dark"`
}

type iconThemeContribution struct {
	ID    string `toml:"id"`
	Label string `toml:"label"`
	Path  string `toml:"path"`
}

type iconThemeManifest struct {
	Contributes struct {
		Themes []iconThemeContribution `toml:"iconThemes"`
	} `toml:"contributes"`
}

func ParseFileIconThemePackage(filename string, data []byte) ([]FileIconTheme, error) {
	if len(data) > MaxFileIconThemeArchiveBytes {
		return nil, fmt.Errorf("theme package exceeds %d MiB", MaxFileIconThemeArchiveBytes>>20)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("read theme archive: %w", err)
	}
	if len(archive.File) > maxFileIconThemeEntries {
		return nil, fmt.Errorf("theme archive contains more than %d entries", maxFileIconThemeEntries)
	}
	entries := make(map[string]*zip.File, len(archive.File))
	var manifests, documents []string
	for _, entry := range archive.File {
		name := strings.TrimSuffix(entry.Name, "/")
		if !validThemePath(name) {
			return nil, fmt.Errorf("theme archive contains an invalid path %q", entry.Name)
		}
		if !entry.Mode().IsRegular() && !entry.Mode().IsDir() {
			return nil, fmt.Errorf("theme archive contains a non-regular entry %q", entry.Name)
		}
		if entries[name] != nil {
			return nil, fmt.Errorf("theme archive contains duplicate path %q", name)
		}
		entries[name] = entry
		if entry.Mode().IsDir() || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		switch strings.ToLower(path.Base(name)) {
		case "plugin.toml":
			manifests = append(manifests, name)
		case "theme.json":
			documents = append(documents, name)
		}
	}
	var contributions []iconThemeContribution
	root := "."
	switch {
	case len(manifests) == 1:
		manifestPath := manifests[0]
		root = path.Dir(manifestPath)
		source, err := readThemeEntry(entries[manifestPath], maxFileIconThemeJSONBytes)
		if err != nil {
			return nil, fmt.Errorf("read plugin.toml: %w", err)
		}
		var manifest iconThemeManifest
		if err := toml.Unmarshal(source, &manifest); err != nil {
			return nil, fmt.Errorf("parse plugin.toml: %w", err)
		}
		contributions = manifest.Contributes.Themes
	case len(manifests) > 1:
		return nil, errors.New("theme archive contains more than one plugin.toml file")
	case len(documents) == 1:
		contributions = []iconThemeContribution{{Path: documents[0]}}
	default:
		return nil, errors.New("theme archive must contain one theme.json file or a plugin.toml manifest")
	}
	if len(contributions) == 0 || len(contributions) > maxFileIconThemesPerPackage {
		return nil, fmt.Errorf("theme package must declare 1 to %d icon themes", maxFileIconThemesPerPackage)
	}

	remaining := maxFileIconThemeSVGTotal
	seen := make(map[string]bool, len(contributions))
	themes := make([]FileIconTheme, 0, len(contributions))
	for _, info := range contributions {
		if len(manifests) != 0 && (!fileIconThemeIDPattern.MatchString(info.ID) || seen[info.ID]) {
			return nil, fmt.Errorf("invalid or duplicate icon theme id %q", info.ID)
		}
		seen[info.ID] = true
		themePath := path.Join(root, info.Path)
		if !validThemePath(info.Path) || !strings.EqualFold(path.Ext(info.Path), ".json") || entries[themePath] == nil || !entries[themePath].Mode().IsRegular() {
			return nil, fmt.Errorf("invalid or missing theme document %q", info.Path)
		}
		theme, err := parseFileIconTheme(entries, themePath, root, info.Label, filename, &remaining)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", themePath, err)
		}
		themes = append(themes, theme)
	}
	return themes, nil
}

func validThemePath(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\:\x00")
}

func parseFileIconTheme(entries map[string]*zip.File, filename, root, label, archiveName string, remaining *int) (FileIconTheme, error) {
	dataJSON, err := readThemeEntry(entries[filename], maxFileIconThemeJSONBytes)
	if err != nil {
		return FileIconTheme{}, fmt.Errorf("read theme.json: %w", err)
	}
	var document fileIconThemeDocument
	if err := json.Unmarshal(dataJSON, &document); err != nil {
		return FileIconTheme{}, fmt.Errorf("parse theme.json: %w", err)
	}
	if len(document.IconDefinitions) == 0 {
		return FileIconTheme{}, errors.New("theme.json has no iconDefinitions")
	}
	if len(document.IconDefinitions) > maxFileIconThemeIcons {
		return FileIconTheme{}, fmt.Errorf("theme.json contains more than %d icons", maxFileIconThemeIcons)
	}

	name := strings.TrimSpace(label)
	if name == "" {
		name = strings.TrimSpace(document.Name)
	}
	if name == "" {
		name = strings.TrimSpace(document.Label)
	}
	if name == "" {
		name = strings.TrimSuffix(path.Base(archiveName), path.Ext(archiveName))
	}
	if len(name) == 0 || len(name) > 160 {
		return FileIconTheme{}, errors.New("theme name must have 1 to 160 characters")
	}
	fileExtensions, err := normalizeFileIconMap(document.FileExtensions)
	if err != nil {
		return FileIconTheme{}, fmt.Errorf("fileExtensions: %w", err)
	}
	fileNames, err := normalizeFileIconMap(document.FileNames)
	if err != nil {
		return FileIconTheme{}, fmt.Errorf("fileNames: %w", err)
	}
	folderNames, err := normalizeFileIconMap(document.FolderNames)
	if err != nil {
		return FileIconTheme{}, fmt.Errorf("folderNames: %w", err)
	}
	theme := FileIconTheme{Name: name, fileIconMappings: document.fileIconMappings, Assets: make(map[string]fileIconAsset, len(document.IconDefinitions))}
	theme.FileExtensions, theme.FileNames, theme.FolderNames = fileExtensions, fileNames, folderNames
	if err := validateFileIconTheme(theme, document.IconDefinitions); err != nil {
		return FileIconTheme{}, err
	}
	assets := make(map[string]string)
	readAsset := func(assetPath string) (string, error) {
		if source, ok := assets[assetPath]; ok {
			return source, nil
		}
		source, err := readAndSanitizeThemeIcon(entries, root, filename, assetPath)
		if err == nil {
			assets[assetPath] = source
		}
		return source, err
	}
	for id, raw := range document.IconDefinitions {
		lightPath, darkPath, err := iconDefinitionPaths(raw)
		if err != nil {
			return FileIconTheme{}, fmt.Errorf("icon %q: %w", id, err)
		}
		light, err := readAsset(lightPath)
		if err != nil {
			return FileIconTheme{}, fmt.Errorf("icon %q light asset: %w", id, err)
		}
		asset := fileIconAsset{Light: light}
		if darkPath != "" {
			dark, err := readAsset(darkPath)
			if err != nil {
				return FileIconTheme{}, fmt.Errorf("icon %q dark asset: %w", id, err)
			}
			asset.Dark = dark
		}
		*remaining -= len(asset.Light) + len(asset.Dark)
		if *remaining < 0 {
			return FileIconTheme{}, fmt.Errorf("theme SVG data exceeds %d MiB", maxFileIconThemeSVGTotal>>20)
		}
		theme.Assets[id] = asset
	}
	return theme, nil
}

func iconDefinitionPaths(raw jsontext.Value) (string, string, error) {
	var light string
	if err := json.Unmarshal(raw, &light); err == nil {
		if light == "" {
			return "", "", errors.New("light SVG path is empty")
		}
		return light, "", nil
	}
	var definition fileIconThemeDefinition
	if err := json.Unmarshal(raw, &definition); err != nil {
		return "", "", fmt.Errorf("expected an SVG path or light/dark paths: %w", err)
	}
	if definition.Light == "" {
		return "", "", errors.New("light SVG path is empty")
	}
	return definition.Light, definition.Dark, nil
}

func readAndSanitizeThemeIcon(entries map[string]*zip.File, root, document, assetPath string) (string, error) {
	if !validThemePath(assetPath) || !strings.EqualFold(path.Ext(assetPath), ".svg") {
		return "", fmt.Errorf("invalid SVG path %q", assetPath)
	}
	entry := entries[path.Join(root, assetPath)]
	if entry == nil && root == "." {
		entry = entries[path.Join(path.Dir(document), assetPath)]
	}
	if entry == nil || !entry.Mode().IsRegular() {
		return "", fmt.Errorf("SVG asset %q is missing", assetPath)
	}
	data, err := readThemeEntry(entry, maxFileIconThemeSVGBytes)
	if err != nil {
		return "", err
	}
	sanitized, err := sanitizeThemeSVG(data, "", "", false)
	if err != nil {
		return "", err
	}
	if _, err := core.ParseSVG([]byte(sanitized)); err != nil {
		return "", fmt.Errorf("parse SVG: %w", err)
	}
	return sanitized, nil
}

func readThemeEntry(entry *zip.File, max int64) ([]byte, error) {
	if entry.UncompressedSize64 > uint64(max) {
		return nil, fmt.Errorf("entry exceeds %d KiB", max>>10)
	}
	input, err := entry.Open()
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(input, max+1))
	closeErr := input.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("entry exceeds %d KiB", max>>10)
	}
	return data, nil
}

func normalizeFileIconMap(values map[string]string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	result := make(map[string]string, len(values))
	for key, value := range values {
		normalized := strings.ToLower(key)
		if _, exists := result[normalized]; exists {
			return nil, fmt.Errorf("duplicate case-insensitive key %q", key)
		}
		result[normalized] = value
	}
	return result, nil
}

func validateFileIconTheme(theme FileIconTheme, definitions map[string]jsontext.Value) error {
	for id := range definitions {
		if !fileIconThemeIDPattern.MatchString(id) || strings.HasSuffix(id, "_dark") {
			return fmt.Errorf("invalid icon id %q", id)
		}
	}
	check := func(id, where string, optional bool) error {
		if id == "" {
			if optional {
				return nil
			}
			return fmt.Errorf("%s has an empty icon id", where)
		}
		if _, ok := definitions[id]; !ok {
			return fmt.Errorf("%s refers to unknown icon %q", where, id)
		}
		return nil
	}
	for label, icon := range map[string]string{"file": theme.File, "folder": theme.Folder, "folderExpanded": theme.FolderExpanded, "folderOpen": theme.FolderOpen} {
		if err := check(icon, label, true); err != nil {
			return err
		}
	}
	for name, icon := range theme.FileNames {
		if name == "" || strings.ContainsAny(name, "/\\") {
			return fmt.Errorf("invalid file name mapping %q", name)
		}
		if err := check(icon, "fileNames", false); err != nil {
			return err
		}
	}
	for extension, icon := range theme.FileExtensions {
		if extension == "" || strings.HasPrefix(extension, ".") || strings.ContainsAny(extension, "/\\") {
			return fmt.Errorf("invalid file extension mapping %q", extension)
		}
		if err := check(icon, "fileExtensions", false); err != nil {
			return err
		}
	}
	for name, icon := range theme.FolderNames {
		if name == "" || strings.ContainsAny(name, "/\\") {
			return fmt.Errorf("invalid folder name mapping %q", name)
		}
		if err := check(icon, "folderNames", false); err != nil {
			return err
		}
	}
	groups, err := validateFileIconSettings(theme)
	if err != nil {
		return err
	}
	mappings := len(theme.FileExtensions) + len(theme.FileNames) + len(theme.FolderNames) + len(theme.Patterns)
	checkOverrides := func(overrides map[string]string) error {
		mappings += len(overrides)
		for key, icon := range overrides {
			if !fileIconThemeIDPattern.MatchString(key) {
				return fmt.Errorf("invalid built-in icon name %q", key)
			}
			if err := check(icon, "overrides", false); err != nil {
				return err
			}
		}
		return nil
	}
	if err := checkOverrides(theme.Overrides); err != nil {
		return err
	}
	for _, choice := range theme.Choices {
		for _, variant := range choice.Options {
			if err := checkOverrides(variant.Overrides); err != nil {
				return err
			}
		}
	}
	if mappings > maxFileIconThemeMappings {
		return fmt.Errorf("theme.json contains more than %d mappings", maxFileIconThemeMappings)
	}
	for _, pattern := range theme.Patterns {
		if pattern.Target != "" && pattern.Target != "file" && pattern.Target != "folder" {
			return fmt.Errorf("pattern %q has invalid target %q", pattern.Pattern, pattern.Target)
		}
		if len(pattern.Pattern) == 0 || len(pattern.Pattern) > 512 {
			return fmt.Errorf("pattern length must be 1 to 512 characters")
		}
		if _, err := pattern.compile(); err != nil {
			return fmt.Errorf("invalid pattern %q: %w", pattern.Pattern, err)
		}
		if err := check(pattern.Icon, "patterns", false); err != nil {
			return err
		}
		if pattern.Group != "" && !groups[pattern.Group] {
			return fmt.Errorf("pattern %q refers to unknown group %q", pattern.Pattern, pattern.Group)
		}
		if pattern.OpenIcon != "" {
			if pattern.Target != "folder" {
				return fmt.Errorf("openIcon requires a folder pattern")
			}
			if err := check(pattern.OpenIcon, "patterns", false); err != nil {
				return err
			}
		}
	}
	return nil
}

func stringSet(values string) map[string]struct{} {
	set := make(map[string]struct{})
	for _, value := range strings.Fields(values) {
		set[value] = struct{}{}
	}
	return set
}

// SanitizeSVG validates and sanitizes an untrusted inline SVG payload against
// NativeIDEA's strict element/attribute allowlist and size budget (<= 64 KiB).
// It rejects <script>, <foreignObject>, external href/url() references, on*
// event attributes, XML directives/entities, and excessive nesting.
func SanitizeSVG(source []byte) (string, error) {
	if len(source) == 0 {
		return "", errors.New("SVG payload is empty")
	}
	if len(source) > maxFileIconThemeSVGBytes {
		return "", fmt.Errorf("SVG exceeds %d KiB", maxFileIconThemeSVGBytes>>10)
	}
	return sanitizeThemeSVG(source, "", "", false)
}

// SanitizeMonochromeSVG validates and sanitizes an untrusted inline SVG payload
// and normalizes all visible fill, stroke, and gradient stop-color paints to
// currentColor so tool-window stripe icons remain strictly monochrome across
// light and dark themes.
func SanitizeMonochromeSVG(source []byte) (string, error) {
	if len(source) == 0 {
		return "", errors.New("SVG payload is empty")
	}
	if len(source) > maxFileIconThemeSVGBytes {
		return "", fmt.Errorf("SVG exceeds %d KiB", maxFileIconThemeSVGBytes>>10)
	}
	return sanitizeThemeSVG(source, "", "", true)
}

// ParseSanitizedSVG sanitizes an untrusted inline SVG payload and parses it
// into a native NSGo *core.SVG.
func ParseSanitizedSVG(source []byte) (*core.SVG, error) {
	sanitized, err := SanitizeSVG(source)
	if err != nil {
		return nil, err
	}
	svg, err := core.ParseSVG([]byte(sanitized))
	if err != nil {
		return nil, fmt.Errorf("parse SVG: %w", err)
	}
	return svg, nil
}

// ParseMonochromeSanitizedSVG sanitizes an untrusted inline SVG payload,
// normalizes visible paints to currentColor, and parses it into a *core.SVG.
func ParseMonochromeSanitizedSVG(source []byte) (*core.SVG, error) {
	sanitized, err := SanitizeMonochromeSVG(source)
	if err != nil {
		return nil, err
	}
	svg, err := core.ParseSVG([]byte(sanitized))
	if err != nil {
		return nil, fmt.Errorf("parse SVG: %w", err)
	}
	return svg, nil
}

func isTransparentSVGPaint(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "none", "transparent":
		return true
	default:
		return false
	}
}

func sanitizeThemeSVG(source []byte, themeColor, tint string, monochrome bool) (string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(source))
	var output bytes.Buffer
	encoder := xml.NewEncoder(&output)
	depth := 0
	textDepth := 0
	useCount := 0
	rootSeen := false
	rootClosed := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("invalid SVG XML: %w", err)
		}
		switch value := token.(type) {
		case xml.StartElement:
			if _, ok := allowedSVGElements[value.Name.Local]; !ok || value.Name.Space != "" && value.Name.Space != svgNamespace {
				return "", fmt.Errorf("unsupported SVG element %q", value.Name.Local)
			}
			if value.Name.Local == "use" {
				useCount++
				if useCount > maxSVGUseElements {
					return "", fmt.Errorf("SVG contains more than %d <use> elements", maxSVGUseElements)
				}
			}
			if !rootSeen && value.Name.Local != "svg" {
				return "", errors.New("SVG root element must be <svg>")
			}
			if rootClosed {
				return "", errors.New("SVG contains content after its root element")
			}
			if depth >= 48 {
				return "", errors.New("SVG elements are nested too deeply")
			}
			rootSeen = true
			start := xml.StartElement{Name: xml.Name{Local: value.Name.Local}}
			var paint string
			for _, attr := range value.Attr {
				if attr.Name.Space == "" && attr.Value == "true" {
					switch attr.Name.Local {
					case "data-themed":
						paint = themeColor
					case "data-tint":
						if tint != "" {
							paint = tint
						}
					}
				}
			}
			seenAttrs := make(map[string]bool, len(value.Attr))
			for _, attr := range value.Attr {
				if attr.Name.Space == "xmlns" || attr.Name == (xml.Name{Local: "xmlns"}) {
					continue
				}
				if attr.Name.Space != "" && !(attr.Name.Local == "href" && attr.Name.Space == xlinkNamespace) {
					return "", fmt.Errorf("namespaced SVG attribute %q is unsupported", attr.Name.Local)
				}
				name := attr.Name.Local
				if _, ok := allowedSVGAttributes[name]; !ok {
					return "", fmt.Errorf("unsupported SVG attribute %q", name)
				}
				if seenAttrs[name] {
					return "", fmt.Errorf("duplicate SVG attribute %q", name)
				}
				seenAttrs[name] = true
				if name == "href" && !localSVGFragment.MatchString(attr.Value) {
					return "", errors.New("SVG references must be local")
				}
				if strings.Contains(strings.ToLower(attr.Value), "url(") && !localSVGURLPattern.MatchString(attr.Value) {
					return "", errors.New("SVG URL references must be local")
				}
				if paint != "" && (name == "fill" || name == "stroke") {
					attr.Value = paint
				}
				if monochrome && (name == "fill" || name == "stroke" || name == "stop-color") && !isTransparentSVGPaint(attr.Value) {
					attr.Value = "currentColor"
				}
				start.Attr = append(start.Attr, xml.Attr{Name: xml.Name{Local: name}, Value: attr.Value})
			}
			if depth == 0 {
				if monochrome && !seenAttrs["fill"] {
					start.Attr = append(start.Attr, xml.Attr{Name: xml.Name{Local: "fill"}, Value: "currentColor"})
				}
				start.Attr = append(start.Attr, xml.Attr{Name: xml.Name{Local: "xmlns"}, Value: svgNamespace})
			}
			if err := encoder.EncodeToken(start); err != nil {
				return "", err
			}
			depth++
			if textDepth == 0 && value.Name.Local == "text" {
				textDepth = depth
			}
		case xml.EndElement:
			if depth == 0 {
				return "", errors.New("unexpected SVG closing element")
			}
			if err := encoder.EncodeToken(xml.EndElement{Name: xml.Name{Local: value.Name.Local}}); err != nil {
				return "", err
			}
			if depth == textDepth {
				textDepth = 0
			}
			depth--
			if depth == 0 {
				rootClosed = true
			}
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(value)) != 0 {
				return "", errors.New("text outside the SVG root element")
			}
			if textDepth != 0 {
				if err := encoder.EncodeToken(value); err != nil {
					return "", err
				}
			}
		case xml.Comment:
		case xml.ProcInst:
			if !strings.EqualFold(value.Target, "xml") || rootSeen {
				return "", errors.New("SVG processing instructions are unsupported")
			}
		case xml.Directive:
			return "", errors.New("SVG directives and entities are unsupported")
		}
	}
	if !rootSeen || !rootClosed || depth != 0 {
		return "", errors.New("SVG document is incomplete")
	}
	if err := encoder.Flush(); err != nil {
		return "", err
	}
	return output.String(), nil
}
