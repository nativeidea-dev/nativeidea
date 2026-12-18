package workspace

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"
)

// Build files supply folder metadata only. Read them through the same rooted,
// regular-file boundary as documents, with a bounded input for static parsing.
func readScopeBuildFile(root *os.Root, name string) string {
	const limit = 2 << 20
	file, _, err := openRegular(root, name, os.O_RDONLY)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit {
		return ""
	}
	return string(data)
}

func normalizeScopeRoot(raw string) string {
	value := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	for strings.HasPrefix(value, "./") {
		value = strings.TrimPrefix(value, "./")
	}
	value = strings.Trim(value, "/")
	if value == "." {
		return ""
	}
	return value
}

func xmlSection(text, tag string) string {
	_, body, ok := strings.Cut(text, "<"+tag+">")
	if !ok {
		return ""
	}
	value, _, ok := strings.Cut(body, "</"+tag+">")
	if !ok {
		return ""
	}
	return value
}

func removeXMLSections(text, open, close string) string {
	var out strings.Builder
	for {
		before, rest, ok := strings.Cut(text, open)
		out.WriteString(before)
		if !ok {
			return out.String()
		}
		_, text, _ = strings.Cut(rest, close)
	}
}

// Match the static POM source-directory and build-helper declarations. Other
// property expressions need the build tool's model and supply no extra root.
func mavenScopeRoots(text string) []ScopeRoot {
	text = removeXMLSections(text, "<!--", "-->")
	var roots []ScopeRoot
	add := func(raw, kind string) {
		value := strings.TrimSpace(raw)
		for _, prefix := range []string{"${project.basedir}", "${basedir}"} {
			value = strings.TrimPrefix(value, prefix)
		}
		value = normalizeScopeRoot(value)
		if value != "" && !strings.Contains(value, "${") && !strings.Contains(value, "..") {
			roots = append(roots, ScopeRoot{Path: value, Kind: kind})
		}
	}
	build := xmlSection(text, "build")
	build = removeXMLSections(build, "<plugins>", "</plugins>")
	build = removeXMLSections(build, "<pluginManagement>", "</pluginManagement>")
	add(xmlSection(build, "sourceDirectory"), "source")
	add(xmlSection(build, "testSourceDirectory"), "test")
	for {
		_, rest, found := strings.Cut(text, "build-helper-maven-plugin")
		if !found {
			break
		}
		plugin, remaining, _ := strings.Cut(rest, "</plugin>")
		text = remaining
		for _, execution := range strings.Split(plugin, "<execution>")[1:] {
			kind := "source"
			if strings.Contains(execution, "add-test-source") {
				kind = "test"
			} else if !strings.Contains(execution, "add-source") {
				continue
			}
			for _, source := range strings.Split(execution, "<source>")[1:] {
				value, _, ok := strings.Cut(source, "</source>")
				if ok {
					add(value, kind)
				}
			}
		}
	}
	return roots
}

