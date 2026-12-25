package workspace

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxIdeaConfigBytes = 512 << 10

type cachedIdeaDefaultsEntry struct {
	modTime  time.Time
	size     int64
	defaults IdeaProjectDefaults
	found    bool
}

var (
	ideaDefaultsCacheMu sync.RWMutex
	ideaDefaultsCache   = make(map[string]cachedIdeaDefaultsEntry)
)

// IdeaProjectDefaults holds read-only project defaults parsed from .idea/misc.xml
// when a project has no NativeIDEA-specific overrides yet.
type IdeaProjectDefaults struct {
	JDKName               string
	LanguageLevel         string
	TargetJavaMajor       int
	EnabledMavenProfiles  []string
	DisabledMavenProfiles []string
}

type ideaMiscProjectXML struct {
	Components []ideaMiscComponentXML `xml:"component"`
}

type ideaMiscComponentXML struct {
	Name          string              `xml:"name,attr"`
	LanguageLevel string              `xml:"languageLevel,attr"`
	ProjectJDK    string              `xml:"project-jdk-name,attr"`
	ProjectType   string              `xml:"project-jdk-type,attr"`
	Options       []ideaMiscOptionXML `xml:"option"`
}

type ideaMiscOptionXML struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
	List  struct {
		Options []struct {
			Value string `xml:"value,attr"`
		} `xml:"option"`
	} `xml:"list"`
}

// ReadIdeaProjectDefaults safely reads .idea/misc.xml inside projectRoot (using os.OpenRoot
// to prevent path traversal or symlink escape) and extracts JDK and Maven profile defaults.
// Results are cached by canonical root path and validated against file mtime/size.
func ReadIdeaProjectDefaults(projectRoot string) (IdeaProjectDefaults, bool) {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return IdeaProjectDefaults{}, false
	}
	cleanRoot := filepath.Clean(projectRoot)
	root, err := os.OpenRoot(cleanRoot)
	if err != nil {
		return IdeaProjectDefaults{}, false
	}
	defer root.Close()

	info, err := root.Stat(".idea/misc.xml")
	if err != nil || info.IsDir() {
		return IdeaProjectDefaults{}, false
	}

	ideaDefaultsCacheMu.RLock()
	if cached, ok := ideaDefaultsCache[cleanRoot]; ok && cached.modTime.Equal(info.ModTime()) && cached.size == info.Size() {
		ideaDefaultsCacheMu.RUnlock()
		return cloneIdeaProjectDefaults(cached.defaults), cached.found
	}
	ideaDefaultsCacheMu.RUnlock()

	file, err := root.Open(".idea/misc.xml")
	if err != nil {
		return IdeaProjectDefaults{}, false
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxIdeaConfigBytes))
	if err != nil || len(data) == 0 {
		return IdeaProjectDefaults{}, false
	}
	defaults, found := ParseIdeaMiscXML(data)

	ideaDefaultsCacheMu.Lock()
	ideaDefaultsCache[cleanRoot] = cachedIdeaDefaultsEntry{
		modTime:  info.ModTime(),
		size:     info.Size(),
		defaults: cloneIdeaProjectDefaults(defaults),
		found:    found,
	}
	ideaDefaultsCacheMu.Unlock()
	return defaults, found
}

func cloneIdeaProjectDefaults(d IdeaProjectDefaults) IdeaProjectDefaults {
	d.EnabledMavenProfiles = slices.Clone(d.EnabledMavenProfiles)
	d.DisabledMavenProfiles = slices.Clone(d.DisabledMavenProfiles)
	return d
}

