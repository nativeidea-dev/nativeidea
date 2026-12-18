// Package livetemplates models and expands IDEA-style Live Templates.
package livetemplates

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

type Variable struct {
	Name          string `json:"name"`
	Expression    string `json:"expression,omitempty"`
	DefaultValue  string `json:"defaultValue,omitempty"`
	SkipIfDefined bool   `json:"skipIfDefined,omitempty"`
}

type Template struct {
	ID          string     `json:"id"`
	Group       string     `json:"group"`
	Abbrev      string     `json:"abbrev"`
	Description string     `json:"description"`
	Body        string     `json:"body"`
	Contexts    []string   `json:"contexts"`
	Variables   []Variable `json:"variables,omitempty"`
	Enabled     bool       `json:"enabled"`
	Scope       string     `json:"scope,omitempty"`
}

type SegmentKind uint8

const (
	TextSegment SegmentKind = iota
	VariableSegment
	EndSegment
	SelectionSegment
)

type Segment struct {
	Kind SegmentKind
	Text string
	Name string
}

type Occurrence struct {
	Start int
	End   int
}

type Field struct {
	Name        string
	Occurrences []Occurrence
	Complete    bool
}

type Expansion struct {
	Text   string
	Fields []Field
	End    int
}

type Customizations struct {
	Templates map[string]Template `json:"templates,omitempty"`
	Deleted   []string            `json:"deleted,omitempty"`
}

type Options struct {
	ExpandWithTab    bool `json:"expandWithTab"`
	ShowInCompletion bool `json:"showInCompletion"`
}

type PersistentSettings struct {
	Custom  Customizations `json:"custom"`
	Options Options        `json:"options"`
}

type Draft struct {
	Settings PersistentSettings
}

type Environment struct {
	Language        string
	FilePath        string
	Project         string
	Text            string
	Offset          int
	Selection       string
	SelectionIndent string
	InComment       bool
	ClassName       string
	MethodName      string
	Now             time.Time
}

var variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func ParseBody(body string) []Segment {
	var segments []Segment
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			segments = append(segments, Segment{Kind: TextSegment, Text: text.String()})
			text.Reset()
		}
	}
	for i := 0; i < len(body); {
		if body[i] != '$' {
			text.WriteByte(body[i])
			i++
			continue
		}
		if i+1 < len(body) && body[i+1] == '$' {
			text.WriteByte('$')
			i += 2
			continue
		}
		close := strings.IndexByte(body[i+1:], '$')
		if close < 0 {
			text.WriteByte('$')
			i++
			continue
		}
		close += i + 1
		name := body[i+1 : close]
		if !variableName.MatchString(name) {
			text.WriteByte('$')
			i++
			continue
		}
		flush()
		switch name {
		case "END":
			segments = append(segments, Segment{Kind: EndSegment})
		case "SELECTION":
			segments = append(segments, Segment{Kind: SelectionSegment})
		default:
			segments = append(segments, Segment{Kind: VariableSegment, Name: name})
		}
		i = close + 1
	}
	flush()
	return segments
}

func BodyVariables(body string) []string {
	var names []string
	for _, segment := range ParseBody(body) {
		if segment.Kind == VariableSegment && !slices.Contains(names, segment.Name) {
			names = append(names, segment.Name)
		}
	}
	return names
}

func UsesSelection(body string) bool {
	return slices.ContainsFunc(ParseBody(body), func(segment Segment) bool { return segment.Kind == SelectionSegment })
}

func DefaultSettings() PersistentSettings {
	return PersistentSettings{Custom: Customizations{Templates: map[string]Template{}}, Options: Options{ExpandWithTab: true, ShowInCompletion: true}}
}

func CloneSettings(settings PersistentSettings) PersistentSettings {
	settings.Custom = CloneCustomizations(settings.Custom)
	return settings
}

func CloneCustomizations(custom Customizations) Customizations {
	cloned := Customizations{Templates: make(map[string]Template, len(custom.Templates)), Deleted: slices.Clone(custom.Deleted)}
	for id, template := range custom.Templates {
		template.Contexts = slices.Clone(template.Contexts)
		template.Variables = slices.Clone(template.Variables)
		cloned.Templates[id] = template
	}
	return cloned
}

