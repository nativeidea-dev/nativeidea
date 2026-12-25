// Package plugins implements NativeIDEA's native plugin runtime, dual-manifest
// packaging, Ed25519 signature & trust verification, safe read-only staging,
// lifecycle management with automatic first-boot rollback and resident restart
// semantics, and static community marketplace client over NSGo's nativeext ABI.
package plugins

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/nsgo-dev/nsgo/nativeext"
	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/semver"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
)

const (
	PluginManifestFileName    = "nativeidea-plugin.yaml"
	NativeExtManifestFileName = "nativeext.yaml"
	PluginManifestSchema      = 1

	// Well-known runtime permission identifiers declared in nativeidea-plugin.yaml.
	PermissionSecrets   = "secrets"
	PermissionSSHTunnel = "ssh_tunnel"
)

var (
	ErrInvalidPluginManifest = errors.New("plugins: invalid nativeidea-plugin.yaml")
	ErrIncompatibleIDE       = errors.New("plugins: plugin requires a newer NativeIDEA version")
	ErrPluginNotFound        = errors.New("plugins: plugin not found")
	ErrPluginRevoked         = errors.New("plugins: plugin is revoked")
	ErrProjectUntrusted      = errors.New("plugins: project plugins are blocked in Restricted Mode")
)

var (
	publisherPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,38}$`)
	pluginIDPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,38}\.[a-z0-9][a-z0-9._-]{0,62}$`)
)

// PluginManifest is parsed from nativeidea-plugin.yaml inside a plugin package
// or directory. It describes IDE metadata, activation triggers, and static
// contributions that can be registered on startup without calling dlopen.
type PluginManifest struct {
	SchemaVersion    int               `yaml:"schema_version,omitempty" json:"schema_version,omitempty"`
	ID               string            `yaml:"id" json:"id"`
	Name             string            `yaml:"name" json:"name"`
	Publisher        string            `yaml:"publisher" json:"publisher"`
	Version          string            `yaml:"version" json:"version"`
	MinIDEVersion    string            `yaml:"min_ide_version,omitempty" json:"min_ide_version,omitempty"`
	Description      string            `yaml:"description,omitempty" json:"description,omitempty"`
	Category         string            `yaml:"category,omitempty" json:"category,omitempty"`
	Icon             string            `yaml:"icon,omitempty" json:"icon,omitempty"`
	Homepage         string            `yaml:"homepage,omitempty" json:"homepage,omitempty"`
	Repository       string            `yaml:"repository,omitempty" json:"repository,omitempty"`
	ReleaseNotes     string            `yaml:"release_notes,omitempty" json:"release_notes,omitempty"`
	Permissions      []string          `yaml:"permissions,omitempty" json:"permissions,omitempty"`
	ActivationEvents []string          `yaml:"activation_events,omitempty" json:"activation_events,omitempty"`
	Contributes      StaticContributes `yaml:"contributes,omitempty" json:"contributes,omitempty"`
}

// StaticContributes lists contributions declared in nativeidea-plugin.yaml.
type StaticContributes struct {
	Actions        []ActionContribution        `yaml:"actions,omitempty" json:"actions,omitempty"`
	ToolWindows    []ToolWindowContribution    `yaml:"tool_windows,omitempty" json:"tool_windows,omitempty"`
	StatusBar      []StatusBarContribution     `yaml:"status_bar,omitempty" json:"status_bar,omitempty"`
	UIThemes       []UIThemeContribution       `yaml:"ui_themes,omitempty" json:"ui_themes,omitempty"`
	FileIconThemes []FileIconThemeContribution `yaml:"file_icon_themes,omitempty" json:"file_icon_themes,omitempty"`
	ColorSchemes   []ColorSchemeContribution   `yaml:"color_schemes,omitempty" json:"color_schemes,omitempty"`
	SettingsSchema []SettingsPageContribution  `yaml:"settings_schema,omitempty" json:"settings_schema,omitempty"`
}

