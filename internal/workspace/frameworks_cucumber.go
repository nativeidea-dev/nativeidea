package workspace

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// CucumberStep represents one Gherkin step line inside a scenario.
type CucumberStep struct {
	Keyword string // "Given", "When", "Then", "And", "But", "*"
	Text    string
	Line    int // 0-based line number
}

// CucumberScenario represents a Scenario or Scenario Outline inside a .feature file.
type CucumberScenario struct {
	Kind  string // "Scenario", "Scenario Outline", "Background"
	Name  string
	Tags  []string
	Line  int // 0-based line number
	Steps []CucumberStep
}

// CucumberFeature represents a parsed Gherkin .feature file.
type CucumberFeature struct {
	Path      string
	Name      string
	Tags      []string
	Line      int // 0-based line number
	Scenarios []CucumberScenario
}

// CucumberStepDef represents a single step-definition matcher found in a glue file.
type CucumberStepDef struct {
	Keyword string // "Given", "When", "Then", "And", "But", "Step"
	Pattern string
	Line    int // 0-based line number
}

// CucumberGlueFile represents a detected Cucumber step-definition file.
type CucumberGlueFile struct {
	Path         string
	Language     string // "ruby", "typescript", "javascript", "java", "go"
	StepPatterns []CucumberStepDef
}

// CucumberFacet summarizes detected Cucumber features, scenarios, and glue files.
type CucumberFacet struct {
	Features  []CucumberFeature
	GlueFiles []CucumberGlueFile
}

var (
	cucumberRubyStepRe = regexp.MustCompile(`^\s*(Given|When|Then|And|But)\s*\(?\s*(/[^/]+/|'[^']+'|"[^"]+")`)
	cucumberJSStepRe   = regexp.MustCompile(`^\s*(Given|When|Then|And|But)\s*\(\s*(/[^/]+/|'[^']+'|"[^"]+"|` + "`[^`]+`" + `)`)
	cucumberJavaStepRe = regexp.MustCompile(`^\s*@(Given|When|Then|And|But)\s*\(\s*"([^"]+)"`)
	cucumberGoStepRe   = regexp.MustCompile(`\.Step\(\s*(?:` + "`([^`]+)`" + `|"([^"]+)")`)
)

func detectCucumberFacet(scan *frameworkScan, settings CucumberFrameworkSettings) *CucumberFacet {
	featureDirs := splitListSetting(settings.FeatureDirs)
	glueDirs := splitListSetting(settings.GluePaths)

	var facet CucumberFacet
	for _, rel := range scan.files {
		lower := strings.ToLower(rel)
		if strings.HasSuffix(lower, ".feature") {
			// Include features inside configured featureDirs, or anywhere if none match/default.
			if len(featureDirs) > 0 && !matchesAnyDir(rel, featureDirs) {
				// Still include if featureDirs is just the default "features" and the project places them elsewhere (e.g. src/test/resources).
				if !(len(featureDirs) == 1 && featureDirs[0] == "features") {
					continue
				}
			}
			if text, ok := scan.readText(rel); ok {
				feature := ParseGherkinFeature(rel, text)
				facet.Features = append(facet.Features, feature)
			}
			continue
		}
		if lang, ok := detectCucumberGlueLanguage(rel, glueDirs, settings.AutoDetectGlue); ok {
			if text, ok := scan.readText(rel); ok {
				defs := parseCucumberGlueSteps(lang, text)
				if len(defs) > 0 || matchesAnyDir(rel, glueDirs) || isExplicitStepDefFilename(rel) {
					facet.GlueFiles = append(facet.GlueFiles, CucumberGlueFile{
						Path:         rel,
						Language:     lang,
						StepPatterns: defs,
					})
				}
			}
		}
	}

	if len(facet.Features) == 0 && len(facet.GlueFiles) == 0 {
		return nil
	}
	return &facet
}

func matchesAnyDir(rel string, dirs []string) bool {
	for _, dir := range dirs {
		if isPathUnderDir(rel, dir) {
			return true
		}
	}
	return false
}