func BuiltinTemplates() []Template {
	return slices.Clone(builtinTemplates)
}

func MergeTemplates(custom Customizations) []Template {
	deleted := make(map[string]bool, len(custom.Deleted))
	for _, id := range custom.Deleted {
		deleted[id] = true
	}
	builtins := BuiltinTemplates()
	out := make([]Template, 0, len(builtins)+len(custom.Templates))
	for _, template := range builtins {
		if deleted[template.ID] {
			continue
		}
		if override, ok := custom.Templates[template.ID]; ok {
			template = override
		}
		out = append(out, template)
	}
	for _, template := range custom.Templates {
		if (strings.HasPrefix(template.ID, "user.") || retiredBuiltinTemplateIDs[template.ID]) && !deleted[template.ID] {
			out = append(out, template)
		}
	}
	slices.SortStableFunc(out, func(a, b Template) int {
		if order := strings.Compare(strings.ToLower(a.Group), strings.ToLower(b.Group)); order != 0 {
			return order
		}
		return strings.Compare(strings.ToLower(a.Abbrev), strings.ToLower(b.Abbrev))
	})
	return out
}

func SaveTemplate(custom Customizations, template Template) Customizations {
	custom = CloneCustomizations(custom)
	if custom.Templates == nil {
		custom.Templates = map[string]Template{}
	}
	custom.Templates[template.ID] = template
	custom.Deleted = slices.DeleteFunc(custom.Deleted, func(id string) bool { return id == template.ID })
	return custom
}

func RemoveTemplate(custom Customizations, id string) Customizations {
	custom = CloneCustomizations(custom)
	delete(custom.Templates, id)
	if isBuiltin(id) && !slices.Contains(custom.Deleted, id) {
		custom.Deleted = append(custom.Deleted, id)
	}
	return custom
}

func ResetTemplate(custom Customizations, id string) Customizations {
	custom = CloneCustomizations(custom)
	delete(custom.Templates, id)
	custom.Deleted = slices.DeleteFunc(custom.Deleted, func(candidate string) bool { return candidate == id })
	return custom
}

func IsModifiedBuiltin(custom Customizations, id string) bool {
	return isBuiltin(id) && custom.Templates[id].ID != ""
}

func isBuiltin(id string) bool {
	return slices.ContainsFunc(BuiltinTemplates(), func(template Template) bool { return template.ID == id })
}

func Applicable(templates []Template, language string, inCommentOrString bool, contexts ...string) []Template {
	return slices.DeleteFunc(slices.Clone(templates), func(template Template) bool {
		if !template.Enabled || inCommentOrString && template.Scope != "any" {
			return true
		}
		if slices.Contains(template.Contexts, "any") || slices.Contains(template.Contexts, language) {
			return false
		}
		return !slices.ContainsFunc(contexts, func(context string) bool { return slices.Contains(template.Contexts, context) })
	})
}

func Expand(template Template, env Environment) Expansion {
	body := template.Body
	if env.SelectionIndent != "" {
		body = indentTemplateBody(body, env.SelectionIndent)
	}
	segments := ParseBody(body)
	variables := make(map[string]Variable, len(template.Variables))
	for _, variable := range template.Variables {
		variables[variable.Name] = variable
	}
	order := make([]string, 0, len(template.Variables)+4)
	for _, variable := range template.Variables {
		if slices.ContainsFunc(segments, func(segment Segment) bool { return segment.Kind == VariableSegment && segment.Name == variable.Name }) {
			order = append(order, variable.Name)
		}
	}
	for _, segment := range segments {
		if segment.Kind == VariableSegment && !slices.Contains(order, segment.Name) {
			order = append(order, segment.Name)
		}
	}
	values := map[string]string{"COMMENT_START": commentStart(env.Language), "DATE": env.Now.Format("2006-01-02")}
	fields := make([]Field, 0, len(order))
	predefined := map[string]bool{"COMMENT_START": true, "DATE": true}
	for _, name := range order {
		if predefined[name] {
			continue
		}
		variable := variables[name]
		value := ""
		if variable.Expression != "" {
			value = evaluate(variable.Expression, values, env)
		}
		if value == "" && variable.DefaultValue != "" {
			value = evaluate(variable.DefaultValue, values, env)
			if value == "" {
				value = unquote(variable.DefaultValue)
			}
		}
		values[name] = value
		if variable.SkipIfDefined && value != "" {
			continue
		}
		fields = append(fields, Field{Name: name, Complete: expressionOpensCompletion(variable.Expression)})
	}
	fieldByName := make(map[string]int, len(fields))
	for i, field := range fields {
		fieldByName[field.Name] = i
	}
	result := Expansion{Fields: fields}
	endSet := false
	for _, segment := range segments {
		switch segment.Kind {
		case TextSegment:
			result.Text += segment.Text
		case EndSegment:
			if !endSet {
				result.End, endSet = len(result.Text), true
			}
		case SelectionSegment:
			selection := indentSelection(env.Selection, env.SelectionIndent, indentationAtLine(result.Text))
			result.Text += selection
		case VariableSegment:
			start := len(result.Text)
			result.Text += values[segment.Name]
			if fieldIndex, ok := fieldByName[segment.Name]; ok {
				result.Fields[fieldIndex].Occurrences = append(result.Fields[fieldIndex].Occurrences, Occurrence{Start: start, End: len(result.Text)})
			}
		}
	}
	if !endSet {
		result.End = len(result.Text)
	}
	return result
}

