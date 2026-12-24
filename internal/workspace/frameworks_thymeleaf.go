package workspace

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// ThymeleafFragment represents a th:fragment declaration inside a template.
type ThymeleafFragment struct {
	Name      string
	Signature string
	Path      string
	Line      int // 0-based line number
}

// ThymeleafFragmentRef represents a th:replace / th:insert / th:include reference.
type ThymeleafFragmentRef struct {
	Kind           string // "replace", "insert", "include"
	Raw            string
	TargetTemplate string // empty means same template
	TargetFragment string
	Path           string
	Line           int // 0-based line number
}

// ThymeleafVariable represents a ${...} model expression used in a template.
type ThymeleafVariable struct {
	Expression string
	Root       string
	Path       string
	Line       int // 0-based line number
}

// ThymeleafValidationIssue represents a static Thymeleaf validation hint.
type ThymeleafValidationIssue struct {
	Path    string
	Line    int    // 0-based line number
	Code    string // "unresolved-template", "unresolved-fragment", "unbalanced-expression"
	Message string
}

// ThymeleafTemplate represents one indexed Thymeleaf HTML template.
type ThymeleafTemplate struct {
	LogicalName string
	Path        string
	Fragments   []ThymeleafFragment
	References  []ThymeleafFragmentRef
	Variables   []ThymeleafVariable
	Issues      []ThymeleafValidationIssue
}

// ThymeleafFacet summarizes detected Spring/Thymeleaf templates, fragments, variables, and checks.
type ThymeleafFacet struct {
	HasBuildDependency bool
	TemplateRoot       string
	Templates          []ThymeleafTemplate
}