func eclipseScopeRoots(text string) []ScopeRoot {
	var model struct {
		Entries []struct {
			Kind       string `xml:"kind,attr"`
			Path       string `xml:"path,attr"`
			Attributes []struct {
				Name  string `xml:"name,attr"`
				Value string `xml:"value,attr"`
			} `xml:"attributes>attribute"`
		} `xml:"classpathentry"`
	}
	if xml.Unmarshal([]byte(text), &model) != nil {
		return nil
	}
	var roots []ScopeRoot
	output := ""
	for _, entry := range model.Entries {
		name := strings.TrimSpace(strings.ReplaceAll(entry.Path, `\`, "/"))
		if name == "" {
			continue
		}
		switch entry.Kind {
		case "src":
			if strings.HasPrefix(name, "/") {
				continue
			}
			kind := "source"
			for _, attribute := range entry.Attributes {
				if attribute.Name == "test" && attribute.Value == "true" {
					kind = "test"
				}
			}
			roots = append(roots, ScopeRoot{Path: normalizeScopeRoot(name), Kind: kind})
		case "output":
			output = normalizeScopeRoot(name)
		}
	}
	if output != "" {
		roots = append(roots, ScopeRoot{Path: output, Kind: "excluded"})
	}
	return roots
}

func composerScopeRoots(text string) []ScopeRoot {
	var model map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &model) != nil {
		return nil
	}
	var roots []ScopeRoot
	for _, section := range []string{"autoload", "autoload-dev"} {
		var autoload struct {
			PSR4 map[string]json.RawMessage `json:"psr-4"`
		}
		if json.Unmarshal(model[section], &autoload) != nil {
			continue
		}
		kind := "source"
		if section == "autoload-dev" {
			kind = "test"
		}
		names := make([]string, 0, len(autoload.PSR4))
		for name := range autoload.PSR4 {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			raw := autoload.PSR4[name]
			var value string
			var values []json.RawMessage
			if len(raw) > 0 && raw[0] == '"' {
				values = []json.RawMessage{raw}
			} else {
				_ = json.Unmarshal(raw, &values)
			}
			for _, raw := range values {
				if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
					continue
				}
				value = strings.ReplaceAll(value, `\`, "/")
				parts := strings.Split(value, "/")
				if strings.HasPrefix(value, "/") || strings.Contains(value, ":") || slices.Contains(parts, "..") {
					continue
				}
				parts = slices.DeleteFunc(parts, func(part string) bool { return part == "" || part == "." })
				if len(parts) > 0 && parts[0] == "vendor" {
					continue
				}
				roots = append(roots, ScopeRoot{Path: strings.Join(parts, "/"), Kind: kind})
			}
		}
	}
	return roots
}

type gradleScopeToken struct {
	kind rune
	text string
}

func gradleScopeTokens(text string) []gradleScopeToken {
	chars := []rune(text)
	var tokens []gradleScopeToken
	for at := 0; at < len(chars); {
		c := chars[at]
		switch {
		case c == '/' && at+1 < len(chars) && chars[at+1] == '/':
			for at < len(chars) && chars[at] != '\n' {
				at++
			}
		case c == '/' && at+1 < len(chars) && chars[at+1] == '*':
			at += 2
			for at+1 < len(chars) && !(chars[at] == '*' && chars[at+1] == '/') {
				at++
			}
			at += 2
		case c == '"' || c == '\'':
			var value strings.Builder
			at++
			for at < len(chars) && chars[at] != c {
				if chars[at] == '\\' {
					at++
				}
				if at < len(chars) {
					value.WriteRune(chars[at])
				}
				at++
			}
			at++
			tokens = append(tokens, gradleScopeToken{kind: 's', text: value.String()})
		case unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_':
			start := at
			for at < len(chars) && (unicode.IsLetter(chars[at]) || unicode.IsDigit(chars[at]) || chars[at] == '_') {
				at++
			}
			tokens = append(tokens, gradleScopeToken{kind: 'i', text: string(chars[start:at])})
		default:
			if !unicode.IsSpace(c) {
				tokens = append(tokens, gradleScopeToken{kind: c})
			}
			at++
		}
	}
	return tokens
}

func gradleScopeIdentifier(tokens []gradleScopeToken, at int) string {
	if at < 0 || at >= len(tokens) || tokens[at].kind != 'i' {
		return ""
	}
	return tokens[at].text
}

func gradleScopeBlock(tokens []gradleScopeToken, at int) string {
	if at == 0 {
		return ""
	}
	if tokens[at-1].kind == ')' {
		depth := 0
		for before := at - 1; before >= 0; before-- {
			switch tokens[before].kind {
			case ')':
				depth++
			case '(':
				depth--
				if depth == 0 {
					name := gradleScopeIdentifier(tokens, before-1)
					if slices.Contains([]string{"named", "getByName", "create", "register", "maybeCreate"}, name) && tokens[before+1].kind == 's' {
						return tokens[before+1].text
					}
					return name
				}
			}
		}
		return ""
	}
	name := gradleScopeIdentifier(tokens, at-1)
	if (name == "getting" || name == "creating") && gradleScopeIdentifier(tokens, at-2) == "by" {
		return gradleScopeIdentifier(tokens, at-3)
	}
	return name
}

func gradleScopeRootKind(set, language string) string {
	test := set == "test" || strings.HasSuffix(set, "Test") || strings.HasSuffix(set, "Tests")
	if language == "resources" {
		if test {
			return "testResources"
		}
		return "resources"
	}
	if test {
		return "test"
	}
	return "source"
}

func gradleScopeRoots(text string) []ScopeRoot {
	tokens := gradleScopeTokens(text)
	var stack []string
	var roots []ScopeRoot
	for at, token := range tokens {
		switch token.kind {
		case '{':
			stack = append(stack, gradleScopeBlock(tokens, at))
		case '}':
			stack = stack[:max(0, len(stack)-1)]
		case 'i':
			if !slices.Contains([]string{"srcDir", "srcDirs", "setSrcDirs"}, token.text) {
				continue
			}
			var chain []string
			for before := at; before >= 2 && tokens[before-1].kind == '.'; before -= 2 {
				name := gradleScopeIdentifier(tokens, before-2)
				if name == "" {
					break
				}
				chain = append(chain, name)
			}
			slices.Reverse(chain)
			chain = append(slices.Clone(stack), chain...)
			if !slices.Contains(chain, "sourceSets") {
				continue
			}
			language := len(chain) - 1
			for language >= 0 && !slices.Contains([]string{"java", "kotlin", "groovy", "scala", "resources"}, chain[language]) {
				language--
			}
			if language < 1 || chain[language-1] == "sourceSets" {
				continue
			}
			kind := gradleScopeRootKind(chain[language-1], chain[language])
			for _, argument := range tokens[at+1:] {
				if argument.kind == 's' {
					name := normalizeScopeRoot(argument.text)
					if name != "" && !strings.Contains(name, "$") && !strings.Contains(name, "..") {
						roots = append(roots, ScopeRoot{Path: name, Kind: kind})
					}
				} else if !strings.ContainsRune("()[],=+", argument.kind) &&
					!(argument.kind == 'i' && slices.Contains([]string{"listOf", "setOf", "files", "file"}, argument.text)) {
					break
				}
			}
		}
	}
	return roots
}