func isExplicitStepDefFilename(rel string) bool {
	base := strings.ToLower(path.Base(rel))
	return strings.HasSuffix(base, "_steps.rb") ||
		strings.HasSuffix(base, "_step_definitions.rb") ||
		strings.HasSuffix(base, ".steps.ts") ||
		strings.HasSuffix(base, ".steps.js") ||
		strings.HasSuffix(base, "_steps.ts") ||
		strings.HasSuffix(base, "_steps.js") ||
		strings.HasSuffix(base, "steps.java") ||
		strings.HasSuffix(base, "stepdefinitions.java") ||
		strings.HasSuffix(base, "_steps.go")
}

func detectCucumberGlueLanguage(rel string, glueDirs []string, autoDetect bool) (string, bool) {
	inGlueDir := len(glueDirs) > 0 && matchesAnyDir(rel, glueDirs)
	if !inGlueDir && !autoDetect {
		return "", false
	}
	lower := strings.ToLower(rel)
	inStepsFolder := strings.Contains(lower, "step_definitions/") || strings.Contains(lower, "/steps/")
	if !inGlueDir && !isExplicitStepDefFilename(rel) && !inStepsFolder {
		return "", false
	}
	switch strings.ToLower(path.Ext(lower)) {
	case ".rb":
		return "ruby", true
	case ".ts", ".mts", ".cts":
		return "typescript", true
	case ".js", ".mjs", ".cjs":
		return "javascript", true
	case ".java":
		return "java", true
	case ".go":
		return "go", true
	}
	return "", false
}

// ParseGherkinFeature parses a Gherkin .feature file into a CucumberFeature with 0-based line numbers.
func ParseGherkinFeature(relPath, content string) CucumberFeature {
	feature := CucumberFeature{Path: relPath, Name: strings.TrimSuffix(path.Base(relPath), path.Ext(relPath))}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")

	var pendingTags []string
	var currentScenario *CucumberScenario
	flushScenario := func() {
		if currentScenario != nil {
			feature.Scenarios = append(feature.Scenarios, *currentScenario)
			currentScenario = nil
		}
	}

	for lineNum, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "@") {
			for tag := range strings.FieldsSeq(trimmed) {
				if strings.HasPrefix(tag, "@") {
					pendingTags = append(pendingTags, tag)
				}
			}
			continue
		}
		if rest, ok := cutGherkinHeader(trimmed, "Feature:"); ok {
			feature.Name = rest
			feature.Line = lineNum
			feature.Tags = pendingTags
			pendingTags = nil
			continue
		}
		if rest, ok := cutGherkinHeader(trimmed, "Scenario Outline:", "Scenario Template:"); ok {
			flushScenario()
			currentScenario = &CucumberScenario{
				Kind: "Scenario Outline",
				Name: rest,
				Tags: pendingTags,
				Line: lineNum,
			}
			pendingTags = nil
			continue
		}
		if rest, ok := cutGherkinHeader(trimmed, "Scenario:", "Example:"); ok {
			flushScenario()
			currentScenario = &CucumberScenario{
				Kind: "Scenario",
				Name: rest,
				Tags: pendingTags,
				Line: lineNum,
			}
			pendingTags = nil
			continue
		}
		if rest, ok := cutGherkinHeader(trimmed, "Background:"); ok {
			flushScenario()
			currentScenario = &CucumberScenario{
				Kind: "Background",
				Name: rest,
				Tags: pendingTags,
				Line: lineNum,
			}
			pendingTags = nil
			continue
		}
		if _, ok := cutGherkinHeader(trimmed, "Examples:", "Scenarios:", "Rule:"); ok {
			pendingTags = nil
			continue
		}
		if currentScenario != nil {
			if kw, text, ok := cutGherkinStep(trimmed); ok {
				currentScenario.Steps = append(currentScenario.Steps, CucumberStep{
					Keyword: kw,
					Text:    text,
					Line:    lineNum,
				})
			}
		}
	}
	flushScenario()
	return feature
}

