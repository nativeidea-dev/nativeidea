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
)

const maxIdeaConfigBytes = 512 << 10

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
func ReadIdeaProjectDefaults(projectRoot string) (IdeaProjectDefaults, bool) {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return IdeaProjectDefaults{}, false
	}
	root, err := os.OpenRoot(projectRoot)
	if err != nil {
		return IdeaProjectDefaults{}, false
	}
	defer root.Close()

	file, err := root.Open(".idea/misc.xml")
	if err != nil {
		return IdeaProjectDefaults{}, false
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxIdeaConfigBytes))
	if err != nil || len(data) == 0 {
		return IdeaProjectDefaults{}, false
	}
	return ParseIdeaMiscXML(data)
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
	reIdeaJDKVer    = regexp.MustCompile(`(?:^|[^0-9])(?:1\.([5-9])|([1-9][0-9]?))(?:[._-]|$)`)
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
// such as "corretto-1.8", "temurin-17", "1.8", or "21".
func ParseIdeaJDKNameMajor(name string) int {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0
	}
	if m := reIdeaJDKVer.FindStringSubmatch(name); len(m) > 2 {
		raw := m[1]
		if raw == "" {
			raw = m[2]
		}
		if n, err := strconv.Atoi(raw); err == nil && n >= 5 && n <= 99 {
			return n
		}
	}
	return 0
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

// ProjectPOMProfileIDs quickly reads profile IDs declared in projectRoot/pom.xml read-only.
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
	data, err := readBoundedRootFile(root, "pom.xml")
	if err != nil {
		return nil
	}
	pom, err := parseMavenPOM(data)
	if err != nil {
		return nil
	}
	var ids []string
	for _, p := range pom.Profiles.Profile {
		if id := strings.TrimSpace(p.ID); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	// Also collect profile IDs from immediate reactor submodules if declared.
	for _, mod := range pom.Modules.Module {
		clean := filepath.Clean(strings.TrimSpace(mod))
		if clean == "" || clean == "." || !filepath.IsLocal(clean) {
			continue
		}
		subData, subErr := readBoundedRootFile(root, filepath.ToSlash(filepath.Join(clean, "pom.xml")))
		if subErr != nil {
			continue
		}
		if subPOM, parseErr := parseMavenPOM(subData); parseErr == nil {
			for _, p := range subPOM.Profiles.Profile {
				if id := strings.TrimSpace(p.ID); id != "" && !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
		}
	}
	return ids
}