type StatusBarContribution struct {
	ID       string `yaml:"id" json:"id"`
	Text     string `yaml:"text" json:"text"`
	Tooltip  string `yaml:"tooltip,omitempty" json:"tooltip,omitempty"`
	ActionID string `yaml:"action_id,omitempty" json:"action_id,omitempty"`
}

type ActionContribution struct {
	ID              string   `yaml:"id" json:"id"`
	Title           string   `yaml:"title" json:"title"`
	Menu            string   `yaml:"menu,omitempty" json:"menu,omitempty"`
	Shortcut        string   `yaml:"shortcut,omitempty" json:"shortcut,omitempty"`
	Keywords        []string `yaml:"keywords,omitempty" json:"keywords,omitempty"`
	Description     string   `yaml:"description,omitempty" json:"description,omitempty"`
	RequiresProject bool     `yaml:"requires_project,omitempty" json:"requires_project,omitempty"`
	EditorOnly      bool     `yaml:"editor_only,omitempty" json:"editor_only,omitempty"`
}

type ToolWindowContribution struct {
	ID    string `yaml:"id" json:"id"`
	Title string `yaml:"title" json:"title"`
	Slot  string `yaml:"slot,omitempty" json:"slot,omitempty"`
	Icon  string `yaml:"icon,omitempty" json:"icon,omitempty"`
	OnUse *bool  `yaml:"on_use,omitempty" json:"on_use,omitempty"`
}

type UIThemeContribution struct {
	ID   string `yaml:"id" json:"id"`
	Name string `yaml:"name" json:"name"`
	Path string `yaml:"path" json:"path"`
	Dark bool   `yaml:"dark,omitempty" json:"dark,omitempty"`
}

type FileIconThemeContribution struct {
	ID   string `yaml:"id" json:"id"`
	Name string `yaml:"name" json:"name"`
	Path string `yaml:"path" json:"path"`
}

type ColorSchemeContribution struct {
	ID   string `yaml:"id" json:"id"`
	Name string `yaml:"name" json:"name"`
	Path string `yaml:"path" json:"path"`
}

type SettingsPageContribution struct {
	ID          string                    `yaml:"id" json:"id"`
	Title       string                    `yaml:"title" json:"title"`
	Description string                    `yaml:"description,omitempty" json:"description,omitempty"`
	Fields      []pluginapi.SettingsField `yaml:"fields,omitempty" json:"fields,omitempty"`
}

