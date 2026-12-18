package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
	"github.com/vektah/gqlparser/v2/parser"
	"github.com/vektah/gqlparser/v2/validator"
	"go.yaml.in/yaml/v3"
)

const (
	GraphQLConfigName     = "graphql.config.yml"
	GraphQLConfigTemplate = "schema: schema.graphql\ndocuments: '**/*.graphql'\n"
)

func IsGraphQLFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".graphql", ".graphqls", ".gql":
		return true
	}
	return false
}

func IsGraphQLConfig(name string) bool {
	switch filepath.Base(name) {
	case GraphQLConfigName, "graphql.config.yaml", "graphql.config.json", "graphql.config.js",
		"graphql.config.ts", ".graphqlrc", ".graphqlrc.yml", ".graphqlrc.yaml", ".graphqlrc.json":
		return true
	}
	return false
}

type GraphQLEndpoint struct {
	Name, URL string
	Headers   []HTTPHeader
	Line      int // Zero-based line of the endpoint in the config.
}

type GraphQLStats struct{ Types, Inputs, Enums, Directives int }

type GraphQLProblem struct {
	Path, Message string
	At            Position
}

type GraphQLSchema struct {
	Config, Dir string
	Files       []string
	Pointers    []string
	Documents   []string
	Remote      []string
	Endpoints   []GraphQLEndpoint
	Variables   []string
	Stats       GraphQLStats
	Problems    []GraphQLProblem
	Dynamic     bool
	compiled    *ast.Schema
	fragments   map[string]*ast.Source
}

func GraphQLSchemaFor(schemas []GraphQLSchema, file string) *GraphQLSchema {
	var candidate *GraphQLSchema
	for i := range schemas {
		s := &schemas[i]
		if file != "" && (s.Config == file || slices.Contains(s.Files, file)) {
			return s
		}
		rel, err := filepath.Rel(s.Dir, file)
		if s.Config != "" && file != "" && err == nil && filepath.IsLocal(rel) &&
			(candidate == nil || len(candidate.Dir) < len(s.Dir)) {
			candidate = s
		}
	}
	return candidate
}

func graphQLValue(node *yaml.Node, name string) *yaml.Node {
	if node != nil && node.Kind == yaml.MappingNode {
		for i := 0; i < len(node.Content); i += 2 {
			if node.Content[i].Value == name {
				return node.Content[i+1]
			}
		}
	}
	return nil
}

func graphQLPointers(node *yaml.Node) []string {
	var paths []string
	if node == nil {
		return paths
	}
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Tag == "!!str" && node.Value != "" {
			paths = append(paths, node.Value)
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			paths = append(paths, graphQLPointers(item)...)
		}
	case yaml.MappingNode:
		for i := 0; i < len(node.Content); i += 2 {
			paths = append(paths, node.Content[i].Value)
		}
	}
	return paths
}

var graphQLVariable = regexp.MustCompile(`\$\{([A-Za-z_]\w*)(?::([^}]*))?\}`)

func ParseGraphQLConfig(path, text string) GraphQLSchema {
	schema := GraphQLSchema{Config: path, Dir: filepath.Dir(path)}
	var names []string
	for _, match := range graphQLVariable.FindAllStringSubmatch(text, -1) {
		if !slices.Contains(names, match[1]) {
			names = append(names, match[1])
		}
	}
	schema.Variables = names
	if ext := filepath.Ext(path); ext == ".js" || ext == ".ts" {
		schema.Dynamic = true
		return schema
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		schema.Problems = append(schema.Problems, GraphQLProblem{Path: path, Message: err.Error()})
		return schema
	}
	if len(doc.Content) == 0 {
		return schema
	}
	root := doc.Content[0]
	schema.Documents = graphQLPointers(graphQLValue(root, "documents"))
	pointers := append(graphQLPointers(graphQLValue(root, "schema")), graphQLPointers(graphQLValue(root, "schemaPath"))...)
	for _, pointer := range pointers {
		if lower := strings.ToLower(pointer); strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			schema.Remote = append(schema.Remote, pointer)
		} else {
			schema.Pointers = append(schema.Pointers, pointer)
		}
	}
	extensions := graphQLValue(root, "extensions")
	endpoints := graphQLValue(extensions, "endpoints")
	if endpoints == nil || endpoints.Kind != yaml.MappingNode {
		return schema
	}
	for i := 0; i < len(endpoints.Content); i += 2 {
		key, value := endpoints.Content[i], endpoints.Content[i+1]
		endpoint := GraphQLEndpoint{Name: key.Value, Line: max(0, key.Line-1)}
		switch value.Kind {
		case yaml.ScalarNode:
			endpoint.URL = value.Value
		case yaml.MappingNode:
			if target := graphQLValue(value, "url"); target != nil {
				endpoint.URL = target.Value
			}
			if headers := graphQLValue(value, "headers"); headers != nil && headers.Kind == yaml.MappingNode {
				for j := 0; j < len(headers.Content); j += 2 {
					name, header := headers.Content[j], headers.Content[j+1]
					if header.Kind == yaml.ScalarNode && header.Tag != "!!null" {
						endpoint.Headers = append(endpoint.Headers, HTTPHeader{Name: name.Value, Value: header.Value})
					}
				}
			}
		}
		if endpoint.URL != "" {
			schema.Endpoints = append(schema.Endpoints, endpoint)
		}
	}
	return schema
}