func indentTemplateBody(body, indent string) string {
	if body == "" || indent == "" {
		return body
	}
	return strings.ReplaceAll(body, "\n", "\n"+indent)
}

func expressionOpensCompletion(source string) bool {
	for _, function := range []string{"complete", "completeSmart", "dbObjectName", "dbColumns"} {
		if strings.Contains(source, function+"(") {
			return true
		}
	}
	return false
}

func indentationAtLine(text string) string {
	line := text[strings.LastIndexByte(text, '\n')+1:]
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))]
}

func indentSelection(text, selectionIndent, templateIndent string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
	if len(lines) > 1 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	commonIndent := ""
	hasCommonIndent := false
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if !hasCommonIndent {
			commonIndent = indent
			hasCommonIndent = true
		} else {
			commonIndent = commonPrefix(commonIndent, indent)
		}
	}
	stripIndent := selectionIndent
	if stripIndent == "" || hasUnstrippableLine(lines[1:], stripIndent) {
		if stripIndent == "" {
			stripIndent = commonIndent
		} else {
			stripIndent = commonPrefix(stripIndent, commonIndent)
		}
	}
	lines[0] = strings.TrimLeft(lines[0], " \t")
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			lines[i] = ""
		} else if stripIndent != "" && strings.HasPrefix(lines[i], stripIndent) {
			lines[i] = lines[i][len(stripIndent):]
		} else {
			lines[i] = strings.TrimLeft(lines[i], " \t")
		}
		lines[i] = templateIndent + lines[i]
	}
	return strings.Join(lines, "\n")
}

func commonPrefix(left, right string) string {
	limit := min(len(left), len(right))
	length := 0
	for length < limit && left[length] == right[length] {
		length++
	}
	return left[:length]
}

func hasUnstrippableLine(lines []string, prefix string) bool {
	for _, line := range lines {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func ApplicableFor(template Template, language string) bool {
	return template.Enabled && (slices.Contains(template.Contexts, "any") || slices.Contains(template.Contexts, language))
}

func commentStart(language string) string {
	switch language {
	case "python", "shell", "shellscript", "ruby", "yaml", "toml", "makefile", "dockerfile":
		return "#"
	case "html", "xml":
		return "<!--"
	case "sql":
		return "--"
	default:
		return "//"
	}
}

func commentEnd(language string) string {
	switch language {
	case "html", "xml":
		return " -->"
	default:
		return ""
	}
}

func words(value string) []string {
	runes := []rune(value)
	var parts []string
	start := 0
	for i := range runes {
		current := runes[i]
		separator := !unicode.IsLetter(current) && !unicode.IsDigit(current)
		boundary := i > start && unicode.IsUpper(current) && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]))
		acronymBoundary := i > start+1 && unicode.IsUpper(current) && unicode.IsUpper(runes[i-1]) && i+1 < len(runes) && unicode.IsLower(runes[i+1])
		if separator || boundary || acronymBoundary {
			if start < i {
				parts = append(parts, string(runes[start:i]))
			}
			if separator {
				start = i + 1
			} else {
				start = i
			}
		}
	}
	if start < len(runes) {
		parts = append(parts, string(runes[start:]))
	}
	return parts
}