// ParsePluginManifest strictly parses and validates nativeidea-plugin.yaml bytes.
func ParsePluginManifest(data []byte) (*PluginManifest, error) {
	var m PluginManifest
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPluginManifest, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: unexpected trailing YAML document", ErrInvalidPluginManifest)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Validate checks required fields, publisher namespace binding, semver format,
// activation events, and relative contribution paths.
func (m *PluginManifest) Validate() error {
	if m == nil {
		return fmt.Errorf("%w: nil manifest", ErrInvalidPluginManifest)
	}
	if m.SchemaVersion == 0 {
		m.SchemaVersion = PluginManifestSchema
	}
	if m.SchemaVersion != PluginManifestSchema {
		return fmt.Errorf("%w: unsupported schema_version %d", ErrInvalidPluginManifest, m.SchemaVersion)
	}
	m.ID = strings.TrimSpace(strings.ToLower(m.ID))
	m.Publisher = strings.TrimSpace(strings.ToLower(m.Publisher))
	m.Name = strings.TrimSpace(m.Name)
	m.Version = strings.TrimSpace(m.Version)
	if !pluginIDPattern.MatchString(m.ID) {
		return fmt.Errorf("%w: id %q must match <publisher>.<name>", ErrInvalidPluginManifest, m.ID)
	}
	prefix, _, _ := strings.Cut(m.ID, ".")
	if m.Publisher == "" {
		m.Publisher = prefix
	}
	if !publisherPattern.MatchString(m.Publisher) {
		return fmt.Errorf("%w: invalid publisher %q", ErrInvalidPluginManifest, m.Publisher)
	}
	if prefix != m.Publisher {
		return fmt.Errorf("%w: id %q does not belong to publisher namespace %q", ErrInvalidPluginManifest, m.ID, m.Publisher)
	}
	if m.Name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidPluginManifest)
	}
	if m.Version == "" || !semver.IsValid(normalizeSemver(m.Version)) {
		return fmt.Errorf("%w: invalid semver version %q", ErrInvalidPluginManifest, m.Version)
	}
	if m.MinIDEVersion != "" && !semver.IsValid(normalizeSemver(m.MinIDEVersion)) {
		return fmt.Errorf("%w: invalid min_ide_version %q", ErrInvalidPluginManifest, m.MinIDEVersion)
	}
	m.Icon = strings.TrimSpace(m.Icon)
	if m.Icon != "" && !isSafeRelPath(m.Icon) {
		return fmt.Errorf("%w: invalid icon path %q", ErrInvalidPluginManifest, m.Icon)
	}
	for i, perm := range m.Permissions {
		if containsControlChar(perm) {
			return fmt.Errorf("%w: invalid permission %q", ErrInvalidPluginManifest, perm)
		}
		trimmed := strings.TrimSpace(perm)
		if trimmed == "" {
			return fmt.Errorf("%w: invalid permission %q", ErrInvalidPluginManifest, perm)
		}
		m.Permissions[i] = trimmed
	}
	for _, ev := range m.ActivationEvents {
		if !validActivationEvent(ev) {
			return fmt.Errorf("%w: unsupported activation_event %q", ErrInvalidPluginManifest, ev)
		}
	}
	for _, a := range m.Contributes.Actions {
		if strings.TrimSpace(a.ID) == "" || strings.TrimSpace(a.Title) == "" {
			return fmt.Errorf("%w: contributed action requires id and title", ErrInvalidPluginManifest)
		}
	}
	for _, tw := range m.Contributes.ToolWindows {
		if strings.TrimSpace(tw.ID) == "" || strings.TrimSpace(tw.Title) == "" {
			return fmt.Errorf("%w: contributed tool window requires id and title", ErrInvalidPluginManifest)
		}
	}
	for _, sb := range m.Contributes.StatusBar {
		if strings.TrimSpace(sb.ID) == "" {
			return fmt.Errorf("%w: contributed status bar item requires id", ErrInvalidPluginManifest)
		}
	}
	for _, th := range m.Contributes.UIThemes {
		if strings.TrimSpace(th.ID) == "" || !isSafeRelPath(th.Path) {
			return fmt.Errorf("%w: contributed ui_theme %q has invalid id or path", ErrInvalidPluginManifest, th.ID)
		}
	}
	for _, ic := range m.Contributes.FileIconThemes {
		if strings.TrimSpace(ic.ID) == "" || !isSafeRelPath(ic.Path) {
			return fmt.Errorf("%w: contributed file_icon_theme %q has invalid id or path", ErrInvalidPluginManifest, ic.ID)
		}
	}
	for _, cs := range m.Contributes.ColorSchemes {
		if strings.TrimSpace(cs.ID) == "" || !isSafeRelPath(cs.Path) {
			return fmt.Errorf("%w: contributed color_scheme %q has invalid id or path", ErrInvalidPluginManifest, cs.ID)
		}
	}
	return nil
}

// CompatibleWithIDE checks whether currentIDEVersion satisfies m.MinIDEVersion.
func (m *PluginManifest) CompatibleWithIDE(currentIDEVersion string) bool {
	if m == nil {
		return true
	}
	return ideVersionCompatible(m.MinIDEVersion, currentIDEVersion)
}