var (
	thymeleafFragmentAttrRe = regexp.MustCompile(`th:fragment\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	thymeleafRefAttrRe      = regexp.MustCompile(`th:(replace|insert|include)\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	thymeleafVarExprRe      = regexp.MustCompile(`\$\{([^}]+)\}`)
	thymeleafMarkerRe       = regexp.MustCompile(`(?i)xmlns:th\s*=|th:[a-zA-Z0-9_-]+\s*=`)
)

func detectThymeleafFacet(scan *frameworkScan, settings ThymeleafFrameworkSettings) *ThymeleafFacet {
	prefix := strings.TrimPrefix(path.Clean(filepath.ToSlash(settings.TemplatePrefix)), "./")
	if prefix == "." {
		prefix = ""
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	suffix := settings.TemplateSuffix
	if suffix == "" {
		suffix = ".html"
	}

	hasDep := false
	for _, buildFile := range []string{"pom.xml", "build.gradle", "build.gradle.kts"} {
		if text, ok := scan.readText(buildFile); ok {
			if strings.Contains(strings.ToLower(text), "thymeleaf") {
				hasDep = true
				break
			}
		}
	}

	var templates []ThymeleafTemplate
	for _, rel := range scan.files {
		if !strings.HasSuffix(strings.ToLower(rel), strings.ToLower(suffix)) {
			continue
		}
		underPrefix := prefix != "" && strings.HasPrefix(rel, prefix)
		if !underPrefix && !hasDep {
			// Still inspect shallow html files for explicit xmlns:th / th:* attributes.
			if strings.Count(rel, "/") > 4 {
				continue
			}
		}
		text, ok := scan.readText(rel)
		if !ok {
			continue
		}
		hasMarker := thymeleafMarkerRe.MatchString(text)
		if !hasMarker && !(underPrefix && hasDep) {
			continue
		}
		logical := rel
		if underPrefix {
			logical = strings.TrimPrefix(rel, prefix)
		}
		logical = strings.TrimSuffix(logical, suffix)
		templates = append(templates, ParseThymeleafTemplate(rel, logical, text))
	}

	if !hasDep && len(templates) == 0 {
		return nil
	}

	facet := &ThymeleafFacet{
		HasBuildDependency: hasDep,
		TemplateRoot:       strings.TrimSuffix(prefix, "/"),
		Templates:          templates,
	}
	if settings.EnableChecks {
		validateThymeleafFacet(facet)
	}
	return facet
}

// ParseThymeleafTemplate parses fragments, fragment references, model variables, and expression balance.
func ParseThymeleafTemplate(relPath, logicalName, content string) ThymeleafTemplate {
	tpl := ThymeleafTemplate{
		LogicalName: logicalName,
		Path:        relPath,
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	seenVars := make(map[string]bool)

	for lineNum, line := range lines {
		for _, m := range thymeleafFragmentAttrRe.FindAllStringSubmatch(line, -1) {
			sig := strings.TrimSpace(m[1])
			if sig == "" {
				sig = strings.TrimSpace(m[2])
			}
			name := sig
			if idx := strings.IndexByte(name, '('); idx >= 0 {
				name = strings.TrimSpace(name[:idx])
			}
			if name != "" {
				tpl.Fragments = append(tpl.Fragments, ThymeleafFragment{
					Name:      name,
					Signature: sig,
					Path:      relPath,
					Line:      lineNum,
				})
			}
		}
		for _, m := range thymeleafRefAttrRe.FindAllStringSubmatch(line, -1) {
			kind := m[1]
			raw := strings.TrimSpace(m[2])
			if raw == "" {
				raw = strings.TrimSpace(m[3])
			}
			targetTpl, targetFrag := parseThymeleafFragmentExpression(raw)
			if targetTpl != "" || targetFrag != "" {
				tpl.References = append(tpl.References, ThymeleafFragmentRef{
					Kind:           kind,
					Raw:            raw,
					TargetTemplate: targetTpl,
					TargetFragment: targetFrag,
					Path:           relPath,
					Line:           lineNum,
				})
			}
		}
		for _, m := range thymeleafVarExprRe.FindAllStringSubmatch(line, -1) {
			expr := strings.TrimSpace(m[1])
			if expr == "" {
				continue
			}
			root := thymeleafExpressionRoot(expr)
			if !seenVars[expr] {
				seenVars[expr] = true
				tpl.Variables = append(tpl.Variables, ThymeleafVariable{
					Expression: expr,
					Root:       root,
					Path:       relPath,
					Line:       lineNum,
				})
			}
		}
		if hasUnclosedThymeleafExpression(line) {
			tpl.Issues = append(tpl.Issues, ThymeleafValidationIssue{
				Path:    relPath,
				Line:    lineNum,
				Code:    "unbalanced-expression",
				Message: "Unclosed Thymeleaf ${...} expression",
			})
		}
	}
	return tpl
}

func parseThymeleafFragmentExpression(raw string) (templateName, fragmentName string) {
	expr := strings.TrimSpace(raw)
	if strings.HasPrefix(expr, "~{") && strings.HasSuffix(expr, "}") {
		expr = strings.TrimSpace(expr[2 : len(expr)-1])
	}
	if left, right, ok := strings.Cut(expr, "::"); ok {
		templateName = strings.Trim(strings.TrimSpace(left), "'\"")
		fragmentName = strings.TrimSpace(right)
		if idx := strings.IndexByte(fragmentName, '('); idx >= 0 {
			fragmentName = strings.TrimSpace(fragmentName[:idx])
		}
		fragmentName = strings.TrimPrefix(fragmentName, "#")
		if templateName == "this" {
			templateName = ""
		}
		return templateName, fragmentName
	}
	return strings.Trim(expr, "'\""), ""
}

func thymeleafExpressionRoot(expr string) string {
	expr = strings.TrimSpace(expr)
	for i, r := range expr {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '#') {
			return expr[:i]
		}
	}
	return expr
}

func hasUnclosedThymeleafExpression(line string) bool {
	idx := 0
	for {
		pos := strings.Index(line[idx:], "${")
		if pos < 0 {
			return false
		}
		start := idx + pos + 2
		closePos := strings.IndexByte(line[start:], '}')
		if closePos < 0 {
			return true
		}
		idx = start + closePos + 1
	}
}

func validateThymeleafFacet(facet *ThymeleafFacet) {
	byLogical := make(map[string]*ThymeleafTemplate, len(facet.Templates))
	for i := range facet.Templates {
		tpl := &facet.Templates[i]
		byLogical[strings.TrimPrefix(tpl.LogicalName, "/")] = tpl
	}
	for i := range facet.Templates {
		tpl := &facet.Templates[i]
		for _, ref := range tpl.References {
			// Skip dynamic expressions in template/fragment names.
			if strings.Contains(ref.Raw, "${") {
				continue
			}
			target := tpl
			if ref.TargetTemplate != "" {
				key := strings.TrimPrefix(ref.TargetTemplate, "/")
				key = strings.TrimSuffix(key, ".html")
				found, ok := byLogical[key]
				if !ok {
					tpl.Issues = append(tpl.Issues, ThymeleafValidationIssue{
						Path:    ref.Path,
						Line:    ref.Line,
						Code:    "unresolved-template",
						Message: fmt.Sprintf("Unresolved Thymeleaf template %q", ref.TargetTemplate),
					})
					continue
				}
				target = found
			}
			if ref.TargetFragment != "" {
				foundFrag := slices.ContainsFunc(target.Fragments, func(f ThymeleafFragment) bool {
					return f.Name == ref.TargetFragment
				})
				if !foundFrag {
					tpl.Issues = append(tpl.Issues, ThymeleafValidationIssue{
						Path:    ref.Path,
						Line:    ref.Line,
						Code:    "unresolved-fragment",
						Message: fmt.Sprintf("Unresolved Thymeleaf fragment %q in %q", ref.TargetFragment, target.LogicalName),
					})
				}
			}
		}
	}
}

// ResolveThymeleafFragment resolves a fragment reference to its target file path and 0-based line number.
func ResolveThymeleafFragment(facet *ThymeleafFacet, ref ThymeleafFragmentRef) (targetPath string, line int, ok bool) {
	if facet == nil {
		return "", 0, false
	}
	var target *ThymeleafTemplate
	if ref.TargetTemplate == "" {
		for i := range facet.Templates {
			if facet.Templates[i].Path == ref.Path {
				target = &facet.Templates[i]
				break
			}
		}
	} else {
		key := strings.TrimSuffix(strings.TrimPrefix(ref.TargetTemplate, "/"), ".html")
		for i := range facet.Templates {
			if strings.TrimPrefix(facet.Templates[i].LogicalName, "/") == key {
				target = &facet.Templates[i]
				break
			}
		}
	}
	if target == nil {
		return "", 0, false
	}
	if ref.TargetFragment != "" {
		for _, frag := range target.Fragments {
			if frag.Name == ref.TargetFragment {
				return frag.Path, frag.Line, true
			}
		}
	}
	return target.Path, 0, true
}
