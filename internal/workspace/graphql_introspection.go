package workspace

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

const GraphQLGeneratedHeader = "# This file was generated. Do not edit manually."

const GraphQLIntrospectionQuery = `query IntrospectionQuery {
  __schema {
    queryType { name }
    mutationType { name }
    subscriptionType { name }
    types {
      kind name description
      fields(includeDeprecated: true) {
        name description args { ...InputValue } type { ...TypeRef } isDeprecated deprecationReason
      }
      inputFields { ...InputValue }
      interfaces { ...TypeRef }
      enumValues(includeDeprecated: true) { name description isDeprecated deprecationReason }
      possibleTypes { ...TypeRef }
    }
    directives { name description locations args { ...InputValue } }
  }
}
fragment InputValue on __InputValue { name description type { ...TypeRef } defaultValue }
fragment TypeRef on __Type {
  kind name ofType { kind name ofType { kind name ofType { kind name ofType {
    kind name ofType { kind name ofType { kind name ofType { kind name } } } } } } }
}`

func (schema GraphQLSchema) IntrospectionTarget() (string, error) {
	target := "schema.graphql"
	for _, pattern := range schema.Pointers {
		if !strings.ContainsAny(pattern, "*?{[") {
			target = pattern
			break
		}
	}
	if !filepath.IsLocal(target) || !projectEntry(filepath.Join(schema.Dir, target)) {
		return "", fs.ErrInvalid
	}
	return filepath.Join(schema.Dir, target), nil
}

type graphQLTypeRef struct {
	Kind, Name string
	OfType     *graphQLTypeRef
}

func (ref graphQLTypeRef) sdl() string {
	if ref.OfType != nil {
		switch ref.Kind {
		case "NON_NULL":
			return ref.OfType.sdl() + "!"
		case "LIST":
			return "[" + ref.OfType.sdl() + "]"
		}
	}
	return ref.Name
}

type graphQLInput struct {
	Name, Description string
	Type              graphQLTypeRef
	DefaultValue      *string
}

func (v graphQLInput) sdl() string {
	text := v.Name + ": " + v.Type.sdl()
	if v.DefaultValue != nil {
		text += " = " + *v.DefaultValue
	}
	return text
}

type graphQLMember struct {
	Name, Description, DeprecationReason string
	Args                                 []graphQLInput
	Type                                 graphQLTypeRef
	IsDeprecated                         bool
}

func graphQLArgs(args []graphQLInput) string {
	if len(args) == 0 {
		return ""
	}
	text := make([]string, 0, len(args))
	for _, arg := range args {
		text = append(text, arg.sdl())
	}
	return "(" + strings.Join(text, ", ") + ")"
}

func graphQLDescription(text, indent string) string {
	if text == "" {
		return ""
	}
	quoted, _ := json.Marshal(text)
	return indent + string(quoted) + "\n"
}

func (member graphQLMember) deprecation() string {
	if !member.IsDeprecated {
		return ""
	}
	if member.DeprecationReason == "" || member.DeprecationReason == "No longer supported" {
		return " @deprecated"
	}
	quoted, _ := json.Marshal(member.DeprecationReason)
	return " @deprecated(reason: " + string(quoted) + ")"
}

type graphQLIntrospectedType struct {
	Kind, Name, Description string
	Fields, EnumValues      []graphQLMember
	InputFields             []graphQLInput
	Interfaces              []graphQLTypeRef
	PossibleTypes           []graphQLTypeRef
}

func graphQLNames(refs []graphQLTypeRef, delimiter string) string {
	names := make([]string, 0, len(refs))
	for _, ref := range refs {
		names = append(names, ref.sdl())
	}
	return strings.Join(names, delimiter)
}