// ParseIdeaMiscXML parses IntelliJ IDEA's .idea/misc.xml payload read-only.
func ParseIdeaMiscXML(data []byte) (IdeaProjectDefaults, bool) {
	var doc ideaMiscProjectXML
	if err := xml.Unmarshal(data, &doc); err != nil {
		return IdeaProjectDefaults{}, false
	}

	var out IdeaProjectDefaults
	found := false
	for _, comp := range doc.Components {
		switch strings.TrimSpace(comp.Name) {
		case "ProjectRootManager":
			if comp.ProjectType != "" && !strings.EqualFold(strings.TrimSpace(comp.ProjectType), "JavaSDK") {
				continue
			}
			if level := strings.TrimSpace(comp.LanguageLevel); level != "" {
				out.LanguageLevel = level
				found = true
			}
			if jdk := strings.TrimSpace(comp.ProjectJDK); jdk != "" {
				out.JDKName = jdk
				found = true
			}
			if major := ParseIdeaLanguageLevel(out.LanguageLevel); major > 0 {
				out.TargetJavaMajor = major
			} else if major := ParseIdeaJDKNameMajor(out.JDKName); major > 0 {
				out.TargetJavaMajor = major
			}

		case "MavenProjectsManager":
			for _, opt := range comp.Options {
				switch strings.TrimSpace(opt.Name) {
				case "enabledProfiles":
					for _, item := range opt.List.Options {
						if id := sanitizeMavenProfileID(item.Value); id != "" && !slices.Contains(out.EnabledMavenProfiles, id) {
							out.EnabledMavenProfiles = append(out.EnabledMavenProfiles, id)
							found = true
						}
					}
				case "disabledProfiles":
					for _, item := range opt.List.Options {
						if id := sanitizeMavenProfileID(item.Value); id != "" && !slices.Contains(out.DisabledMavenProfiles, id) {
							out.DisabledMavenProfiles = append(out.DisabledMavenProfiles, id)
							found = true
						}
					}
				}
			}
		}
	}
	return out, found
}