// ResolveIconPath safely resolves m.Icon inside pluginDir. It returns ("", false, nil)
// when no icon is configured, or an error when the icon path is absolute, attempts
// path traversal, or escapes pluginDir (including through symlinks on existing files
// or on existing ancestor directories of not-yet-created files).
func (m *PluginManifest) ResolveIconPath(pluginDir string) (string, bool, error) {
	if m == nil {
		return "", false, nil
	}
	raw := strings.TrimSpace(m.Icon)
	if raw == "" {
		return "", false, nil
	}
	if !isSafeRelPath(raw) {
		return "", true, fmt.Errorf("%w: invalid icon path %q", ErrInvalidPluginManifest, raw)
	}
	pluginDir = strings.TrimSpace(pluginDir)
	if pluginDir == "" {
		return "", true, fmt.Errorf("%w: empty plugin directory for icon %q", ErrInvalidPluginManifest, raw)
	}
	absDir, err := filepath.Abs(pluginDir)
	if err != nil {
		return "", true, err
	}
	normalized := strings.ReplaceAll(raw, `\`, "/")
	cleanRel := filepath.Clean(filepath.FromSlash(normalized))
	target := filepath.Join(absDir, cleanRel)
	if !pathStrictlyWithinDir(absDir, target) {
		return "", true, fmt.Errorf("%w: icon path %q escapes plugin directory", ErrInvalidPluginManifest, raw)
	}
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return "", true, fmt.Errorf("%w: resolve plugin directory: %v", ErrInvalidPluginManifest, err)
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err == nil {
		if !pathStrictlyWithinDir(realDir, realTarget) {
			return "", true, fmt.Errorf("%w: icon path %q escapes plugin directory via symlink", ErrInvalidPluginManifest, raw)
		}
		return target, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", true, fmt.Errorf("%w: resolve icon path %q: %v", ErrInvalidPluginManifest, raw, err)
	}
	// Target does not exist yet: walk upward to the nearest existing ancestor
	// and ensure it stays within realDir (blocking symlinked parent escapes).
	cur := filepath.Dir(target)
	for {
		realAnc, ancErr := filepath.EvalSymlinks(cur)
		if ancErr == nil {
			if realAnc != realDir && !pathStrictlyWithinDir(realDir, realAnc) {
				return "", true, fmt.Errorf("%w: icon ancestor for %q escapes plugin directory via symlink", ErrInvalidPluginManifest, raw)
			}
			break
		}
		if !errors.Is(ancErr, os.ErrNotExist) {
			return "", true, fmt.Errorf("%w: resolve icon ancestor for %q: %v", ErrInvalidPluginManifest, raw, ancErr)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", true, fmt.Errorf("%w: icon ancestor for %q escapes plugin directory", ErrInvalidPluginManifest, raw)
		}
		cur = parent
	}
	return target, true, nil
}

func pathStrictlyWithinDir(baseDir, candidate string) bool {
	rel, err := filepath.Rel(baseDir, candidate)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// HasPermission reports whether m declares permission (trimmed, case-insensitive).
func (m *PluginManifest) HasPermission(permission string) bool {
	if m == nil {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(permission))
	if want == "" {
		return false
	}
	for _, perm := range m.Permissions {
		if strings.ToLower(strings.TrimSpace(perm)) == want {
			return true
		}
	}
	return false
}

// SanitizePluginDirID strictly validates pluginID for use as a single
// host-provisioned directory segment under plugin-data/ and plugin-cache/.
// It rejects empty IDs, whitespace, path separators, drive/colon characters,
// parent-directory traversal (".."), leading/trailing dots or dashes, Windows
// reserved device names (including dotted forms like "con.demo"), and control chars.
func SanitizePluginDirID(pluginID string) (string, error) {
	if pluginID == "" || strings.TrimSpace(pluginID) != pluginID {
		return "", fmt.Errorf("%w: empty or whitespace-padded plugin id %q", ErrInvalidPluginManifest, pluginID)
	}
	if len(pluginID) > 128 {
		return "", fmt.Errorf("%w: plugin id %q exceeds maximum length", ErrInvalidPluginManifest, pluginID)
	}
	if pluginID == "." || pluginID == ".." || strings.Contains(pluginID, "..") {
		return "", fmt.Errorf("%w: unsafe plugin id %q", ErrInvalidPluginManifest, pluginID)
	}
	if strings.ContainsAny(pluginID, `/\:`+"\x00") {
		return "", fmt.Errorf("%w: unsafe path characters in plugin id %q", ErrInvalidPluginManifest, pluginID)
	}
	first, last := pluginID[0], pluginID[len(pluginID)-1]
	if first == '.' || first == '-' || last == '.' || last == '-' {
		return "", fmt.Errorf("%w: invalid plugin id boundary characters in %q", ErrInvalidPluginManifest, pluginID)
	}
	for i := 0; i < len(pluginID); i++ {
		c := pluginID[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '.' && c != '_' && c != '-' {
			return "", fmt.Errorf("%w: invalid character in plugin id %q", ErrInvalidPluginManifest, pluginID)
		}
	}
	seg := strings.ToLower(pluginID)
	if isWindowsReservedDeviceName(seg) {
		return "", fmt.Errorf("%w: reserved device name in plugin id %q", ErrInvalidPluginManifest, pluginID)
	}
	if filepath.Base(seg) != seg || seg == "." || seg == ".." {
		return "", fmt.Errorf("%w: unsafe plugin id %q", ErrInvalidPluginManifest, pluginID)
	}
	return seg, nil
}

func isWindowsReservedDeviceName(lowerName string) bool {
	stem, _, _ := strings.Cut(lowerName, ".")
	switch stem {
	case "con", "prn", "aux", "nul",
		"com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9",
		"lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9":
		return true
	default:
		return false
	}
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// HasStartupActivation reports whether m explicitly declares onStartup.
func (m *PluginManifest) HasStartupActivation() bool {
	for _, ev := range m.ActivationEvents {
		if ev == "onStartup" {
			return true
		}
	}
	return false
}

// MatchesCommand reports whether invoking actionID should lazily activate m.
func (m *PluginManifest) MatchesCommand(actionID string) bool {
	want := "onCommand:" + actionID
	for _, ev := range m.ActivationEvents {
		if ev == want {
			return true
		}
	}
	for _, a := range m.Contributes.Actions {
		if a.ID == actionID {
			return true
		}
	}
	return false
}

// MatchesView reports whether opening viewID should lazily activate m.
func (m *PluginManifest) MatchesView(viewID string) bool {
	want := "onView:" + viewID
	for _, ev := range m.ActivationEvents {
		if ev == want {
			return true
		}
	}
	for _, tw := range m.Contributes.ToolWindows {
		if tw.ID == viewID {
			return true
		}
	}
	return false
}

// MatchesLanguage reports whether opening a file of languageID should lazily activate m.
func (m *PluginManifest) MatchesLanguage(languageID string) bool {
	want := "onlanguage:" + strings.ToLower(strings.TrimSpace(languageID))
	for _, ev := range m.ActivationEvents {
		if strings.ToLower(ev) == want {
			return true
		}
	}
	return false
}

// MatchesWorkspace reports whether any slash-normalized relative workspace file
// satisfies an onWorkspaceContains:<glob> activation event.
func (m *PluginManifest) MatchesWorkspace(relFiles []string) bool {
	for _, ev := range m.ActivationEvents {
		glob, ok := strings.CutPrefix(ev, "onWorkspaceContains:")
		if !ok || glob == "" {
			continue
		}
		for _, f := range relFiles {
			clean := filepath.ToSlash(f)
			if matched, _ := doublestar.Match(glob, clean); matched {
				return true
			}
			if matched, _ := doublestar.Match(glob, filepath.Base(clean)); matched {
				return true
			}
		}
	}
	return false
}

// DualManifest bundles nativeidea-plugin.yaml with the optional strict
// nativeext.yaml parsed via nativeext.ParseManifest.
type DualManifest struct {
	Plugin    *PluginManifest
	NativeExt *nativeext.Manifest
	Dir       string
}

// LoadDualManifest reads nativeidea-plugin.yaml and optional nativeext.yaml
// from dir without loading or executing any native code.
func LoadDualManifest(dir string) (*DualManifest, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	pluginBytes, err := os.ReadFile(filepath.Join(absDir, PluginManifestFileName))
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %v", ErrInvalidPluginManifest, PluginManifestFileName, err)
	}
	pm, err := ParsePluginManifest(pluginBytes)
	if err != nil {
		return nil, err
	}

	dm := &DualManifest{
		Plugin: pm,
		Dir:    absDir,
	}

	extPath := filepath.Join(absDir, NativeExtManifestFileName)
	extBytes, err := os.ReadFile(extPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return dm, nil
		}
		return nil, err
	}
	em, err := nativeext.ParseManifest(extBytes)
	if err != nil {
		return nil, err
	}
	em.Dir = absDir
	if em.ID != pm.ID {
		return nil, fmt.Errorf("%w: nativeext.yaml id %q does not match nativeidea-plugin.yaml id %q",
			ErrInvalidPluginManifest, em.ID, pm.ID)
	}
	if em.Version != pm.Version {
		return nil, fmt.Errorf("%w: nativeext.yaml version %q does not match nativeidea-plugin.yaml version %q",
			ErrInvalidPluginManifest, em.Version, pm.Version)
	}
	dm.NativeExt = em
	return dm, nil
}

func validActivationEvent(ev string) bool {
	if ev == "onStartup" {
		return true
	}
	for _, prefix := range []string{"onCommand:", "onView:", "onLanguage:", "onWorkspaceContains:"} {
		if rest, ok := strings.CutPrefix(ev, prefix); ok && strings.TrimSpace(rest) != "" {
			return true
		}
	}
	return false
}

func isSafeRelPath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || strings.Contains(p, "\x00") {
		return false
	}
	if len(p) >= 2 && p[1] == ':' {
		return false
	}
	normalized := strings.ReplaceAll(p, `\`, "/")
	if strings.HasPrefix(normalized, "/") {
		return false
	}
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return false
		}
	}
	clean := filepath.Clean(filepath.FromSlash(normalized))
	return filepath.VolumeName(clean) == "" && !filepath.IsAbs(clean) && clean != "." && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

func normalizeSemver(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "V") {
		v = "v" + v[1:]
	} else if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	return v
}

// ideVersionCompatible checks whether currentIDEVersion satisfies minIDEVersion.
// A non-empty malformed minIDEVersion fails closed (returns false); an empty or
// non-semver local development currentIDEVersion remains permissive.
func ideVersionCompatible(minIDEVersion, currentIDEVersion string) bool {
	minRaw := strings.TrimSpace(minIDEVersion)
	if minRaw == "" {
		return true
	}
	minVer := normalizeSemver(minRaw)
	if !semver.IsValid(minVer) {
		return false
	}
	curRaw := strings.TrimSpace(currentIDEVersion)
	if curRaw == "" {
		return true
	}
	cur := normalizeSemver(curRaw)
	if !semver.IsValid(cur) {
		return true
	}
	return semver.Compare(cur, minVer) >= 0
}

// CompareVersions compares two semver strings, returning -1, 0, or +1.
func CompareVersions(a, b string) int {
	sa, sb := normalizeSemver(a), normalizeSemver(b)
	if semver.IsValid(sa) && semver.IsValid(sb) {
		return semver.Compare(sa, sb)
	}
	return strings.Compare(a, b)
}