func (typ graphQLIntrospectedType) sdl() string {
	const indent = "    "
	header := graphQLDescription(typ.Description, "")
	var children []string
	switch typ.Kind {
	case "SCALAR":
		return header + "scalar " + typ.Name
	case "UNION":
		return header + "union " + typ.Name + " = " + graphQLNames(typ.PossibleTypes, " | ")
	case "OBJECT", "INTERFACE":
		kind := "type"
		if typ.Kind == "INTERFACE" {
			kind = "interface"
		}
		header += kind + " " + typ.Name
		if len(typ.Interfaces) > 0 {
			header += " implements " + graphQLNames(typ.Interfaces, " & ")
		}
		slices.SortFunc(typ.Fields, func(a, b graphQLMember) int { return cmp.Compare(a.Name, b.Name) })
		for _, field := range typ.Fields {
			children = append(children, graphQLDescription(field.Description, indent)+indent+
				field.Name+graphQLArgs(field.Args)+": "+field.Type.sdl()+field.deprecation())
		}
	case "ENUM":
		header += "enum " + typ.Name
		for _, v := range typ.EnumValues {
			children = append(children, graphQLDescription(v.Description, indent)+indent+v.Name+v.deprecation())
		}
	case "INPUT_OBJECT":
		header += "input " + typ.Name
		slices.SortFunc(typ.InputFields, func(a, b graphQLInput) int { return cmp.Compare(a.Name, b.Name) })
		for _, v := range typ.InputFields {
			children = append(children, graphQLDescription(v.Description, indent)+indent+v.sdl())
		}
	default:
		return ""
	}
	return header + " {\n" + strings.Join(children, "\n") + "\n}"
}

func GraphQLIntrospectionSDL(body string) (string, error) {
	type operation struct{ Name string }
	type directive struct {
		Name, Description string
		Locations         []string
		Args              []graphQLInput
	}
	type schemaData struct {
		QueryType, MutationType, SubscriptionType operation
		Types                                     []graphQLIntrospectedType
		Directives                                []directive
	}
	var response struct {
		Data struct {
			Schema *schemaData `json:"__schema"`
		}
		Errors []struct{ Message string }
	}
	if err := json.Unmarshal([]byte(body), &response); err != nil {
		return "", err
	}
	schema := response.Data.Schema
	if schema == nil {
		for _, failure := range response.Errors {
			if failure.Message != "" {
				return "", errors.New(failure.Message)
			}
		}
		return "", errors.New("response has no GraphQL schema")
	}
	parts := []string{GraphQLGeneratedHeader}
	var operations []string
	for _, root := range []struct{ operation, name string }{
		{"query", schema.QueryType.Name}, {"mutation", schema.MutationType.Name}, {"subscription", schema.SubscriptionType.Name},
	} {
		if root.name != "" {
			operations = append(operations, "    "+root.operation+": "+root.name)
		}
	}
	if len(operations) == 0 || len(schema.Types) == 0 {
		return "", errors.New("response has an empty GraphQL schema")
	}
	parts = append(parts, "schema {\n"+strings.Join(operations, "\n")+"\n}")
	slices.SortFunc(schema.Directives, func(a, b directive) int { return cmp.Compare(a.Name, b.Name) })
	for _, d := range schema.Directives {
		if !slices.Contains([]string{"include", "skip", "deprecated", "specifiedBy"}, d.Name) {
			parts = append(parts, graphQLDescription(d.Description, "")+"directive @"+d.Name+graphQLArgs(d.Args)+" on "+strings.Join(d.Locations, " | "))
		}
	}
	slices.SortFunc(schema.Types, func(a, b graphQLIntrospectedType) int { return cmp.Compare(a.Name, b.Name) })
	for _, kind := range []string{"INTERFACE", "UNION", "OBJECT", "ENUM", "SCALAR", "INPUT_OBJECT"} {
		for _, typ := range schema.Types {
			if typ.Kind != kind || strings.HasPrefix(typ.Name, "__") || kind == "SCALAR" &&
				slices.Contains([]string{"String", "Int", "Float", "Boolean", "ID"}, typ.Name) {
				continue
			}
			parts = append(parts, typ.sdl())
		}
	}
	sdl := strings.Join(parts, "\n\n") + "\n"
	if _, err := parser.ParseSchemaWithLimit(&ast.Source{Input: sdl}, 500000); err != nil {
		return "", fmt.Errorf("invalid introspection schema: %w", err)
	}
	return sdl, nil
}