var (
	reIdeaLangLevel = regexp.MustCompile(`(?i)^JDK_(?:1_)?([0-9]+)(?:_|$)`)
	reIdeaJDKVer    = regexp.MustCompile(`(?:^|[^0-9])(?:(1\.([5-9]))|([0-9]+))`)
	reIdeaArchPref  = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:x|arm|aarch|amd|i)$`)
	reIdeaBitSuffix = regexp.MustCompile(`(?i)^-?bit(?:\b|[^a-z])`)
)

// ParseIdeaLanguageLevel extracts the Java major version from an IDEA languageLevel attribute
// such as "JDK_1_8", "JDK_11", "JDK_17", or "JDK_21_PREVIEW".
func ParseIdeaLanguageLevel(level string) int {
	level = strings.TrimSpace(level)
	if level == "" {
		return 0
	}
	if m := reIdeaLangLevel.FindStringSubmatch(level); len(m) > 1 {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 5 && n <= 99 {
			return n
		}
	}
	return 0
}

// ParseIdeaJDKNameMajor extracts a Java major version from a project-jdk-name string
// such as "corretto-1.8", "temurin-17", "jdk17u", "x64-temurin-17", "1.8", or "21".
func ParseIdeaJDKNameMajor(name string) int {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0
	}
	matches := reIdeaJDKVer.FindAllStringSubmatchIndex(name, -1)
	if len(matches) == 0 {
		return 0
	}
	// Pass 1: explicit 1.x Java notation (e.g. "1.8", "corretto-1.8u392", "arm64-corretto-1.8")
	// takes highest priority, provided it is not immediately followed by another digit (e.g. "1.85").
	for _, idx := range matches {
		if idx[4] >= 0 && idx[5] >= 0 {
			end := idx[3]
			if end < len(name) && name[end] >= '0' && name[end] <= '9' {
				continue
			}
			if n, err := strconv.Atoi(name[idx[4]:idx[5]]); err == nil && n >= 5 && n <= 99 {
				return n
			}
		}
	}
	// Pass 2: numeric Java major version tokens, skipping architecture/bitness tags (x64, arm64, 64-bit)
	// and minor/patch/build components following '.', '_', or '+'.
	fallback := 0
	for _, idx := range matches {
		if idx[6] < 0 || idx[7] < 0 {
			continue
		}
		numStart, numEnd := idx[6], idx[7]
		n, err := strconv.Atoi(name[numStart:numEnd])
		if err != nil || n < 5 || n > 99 {
			continue
		}
		prefix := name[:numStart]
		suffix := name[numEnd:]
		if reIdeaArchPref.MatchString(prefix) || reIdeaBitSuffix.MatchString(suffix) {
			continue
		}
		if numStart > 0 {
			prev := name[numStart-1]
			if prev == '.' || prev == '_' || prev == '+' {
				if fallback == 0 {
					fallback = n
				}
				continue
			}
		}
		return n
	}
	return fallback
}

func sanitizeMavenProfileID(raw string) string {
	id := strings.TrimSpace(raw)
	if id == "" || strings.ContainsAny(id, " \t\r\n\x00,!;") {
		return ""
	}
	return id
}

// ResolveIdeaMavenActiveProfiles computes the default Maven `-P` profile list from `.idea/misc.xml`.
// When pomProfileIDs is non-empty, only profiles declared in the project's POM are emitted so
// global settings.xml mirror profiles are not unintentionally deactivated.
func ResolveIdeaMavenActiveProfiles(projectRoot string, pomProfileIDs []string) string {
	defaults, ok := ReadIdeaProjectDefaults(projectRoot)
	if !ok || (len(defaults.EnabledMavenProfiles) == 0 && len(defaults.DisabledMavenProfiles) == 0) {
		return ""
	}
	var allowed map[string]bool
	if len(pomProfileIDs) > 0 {
		allowed = make(map[string]bool, len(pomProfileIDs))
		for _, id := range pomProfileIDs {
			if id = strings.TrimSpace(id); id != "" {
				allowed[id] = true
			}
		}
	}
	var tokens []string
	seen := make(map[string]bool)
	for _, id := range defaults.EnabledMavenProfiles {
		if allowed != nil && !allowed[id] {
			continue
		}
		if !seen[id] {
			seen[id] = true
			tokens = append(tokens, id)
		}
	}
	for _, id := range defaults.DisabledMavenProfiles {
		if allowed != nil && !allowed[id] {
			continue
		}
		if seen[id] {
			continue
		}
		tok := "!" + id
		if !seen[tok] {
			seen[tok] = true
			tokens = append(tokens, tok)
		}
	}
	return strings.Join(tokens, ",")
}

// ProjectPOMProfileIDs quickly reads profile IDs declared in projectRoot/pom.xml
// and recursively across nested reactor submodule POMs read-only.
func ProjectPOMProfileIDs(projectRoot string) []string {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return nil
	}
	root, err := os.OpenRoot(projectRoot)
	if err != nil {
		return nil
	}
	defer root.Close()

	var ids []string
	seenIDs := make(map[string]bool)
	visitedDirs := make(map[string]bool)

	var visit func(relDir string, depth int)
	visit = func(relDir string, depth int) {
		if depth > 6 {
			return
		}
		cleanDir := filepath.Clean(filepath.FromSlash(relDir))
		if cleanDir != "." && !filepath.IsLocal(cleanDir) {
			return
		}
		dirKey := filepath.ToSlash(cleanDir)
		if visitedDirs[dirKey] {
			return
		}
		visitedDirs[dirKey] = true

		pomRel := "pom.xml"
		if dirKey != "." {
			pomRel = dirKey + "/pom.xml"
		}
		data, readErr := readBoundedRootFile(root, pomRel)
		if readErr != nil {
			return
		}
		pom, parseErr := parseMavenPOM(data)
		if parseErr != nil {
			return
		}
		childModules := slices.Clone(pom.Modules.Module)
		for _, p := range pom.Profiles.Profile {
			if id := strings.TrimSpace(p.ID); id != "" && !seenIDs[id] {
				seenIDs[id] = true
				ids = append(ids, id)
			}
			childModules = append(childModules, p.Modules.Module...)
		}
		for _, mod := range childModules {
			mod = strings.TrimSpace(mod)
			if mod == "" || strings.Contains(mod, "${") || strings.ContainsRune(mod, 0) {
				continue
			}
			joined := filepath.Clean(filepath.Join(cleanDir, filepath.FromSlash(mod)))
			if joined == "." || !filepath.IsLocal(joined) {
				continue
			}
			visit(filepath.ToSlash(joined), depth+1)
		}
	}

	visit(".", 0)
	return ids
}