func transformCase(name, value string) string {
	parts := words(value)
	for i := range parts {
		parts[i] = strings.ToLower(parts[i])
	}
	switch name {
	case "capitalize":
		if value == "" {
			return value
		}
		runes := []rune(value)
		runes[0] = unicode.ToUpper(runes[0])
		return string(runes)
	case "decapitalize":
		if value == "" {
			return value
		}
		runes := []rune(value)
		runes[0] = unicode.ToLower(runes[0])
		return string(runes)
	case "camelCase":
		for i := 1; i < len(parts); i++ {
			parts[i] = upperFirst(parts[i])
		}
		return strings.Join(parts, "")
	case "pascalCase":
		for i := range parts {
			parts[i] = upperFirst(parts[i])
		}
		return strings.Join(parts, "")
	case "snakeCase", "lowercaseAndDash":
		return strings.Join(parts, map[string]string{"snakeCase": "_", "lowercaseAndDash": "-"}[name])
	case "upperCase":
		return strings.ToUpper(value)
	case "lowerCase":
		return strings.ToLower(value)
	default:
		return value
	}
}

func upperFirst(value string) string {
	if value == "" {
		return ""
	}
	runes := []rune(value)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func unquote(value string) string {
	if len(value) >= 2 && (value[0] == '"' && value[len(value)-1] == '"' || value[0] == '\'' && value[len(value)-1] == '\'') {
		return value[1 : len(value)-1]
	}
	return value
}

type expression struct {
	kind string
	text string
	args []expression
}

type expressionParser struct {
	source string
	index  int
}

func parseExpression(source string) (expression, bool) {
	parser := expressionParser{source: strings.TrimSpace(source)}
	result, ok := parser.parse()
	parser.space()
	return result, ok && parser.index == len(parser.source)
}

func (p *expressionParser) space() {
	for p.index < len(p.source) && (p.source[p.index] == ' ' || p.source[p.index] == '\t' || p.source[p.index] == '\n') {
		p.index++
	}
}

func (p *expressionParser) parse() (expression, bool) {
	p.space()
	if p.index >= len(p.source) {
		return expression{}, false
	}
	if quote := p.source[p.index]; quote == '"' || quote == '\'' {
		p.index++
		var value strings.Builder
		for p.index < len(p.source) {
			ch := p.source[p.index]
			p.index++
			if ch == quote {
				return expression{kind: "string", text: value.String()}, true
			}
			if ch == '\\' && p.index < len(p.source) {
				ch = p.source[p.index]
				p.index++
			}
			value.WriteByte(ch)
		}
		return expression{}, false
	}
	start := p.index
	for p.index < len(p.source) && (p.source[p.index] == '_' || p.source[p.index] >= 'a' && p.source[p.index] <= 'z' || p.source[p.index] >= 'A' && p.source[p.index] <= 'Z' || p.source[p.index] >= '0' && p.source[p.index] <= '9') {
		p.index++
	}
	if start == p.index || p.source[start] >= '0' && p.source[start] <= '9' {
		return expression{}, false
	}
	name := p.source[start:p.index]
	p.space()
	if p.index >= len(p.source) || p.source[p.index] != '(' {
		return expression{kind: "reference", text: name}, true
	}
	p.index++
	p.space()
	call := expression{kind: "call", text: name}
	if p.index < len(p.source) && p.source[p.index] == ')' {
		p.index++
		return call, true
	}
	for {
		argument, ok := p.parse()
		if !ok {
			return expression{}, false
		}
		call.args = append(call.args, argument)
		p.space()
		if p.index >= len(p.source) {
			return expression{}, false
		}
		if p.source[p.index] == ')' {
			p.index++
			return call, true
		}
		if p.source[p.index] != ',' {
			return expression{}, false
		}
		p.index++
	}
}

func evaluate(source string, values map[string]string, env Environment) string {
	parsed, ok := parseExpression(source)
	if !ok {
		return ""
	}
	var eval func(expression) string
	eval = func(current expression) string {
		switch current.kind {
		case "string":
			return current.text
		case "reference":
			return values[current.text]
		case "call":
			args := make([]string, len(current.args))
			for i, argument := range current.args {
				args[i] = eval(argument)
			}
			return callFunction(current.text, args, env)
		default:
			return ""
		}
	}
	return eval(parsed)
}

func callFunction(name string, args []string, env Environment) string {
	first, second := "", ""
	if len(args) > 0 {
		first = args[0]
	}
	if len(args) > 1 {
		second = args[1]
	}
	switch name {
	case "capitalize", "decapitalize", "camelCase", "pascalCase", "snakeCase", "lowercaseAndDash", "upperCase", "lowerCase":
		return transformCase(name, first)
	case "concat":
		return strings.Join(args, "")
	case "substringBefore":
		if second != "" {
			if index := strings.Index(first, second); index >= 0 {
				return first[:index]
			}
		}
		return first
	case "date":
		now := env.Now
		if now.IsZero() {
			now = time.Now()
		}
		return formatSimpleDate(now, first)
	case "time":
		now := env.Now
		if now.IsZero() {
			now = time.Now()
		}
		format := first
		if format == "" {
			format = "HH:mm"
		}
		return formatSimpleDate(now, format)
	case "fileName":
		return filepath.Base(env.FilePath)
	case "fileNameWithoutExtension":
		return strings.TrimSuffix(filepath.Base(env.FilePath), filepath.Ext(env.FilePath))
	case "projectName":
		return env.Project
	case "filePath":
		return env.FilePath
	case "commentStart":
		if env.InComment {
			return ""
		}
		if strings.HasPrefix(commentStart(env.Language), "<!--") {
			return "<!-- "
		}
		return commentStart(env.Language) + " "
	case "lineCommentStart":
		return commentStart(env.Language)
	case "commentEnd":
		if env.InComment {
			return ""
		}
		return commentEnd(env.Language)
	case "className":
		return env.ClassName
	case "methodName", "functionName":
		return env.MethodName
	case "user", "clipboard", "suggestVariableName", "expressionText":
		return ""
	case "complete", "completeSmart", "dbObjectName", "dbColumns", "showParameterInfo":
		return ""
	default:
		return ""
	}
}

func formatSimpleDate(now time.Time, format string) string {
	if format == "" {
		format = "yyyy-MM-dd"
	}
	var result strings.Builder
	for i := 0; i < len(format); {
		if format[i] == '\'' {
			i++
			for i < len(format) {
				if format[i] == '\'' {
					if i+1 < len(format) && format[i+1] == '\'' {
						result.WriteByte('\'')
						i += 2
						continue
					}
					i++
					break
				}
				result.WriteByte(format[i])
				i++
			}
			continue
		}
		start := i
		for i < len(format) && format[i] == format[start] {
			i++
		}
		token := format[start:i]
		result.WriteString(simpleDateToken(now, token))
	}
	return result.String()
}

func simpleDateToken(now time.Time, token string) string {
	width := len(token)
	switch token[0] {
	case 'y':
		if width == 2 {
			return fmt.Sprintf("%02d", now.Year()%100)
		}
		return fmt.Sprintf("%0*d", max(4, width), now.Year())
	case 'M':
		if width >= 4 {
			return now.Month().String()
		}
		if width == 3 {
			return now.Format("Jan")
		}
		if width == 2 {
			return fmt.Sprintf("%02d", int(now.Month()))
		}
		return fmt.Sprintf("%d", int(now.Month()))
	case 'd':
		if width >= 2 {
			return fmt.Sprintf("%02d", now.Day())
		}
		return fmt.Sprintf("%d", now.Day())
	case 'H':
		if width >= 2 {
			return now.Format("15")
		}
		return fmt.Sprintf("%d", now.Hour())
	case 'm':
		if width >= 2 {
			return now.Format("04")
		}
		return fmt.Sprintf("%d", now.Minute())
	case 's':
		if width >= 2 {
			return now.Format("05")
		}
		return fmt.Sprintf("%d", now.Second())
	case 'E':
		if width >= 4 {
			return now.Weekday().String()
		}
		return now.Format("Mon")
	default:
		return token
	}
}

func TemplateDescription(template Template) string {
	if template.Description != "" {
		return template.Description
	}
	return fmt.Sprintf("%s (%s)", template.Abbrev, template.Group)
}