func (f *Folder) DiscoverGraphQL(ctx context.Context, drafts map[string]string) ([]GraphQLSchema, error) {
	index, err := f.FileIndex(ctx)
	if err != nil {
		return nil, err
	}
	read := func(path string) (string, error) {
		if text, open := drafts[path]; open {
			return text, nil
		}
		doc, err := f.OpenDocument(path)
		if err != nil {
			return "", err
		}
		return doc.Text, nil
	}
	var schemas []GraphQLSchema
	var files []string
	for _, entry := range index {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if entry.Directory {
			continue
		}
		switch {
		case IsGraphQLConfig(entry.Path):
			if text, err := read(entry.Path); err == nil {
				schemas = append(schemas, ParseGraphQLConfig(entry.Path, text))
			} else {
				schemas = append(schemas, GraphQLSchema{Config: entry.Path, Dir: filepath.Dir(entry.Path),
					Problems: []GraphQLProblem{{Path: entry.Path, Message: err.Error()}}})
			}
		case IsGraphQLFile(entry.Path):
			files = append(files, entry.Path)
		}
	}
	if len(schemas) == 0 {
		schemas = []GraphQLSchema{{Dir: ".", Files: files}}
	}
	for i := range schemas {
		schema := &schemas[i]
		if schema.Config != "" {
			for _, file := range files {
				if matchesGraphQLPointer(schema.Dir, file, schema.Pointers) {
					schema.Files = append(schema.Files, file)
				}
			}
		}
		if err := schema.analyze(ctx, read); err != nil {
			return nil, err
		}
	}
	if err := indexGraphQLFragments(ctx, files, schemas, read); err != nil {
		return nil, err
	}
	for _, path := range slices.Sorted(maps.Keys(drafts)) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if IsGraphQLFile(path) {
			if schema := GraphQLSchemaFor(schemas, path); schema != nil {
				schema.Problems = append(schema.Problems, schema.queryProblems(path, drafts[path])...)
			}
		}
	}
	return schemas, nil
}

func matchesGraphQLPointer(dir, file string, patterns []string) bool {
	relative, err := filepath.Rel(dir, file)
	if err != nil || !filepath.IsLocal(relative) {
		return false
	}
	return slices.ContainsFunc(patterns, func(pointer string) bool {
		matched, _ := doublestar.Match(strings.TrimPrefix(filepath.ToSlash(pointer), "./"), filepath.ToSlash(relative))
		return matched
	})
}

func indexGraphQLFragments(ctx context.Context, files []string, schemas []GraphQLSchema, read func(string) (string, error)) error {
	counts := make(map[*GraphQLSchema]int)
	for _, path := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		schema := GraphQLSchemaFor(schemas, path)
		if schema == nil || schema.compiled == nil || counts[schema] >= 500 || len(schema.Documents) > 0 &&
			!matchesGraphQLPointer(schema.Dir, path, schema.Documents) {
			continue
		}
		counts[schema]++
		text, err := read(path)
		if err != nil || !strings.Contains(text, "fragment") {
			continue
		}
		source := &ast.Source{Name: path, Input: text}
		doc, err := parser.ParseQueryWithTokenLimit(source, 50000)
		if err != nil {
			continue
		}
		for _, fragment := range doc.Fragments {
			if schema.fragments == nil {
				schema.fragments = make(map[string]*ast.Source)
			}
			if schema.fragments[fragment.Name] == nil {
				schema.fragments[fragment.Name] = source
			}
		}
	}
	return nil
}