func cutGherkinHeader(line string, prefixes ...string) (string, bool) {
	lower := strings.ToLower(line)
	for _, prefix := range prefixes {
		if strings.HasPrefix(lower, strings.ToLower(prefix)) {
			return strings.TrimSpace(line[len(prefix):]), true
		}
	}
	return "", false
}

func cutGherkinStep(line string) (keyword, text string, ok bool) {
	for _, kw := range []string{"Given", "When", "Then", "And", "But", "*"} {
		if kw == "*" {
			if strings.HasPrefix(line, "* ") {
				return "*", strings.TrimSpace(line[2:]), true
			}
			continue
		}
		if len(line) > len(kw) && strings.EqualFold(line[:len(kw)], kw) && (line[len(kw)] == ' ' || line[len(kw)] == '\t') {
			return kw, strings.TrimSpace(line[len(kw):]), true
		}
	}
	return "", "", false
}

func parseCucumberGlueSteps(lang, content string) []CucumberStepDef {
	var defs []CucumberStepDef
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	for lineNum, line := range lines {
		switch lang {
		case "ruby":
			if m := cucumberRubyStepRe.FindStringSubmatch(line); len(m) == 3 {
				defs = append(defs, CucumberStepDef{Keyword: m[1], Pattern: trimQuotes(m[2]), Line: lineNum})
			}
		case "typescript", "javascript":
			if m := cucumberJSStepRe.FindStringSubmatch(line); len(m) == 3 {
				defs = append(defs, CucumberStepDef{Keyword: m[1], Pattern: trimQuotes(m[2]), Line: lineNum})
			}
		case "java":
			if m := cucumberJavaStepRe.FindStringSubmatch(line); len(m) == 3 {
				defs = append(defs, CucumberStepDef{Keyword: m[1], Pattern: m[2], Line: lineNum})
			}
		case "go":
			if m := cucumberGoStepRe.FindStringSubmatch(line); len(m) == 3 {
				pattern := m[1]
				if pattern == "" {
					pattern = m[2]
				}
				defs = append(defs, CucumberStepDef{Keyword: "Step", Pattern: pattern, Line: lineNum})
			}
		}
	}
	return defs
}

func trimQuotes(s string) string {
	if len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') || (first == '\'' && last == '\'') || (first == '`' && last == '`') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// BuildCucumberCommand resolves the executable and argv for running a Cucumber feature or scenario.
// scenarioLine is 0-based; pass < 0 to run the entire feature file (or all features when featurePath == "").
func BuildCucumberCommand(settings CucumberFrameworkSettings, featurePath string, scenarioLine int) (executable string, args []string, err error) {
	settings = NormalizeCucumberFrameworkSettings(settings)
	tokens := splitCommandTokens(settings.RunnerCommand)
	if len(tokens) == 0 {
		return "", nil, fs.ErrInvalid
	}
	executable = tokens[0]
	args = append(args, tokens[1:]...)

	if settings.TagsFilter != "" {
		args = append(args, "--tags", settings.TagsFilter)
	}
	for _, glue := range splitListSetting(settings.GluePaths) {
		if !slices.Contains(args, glue) {
			args = append(args, "--require", glue)
		}
	}
	if featurePath = strings.TrimSpace(featurePath); featurePath != "" {
		target := filepath.ToSlash(featurePath)
		if scenarioLine >= 0 {
			target = fmt.Sprintf("%s:%d", target, scenarioLine+1) // Cucumber CLI lines are 1-based.
		}
		args = append(args, target)
	}
	return executable, args, nil
}

// RunCucumber executes a Cucumber feature or scenario with the configured runner.
// Project trust is enforced before launching any process.
func (f *Folder) RunCucumber(ctx context.Context, settings CucumberFrameworkSettings, featurePath string, scenarioLine int, encoding string, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	executable, args, err := BuildCucumberCommand(settings, featurePath, scenarioLine)
	if err != nil {
		return err
	}
	return f.RunExecutableWithEncoding(ctx, executable, args, ".", nil, encoding, emit)
}