func (s *GraphQLSchema) analyze(ctx context.Context, read func(string) (string, error)) error {
	definitions := make(map[string]bool)
	directives := make(map[string]bool)
	var doc ast.SchemaDocument
	for _, path := range s.Files[:min(500, len(s.Files))] {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		text, err := read(path)
		if err != nil {
			s.Problems = append(s.Problems, GraphQLProblem{Path: path, Message: err.Error()})
			continue
		}
		source := &ast.Source{Name: path, Input: text}
		parsed, err := parser.ParseSchemaWithLimit(source, 50000)
		if err != nil {
			if _, queryErr := parser.ParseQueryWithTokenLimit(source, 50000); queryErr != nil {
				s.Problems = append(s.Problems, graphQLProblem(err, path, text))
			}
			continue
		}
		doc.Merge(parsed)
		for _, d := range parsed.Definitions {
			if definitions[d.Name] {
				continue
			}
			definitions[d.Name] = true
			switch d.Kind {
			case ast.InputObject:
				s.Stats.Inputs++
			case ast.Enum:
				s.Stats.Enums++
			default:
				s.Stats.Types++
			}
		}
		for _, directive := range parsed.Directives {
			directives[directive.Name] = true
		}
	}
	s.Stats.Directives = len(directives)
	if len(doc.Definitions)+len(doc.Extensions) == 0 {
		return nil
	}
	prelude, err := parser.ParseSchema(validator.Prelude)
	if err != nil {
		return err
	}
	prelude.Merge(&doc)
	s.compiled, err = validator.ValidateSchemaDocument(prelude)
	if err != nil {
		s.compiled = nil
		var ge *gqlerror.Error
		if errors.As(err, &ge) {
			path, _ := ge.Extensions["file"].(string)
			if slices.Contains(s.Files, path) {
				text, _ := read(path)
				s.Problems = append(s.Problems, graphQLProblem(err, path, text))
			}
		}
	}
	return nil
}

func graphQLProblem(err error, path, text string) GraphQLProblem {
	problem := GraphQLProblem{Path: path, Message: err.Error()}
	var ge *gqlerror.Error
	if errors.As(err, &ge) {
		problem.Message = ge.Message
		if len(ge.Locations) > 0 {
			at := ge.Locations[0]
			problem.At = Position{Line: max(0, at.Line-1)}
			rows := strings.SplitN(text, "\n", max(1, at.Line+1))
			if problem.At.Line < len(rows) {
				row := []rune(rows[problem.At.Line])
				problem.At.Column = UTF16Len(string(row[:min(len(row), max(0, at.Column-1))]))
			}
		}
	}
	return problem
}

func (endpoint GraphQLEndpoint) Resolve(values map[string]string) (GraphQLEndpoint, []string) {
	var missing []string
	expand := func(value string) string {
		return graphQLVariable.ReplaceAllStringFunc(value, func(token string) string {
			pair := graphQLVariable.FindStringSubmatchIndex(token)
			name := token[pair[2]:pair[3]]
			if v := values[name]; v != "" {
				return v
			}
			if pair[4] >= 0 {
				return token[pair[4]:pair[5]]
			}
			if !slices.Contains(missing, name) {
				missing = append(missing, name)
			}
			return ""
		})
	}
	endpoint.URL = expand(endpoint.URL)
	endpoint.Headers = slices.Clone(endpoint.Headers)
	for i := range endpoint.Headers {
		endpoint.Headers[i].Value = expand(endpoint.Headers[i].Value)
	}
	return endpoint, missing
}

func (endpoint GraphQLEndpoint) Request(query, variables string) (HTTPRequest, error) {
	var values json.RawMessage
	if variables = strings.TrimSpace(variables); variables != "" {
		if variables[0] != '{' || !json.Valid([]byte(variables)) {
			return HTTPRequest{}, errors.New("variables must be a JSON object")
		}
		values = json.RawMessage(variables)
	}
	body, err := json.Marshal(struct {
		Query     string          `json:"query"`
		Variables json.RawMessage `json:"variables,omitempty"`
	}{query, values})
	if err != nil {
		return HTTPRequest{}, fmt.Errorf("encode GraphQL request: %w", err)
	}
	headers := httpDefaultHeader(slices.Clone(endpoint.Headers), "Content-Type", "application/json")
	return HTTPRequest{Method: http.MethodPost, URL: endpoint.URL, Headers: headers, Body: string(body)}, nil
}

func GraphQLResponseErrors(body string) int {
	var result struct{ Errors []json.RawMessage }
	if json.Unmarshal([]byte(body), &result) != nil {
		return 0
	}
	return len(result.Errors)
}
