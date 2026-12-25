package workspace

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vektah/gqlparser/v2/ast"
	"go.yaml.in/yaml/v3"
)

const (
	openAPIMaxRefDepth     = 8
	openAPIMaxSchemaFields = 64
	openAPIMaxSchemaNodes  = 256
	openAPIMaxExampleNodes = 256
	openAPIMaxExampleDepth = 8
)

var (
	reOpenAPIYAMLHead = regexp.MustCompile(`(?m)^openapi\s*:`)
	reSwaggerYAMLHead = regexp.MustCompile(`(?m)^swagger\s*:`)
)

// isOpenAPICandidateFile returns true when a YAML/JSON file is likely an OpenAPI/Swagger specification.
func isOpenAPICandidateFile(rel, text string) bool {
	base := strings.ToLower(path.Base(rel))
	ext := strings.ToLower(path.Ext(base))
	if ext != ".yaml" && ext != ".yml" && ext != ".json" {
		return false
	}
	if strings.Contains(base, "openapi") || strings.Contains(base, "swagger") {
		return true
	}
	// Quick prefix sniff (first 2 KB) to avoid YAML-parsing unrelated large config/lock JSON files.
	head := text
	if len(head) > 2048 {
		head = head[:2048]
	}
	return strings.Contains(head, `"openapi"`) ||
		strings.Contains(head, `"swagger"`) ||
		reOpenAPIYAMLHead.MatchString(head) ||
		reSwaggerYAMLHead.MatchString(head)
}

// discoverOpenAPIEndpoints parses OpenAPI 3.0/3.1 and Swagger 2.0 YAML/JSON specifications
// with strict depth/cycle protection on local $ref resolution and exact YAML line tracking.
func discoverOpenAPIEndpoints(f endpointSourceFile) []Endpoint {
	if !isOpenAPICandidateFile(f.rel, f.text) || len(f.text) > endpointMaxFileSize {
		return nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(f.text), &doc); err != nil || len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	if root == nil || root.Kind != yaml.MappingNode {
		return nil
	}

	openAPIVer := yamlScalar(yamlMapGet(root, "openapi"))
	swaggerVer := yamlScalar(yamlMapGet(root, "swagger"))
	if openAPIVer == "" && swaggerVer == "" {
		return nil
	}
	framework := "OpenAPI"
	if swaggerVer != "" && openAPIVer == "" {
		framework = "Swagger 2.0"
	}

	baseURL := resolveOpenAPIServerURL(root, swaggerVer != "" && openAPIVer == "")
	globalConsumes := yamlStringSlice(yamlMapGet(root, "consumes"))
	globalProduces := yamlStringSlice(yamlMapGet(root, "produces"))

	pathsNode := yamlMapGet(root, "paths")
	if pathsNode == nil || pathsNode.Kind != yaml.MappingNode {
		return nil
	}

	lines := strings.Split(f.text, "\n")
	cursor := newUTF16LineCursor(lines)
	var endpoints []Endpoint
	for i := 0; i+1 < len(pathsNode.Content); i += 2 {
		routeKeyNode := pathsNode.Content[i]
		routeKey := routeKeyNode.Value
		pathItem := resolveYAMLRef(root, pathsNode.Content[i+1], map[string]bool{}, 0)
		if pathItem == nil || pathItem.Kind != yaml.MappingNode {
			continue
		}

		// Path-level shared parameters inherited by all operations under this path.
		pathParams := parseOpenAPIParameters(root, yamlMapGet(pathItem, "parameters"))

		for j := 0; j+1 < len(pathItem.Content); j += 2 {
			methodNode := pathItem.Content[j]
			methodName := strings.ToUpper(strings.TrimSpace(methodNode.Value))
			switch methodName {
			case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "TRACE":
			default:
				continue
			}
			opNode := resolveYAMLRef(root, pathItem.Content[j+1], map[string]bool{}, 0)
			if opNode == nil || opNode.Kind != yaml.MappingNode {
				continue
			}

			opID := yamlScalar(yamlMapGet(opNode, "operationId"))
			summary := yamlScalar(yamlMapGet(opNode, "summary"))
			desc := yamlScalar(yamlMapGet(opNode, "description"))
			tags := yamlStringSlice(yamlMapGet(opNode, "tags"))
			deprecated := strings.EqualFold(yamlScalar(yamlMapGet(opNode, "deprecated")), "true")
			consumes := yamlStringSlice(yamlMapGet(opNode, "consumes"))
			if len(consumes) == 0 {
				consumes = globalConsumes
			}
			produces := yamlStringSlice(yamlMapGet(opNode, "produces"))
			if len(produces) == 0 {
				produces = globalProduces
			}

			// Merge path-level and operation-level parameters (operation overrides path on name+in).
			opParams, swaggerBody := parseOpenAPIParametersAndBody(root, yamlMapGet(opNode, "parameters"), consumes)
			mergedParams := mergeEndpointParams(pathParams, opParams)

			// Parse OpenAPI 3.x requestBody (or fallback to Swagger 2.0 in:body parameter).
			reqBody := parseOpenAPIRequestBody(root, yamlMapGet(opNode, "requestBody"))
			if reqBody == nil {
				reqBody = swaggerBody
			}
			if reqBody != nil && reqBody.ContentType != "" && len(consumes) == 0 {
				consumes = []string{reqBody.ContentType}
			}

			responses := parseOpenAPIResponses(root, yamlMapGet(opNode, "responses"), produces)
			if len(produces) == 0 {
				for _, r := range responses {
					if r.ContentType != "" {
						produces = []string{r.ContentType}
						break
					}
				}
			}

			handler := opID
			if handler == "" && summary != "" {
				handler = summary
			}
			line, col := cursor.position(methodNode, routeKeyNode)

			endpoints = append(endpoints, Endpoint{
				Method:      methodName,
				Path:        normalizeEndpointPath(routeKey),
				Framework:   framework,
				Protocol:    EndpointProtocolOpenAPI,
				Direction:   EndpointDirectionSpec,
				Handler:     handler,
				File:        f.rel,
				Line:        line,
				Column:      col,
				BaseURL:     baseURL,
				Summary:     summary,
				Description: desc,
				Tags:        tags,
				Consumes:    consumes,
				Produces:    produces,
				Params:      mergedParams,
				RequestBody: reqBody,
				Responses:   responses,
				Deprecated:  deprecated,
				SourceKind:  "openapi",
			})
		}
	}
	return endpoints
}

type utf16LineCursor struct {
	lines    []string
	line     int
	byteOff  int
	runeIdx  int
	utf16Col int
}

func newUTF16LineCursor(lines []string) *utf16LineCursor {
	return &utf16LineCursor{lines: lines, line: -1}
}

func (c *utf16LineCursor) position(primary, fallback *yaml.Node) (int, int) {
	node := primary
	if node == nil || node.Line <= 0 {
		node = fallback
	}
	if node == nil || node.Line <= 0 {
		return 0, 0
	}
	line := node.Line - 1
	if node.Column <= 1 || line >= len(c.lines) {
		return line, 0
	}
	targetRunes := node.Column - 1
	if c.line != line || targetRunes < c.runeIdx {
		c.line = line
		c.byteOff = 0
		c.runeIdx = 0
		c.utf16Col = 0
	}
	s := c.lines[line]
	for c.runeIdx < targetRunes && c.byteOff < len(s) {
		r, size := utf8.DecodeRuneInString(s[c.byteOff:])
		c.byteOff += size
		c.runeIdx++
		if r > 0xFFFF {
			c.utf16Col += 2
		} else {
			c.utf16Col++
		}
	}
	return line, c.utf16Col
}

func resolveOpenAPIServerURL(root *yaml.Node, isSwagger2 bool) string {
	if !isSwagger2 {
		if servers := yamlMapGet(root, "servers"); servers != nil && servers.Kind == yaml.SequenceNode && len(servers.Content) > 0 {
			if u := yamlScalar(yamlMapGet(servers.Content[0], "url")); u != "" {
				return u
			}
		}
	}
	host := yamlScalar(yamlMapGet(root, "host"))
	basePath := yamlScalar(yamlMapGet(root, "basePath"))
	if host != "" {
		scheme := "https"
		if schemes := yamlStringSlice(yamlMapGet(root, "schemes")); len(schemes) > 0 {
			scheme = schemes[0]
		}
		return strings.TrimRight(scheme+"://"+host+basePath, "/")
	}
	return ""
}

func yamlMapGet(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func yamlScalar(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		return ""
	}
	return strings.TrimSpace(n.Value)
}

func yamlStringSlice(n *yaml.Node) []string {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	out := make([]string, 0, len(n.Content))
	for _, item := range n.Content {
		if v := yamlScalar(item); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func resolveYAMLRef(root, node *yaml.Node, visited map[string]bool, depth int) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode || depth >= openAPIMaxRefDepth {
		return node
	}
	ref := yamlScalar(yamlMapGet(node, "$ref"))
	if ref == "" || !strings.HasPrefix(ref, "#/") {
		return node
	}
	if visited[ref] {
		return nil
	}
	visited[ref] = true
	defer delete(visited, ref)

	cur := root
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		cur = yamlMapGet(cur, part)
		if cur == nil {
			return nil
		}
	}
	return resolveYAMLRef(root, cur, visited, depth+1)
}

func parseOpenAPIParameters(root, node *yaml.Node) []EndpointParam {
	params, _ := parseOpenAPIParametersAndBody(root, node, nil)
	return params
}

func parseOpenAPIParametersAndBody(root, node *yaml.Node, consumes []string) ([]EndpointParam, *EndpointBody) {
	if node == nil || node.Kind != yaml.SequenceNode {
		return nil, nil
	}
	var params []EndpointParam
	var body *EndpointBody
	for _, item := range node.Content {
		pNode := resolveYAMLRef(root, item, map[string]bool{}, 0)
		if pNode == nil || pNode.Kind != yaml.MappingNode {
			continue
		}
		name := yamlScalar(yamlMapGet(pNode, "name"))
		in := strings.ToLower(yamlScalar(yamlMapGet(pNode, "in")))
		if in == "body" {
			// Swagger 2.0 body parameter
			schemaNode := yamlMapGet(pNode, "schema")
			ct := "application/json"
			if len(consumes) > 0 {
				ct = consumes[0]
			}
			body = buildEndpointBodyFromSchema(root, ct, schemaNode, nil)
			continue
		}
		if name == "" || in == "" {
			continue
		}
		typeName := yamlScalar(yamlMapGet(pNode, "type"))
		defVal := yamlScalar(yamlMapGet(pNode, "default"))
		if schema := resolveYAMLRef(root, yamlMapGet(pNode, "schema"), map[string]bool{}, 0); schema != nil {
			if t := yamlScalar(yamlMapGet(schema, "type")); t != "" {
				typeName = t
			}
			if d := yamlScalar(yamlMapGet(schema, "default")); d != "" && defVal == "" {
				defVal = d
			}
			if ex := yamlScalar(yamlMapGet(schema, "example")); ex != "" && defVal == "" {
				defVal = ex
			}
		}
		if ex := yamlScalar(yamlMapGet(pNode, "example")); ex != "" && defVal == "" {
			defVal = ex
		}
		params = append(params, EndpointParam{
			Name:        name,
			In:          in,
			Type:        typeName,
			Required:    strings.EqualFold(yamlScalar(yamlMapGet(pNode, "required")), "true") || in == "path",
			Default:     defVal,
			Description: yamlScalar(yamlMapGet(pNode, "description")),
		})
	}
	return params, body
}

func parseOpenAPIRequestBody(root, node *yaml.Node) *EndpointBody {
	bodyNode := resolveYAMLRef(root, node, map[string]bool{}, 0)
	if bodyNode == nil || bodyNode.Kind != yaml.MappingNode {
		return nil
	}
	content := yamlMapGet(bodyNode, "content")
	if content == nil || content.Kind != yaml.MappingNode || len(content.Content) < 2 {
		return nil
	}
	// Prefer application/json if present, otherwise first media type.
	ct := content.Content[0].Value
	mediaNode := content.Content[1]
	for i := 0; i+1 < len(content.Content); i += 2 {
		if strings.Contains(strings.ToLower(content.Content[i].Value), "json") {
			ct = content.Content[i].Value
			mediaNode = content.Content[i+1]
			break
		}
	}
	return buildEndpointBodyFromSchema(root, ct, yamlMapGet(mediaNode, "schema"), yamlMapGet(mediaNode, "example"))
}

func buildEndpointBodyFromSchema(root *yaml.Node, contentType string, schemaNode, exampleNode *yaml.Node) *EndpointBody {
	typeName := ""
	if schemaNode != nil && schemaNode.Kind == yaml.MappingNode {
		if ref := yamlScalar(yamlMapGet(schemaNode, "$ref")); ref != "" {
			typeName = path.Base(ref)
		}
	}
	budget := openAPIMaxSchemaNodes
	fields := extractOpenAPISchemaFields(root, schemaNode, map[string]bool{}, 0, &budget)
	sample := ""
	if exampleNode != nil && validateSafeYAMLNode(exampleNode, openAPIMaxExampleNodes, openAPIMaxExampleDepth) {
		var raw any
		if err := exampleNode.Decode(&raw); err == nil && raw != nil {
			if data, err := json.MarshalIndent(raw, "", "  "); err == nil {
				sample = string(data)
			}
		}
	}
	if sample == "" && len(fields) > 0 {
		sample = synthesizeSampleJSON(fields, 0)
	}
	if typeName == "" && len(fields) == 0 && sample == "" {
		return &EndpointBody{ContentType: contentType}
	}
	return &EndpointBody{
		ContentType: contentType,
		TypeName:    typeName,
		Fields:      fields,
		SampleJSON:  sample,
	}
}

func parseOpenAPIResponses(root, node *yaml.Node, produces []string) []EndpointResponse {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	var out []EndpointResponse
	for i := 0; i+1 < len(node.Content); i += 2 {
		status := node.Content[i].Value
		rNode := resolveYAMLRef(root, node.Content[i+1], map[string]bool{}, 0)
		if rNode == nil || rNode.Kind != yaml.MappingNode {
			continue
		}
		resp := EndpointResponse{
			Status:      status,
			Description: yamlScalar(yamlMapGet(rNode, "description")),
		}
		if content := yamlMapGet(rNode, "content"); content != nil && content.Kind == yaml.MappingNode && len(content.Content) >= 2 {
			ct := content.Content[0].Value
			mediaNode := content.Content[1]
			for j := 0; j+1 < len(content.Content); j += 2 {
				if strings.Contains(strings.ToLower(content.Content[j].Value), "json") {
					ct = content.Content[j].Value
					mediaNode = content.Content[j+1]
					break
				}
			}
			resp.ContentType = ct
			schemaNode := yamlMapGet(mediaNode, "schema")
			if schemaNode != nil {
				if ref := yamlScalar(yamlMapGet(schemaNode, "$ref")); ref != "" {
					resp.TypeName = path.Base(ref)
				} else if t := yamlScalar(yamlMapGet(schemaNode, "type")); t != "" {
					resp.TypeName = t
				}
				budget := openAPIMaxSchemaNodes
				resp.Fields = extractOpenAPISchemaFields(root, schemaNode, map[string]bool{}, 0, &budget)
			}
		} else if schemaNode := yamlMapGet(rNode, "schema"); schemaNode != nil {
			// Swagger 2.0 response schema
			if len(produces) > 0 {
				resp.ContentType = produces[0]
			}
			if ref := yamlScalar(yamlMapGet(schemaNode, "$ref")); ref != "" {
				resp.TypeName = path.Base(ref)
			} else if t := yamlScalar(yamlMapGet(schemaNode, "type")); t != "" {
				resp.TypeName = t
			}
			budget := openAPIMaxSchemaNodes
			resp.Fields = extractOpenAPISchemaFields(root, schemaNode, map[string]bool{}, 0, &budget)
		}
		out = append(out, resp)
	}
	return out
}

// validateSafeYAMLNode rejects YAML aliases (preventing billion-laughs alias bombs)
// and enforces strict total node count and nesting depth caps before Decode.
func validateSafeYAMLNode(node *yaml.Node, maxNodes, maxDepth int) bool {
	remaining := maxNodes
	var walk func(n *yaml.Node, depth int) bool
	walk = func(n *yaml.Node, depth int) bool {
		if n == nil {
			return true
		}
		if n.Kind == yaml.AliasNode || n.Alias != nil {
			return false
		}
		if depth > maxDepth || remaining <= 0 {
			return false
		}
		remaining--
		for _, child := range n.Content {
			if !walk(child, depth+1) {
				return false
			}
		}
		return true
	}
	return walk(node, 0)
}

func extractOpenAPISchemaFields(root, schemaNode *yaml.Node, visited map[string]bool, depth int, remaining *int) []EndpointField {
	if schemaNode == nil || depth >= openAPIMaxRefDepth || remaining == nil || *remaining <= 0 {
		return nil
	}
	*remaining--
	if schemaNode.Kind == yaml.MappingNode {
		if ref := yamlScalar(yamlMapGet(schemaNode, "$ref")); ref != "" {
			if visited[ref] {
				return nil
			}
			visited[ref] = true
			defer delete(visited, ref)
			resolved := resolveYAMLRef(root, schemaNode, map[string]bool{}, 0)
			return extractOpenAPISchemaFields(root, resolved, visited, depth+1, remaining)
		}
	}
	if schemaNode.Kind != yaml.MappingNode {
		return nil
	}

	// Handle allOf composition safely under the shared node budget.
	if allOf := yamlMapGet(schemaNode, "allOf"); allOf != nil && allOf.Kind == yaml.SequenceNode {
		var combined []EndpointField
		seen := make(map[string]bool)
		for _, sub := range allOf.Content {
			if *remaining <= 0 {
				break
			}
			for _, f := range extractOpenAPISchemaFields(root, sub, visited, depth+1, remaining) {
				if !seen[f.Name] && len(combined) < openAPIMaxSchemaFields {
					seen[f.Name] = true
					combined = append(combined, f)
				}
			}
		}
		if len(combined) > 0 {
			return combined
		}
	}

	reqSet := make(map[string]bool)
	for _, r := range yamlStringSlice(yamlMapGet(schemaNode, "required")) {
		reqSet[r] = true
	}

	props := yamlMapGet(schemaNode, "properties")
	if props == nil || props.Kind != yaml.MappingNode {
		return nil
	}
	var fields []EndpointField
	for i := 0; i+1 < len(props.Content) && len(fields) < openAPIMaxSchemaFields && *remaining > 0; i += 2 {
		*remaining--
		name := props.Content[i].Value
		propNode := props.Content[i+1]
		resolved := propNode
		typeName := ""
		propRef := ""
		if propNode.Kind == yaml.MappingNode {
			if ref := yamlScalar(yamlMapGet(propNode, "$ref")); ref != "" {
				typeName = path.Base(ref)
				propRef = ref
				if !visited[ref] {
					resolved = resolveYAMLRef(root, propNode, map[string]bool{}, 0)
				} else {
					resolved = nil
				}
			}
		}
		var children []EndpointField
		example := ""
		if resolved != nil && resolved.Kind == yaml.MappingNode {
			if typeName == "" {
				typeName = yamlScalar(yamlMapGet(resolved, "type"))
				if fmtStr := yamlScalar(yamlMapGet(resolved, "format")); fmtStr != "" && typeName != "" {
					typeName += "(" + fmtStr + ")"
				}
			}
			example = yamlScalar(yamlMapGet(resolved, "example"))
			if *remaining > 0 && (yamlMapGet(resolved, "properties") != nil || yamlMapGet(resolved, "allOf") != nil) {
				if propRef != "" {
					visited[propRef] = true
					children = extractOpenAPISchemaFields(root, resolved, visited, depth+1, remaining)
					delete(visited, propRef)
				} else {
					children = extractOpenAPISchemaFields(root, resolved, visited, depth+1, remaining)
				}
			}
		}
		if typeName == "" {
			typeName = "any"
		}
		fields = append(fields, EndpointField{
			Name:     name,
			Type:     typeName,
			Required: reqSet[name],
			Example:  example,
			Children: children,
		})
	}
	return fields
}

func mergeEndpointParams(base, extra []EndpointParam) []EndpointParam {
	if len(base) == 0 {
		return extra
	}
	if len(extra) == 0 {
		return base
	}
	merged := slices.Clone(base)
	index := make(map[string]int, len(merged))
	for i, p := range merged {
		index[strings.ToLower(p.In)+"|"+p.Name] = i
	}
	for _, p := range extra {
		k := strings.ToLower(p.In) + "|" + p.Name
		if idx, exists := index[k]; exists {
			merged[idx] = p
		} else {
			index[k] = len(merged)
			merged = append(merged, p)
		}
	}
	return merged
}

// --- gRPC / Protocol Buffers (.proto) Parser ---

var (
	reProtoPackage = regexp.MustCompile(`^\s*package\s+([A-Za-z0-9_.]+)\s*;`)
	reProtoService = regexp.MustCompile(`^\s*service\s+([A-Za-z_][A-Za-z0-9_]*)\s*\{?`)
	reProtoRPC     = regexp.MustCompile(`^\s*rpc\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(\s*(stream\s+)?([A-Za-z0-9_.]+)\s*\)\s*returns\s*\(\s*(stream\s+)?([A-Za-z0-9_.]+)\s*\)`)
	reProtoMessage = regexp.MustCompile(`^\s*message\s+([A-Za-z_][A-Za-z0-9_]*)\s*\{?`)
	reProtoField   = regexp.MustCompile(`^\s*(?:(repeated|optional|required)\s+)?(map<[^>]+>|[A-Za-z0-9_.]+)\s+([A-Za-z_][A-Za-z0-9_]*)\s*=\s*\d+`)
)

func discoverGRPCEndpoints(f endpointSourceFile) ([]Endpoint, map[string][]EndpointField) {
	if f.ext != ".proto" {
		return nil, nil
	}
	lines := strings.Split(f.text, "\n")
	pkg := ""
	messages := make(map[string][]EndpointField)

	// Pass 1: extract package and message field definitions.
	currentMsg := ""
	braceDepth := 0
	msgDepth := 0
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		if pkg == "" {
			if pm := reProtoPackage.FindStringSubmatch(trimmed); len(pm) > 1 {
				pkg = pm[1]
			}
		}
		if mm := reProtoMessage.FindStringSubmatch(trimmed); len(mm) > 1 && currentMsg == "" {
			currentMsg = mm[1]
			msgDepth = braceDepth + 1
		} else if currentMsg != "" && braceDepth == msgDepth {
			if fm := reProtoField.FindStringSubmatch(trimmed); len(fm) > 3 {
				qual, ftype, fname := fm[1], fm[2], fm[3]
				if qual == "repeated" {
					ftype = "repeated " + ftype
				}
				if ftype != "option" && ftype != "reserved" && ftype != "oneof" && ftype != "message" && ftype != "enum" {
					messages[currentMsg] = append(messages[currentMsg], EndpointField{
						Name:     fname,
						Type:     ftype,
						Required: qual == "required",
					})
				}
			}
		}
		braceDepth += countBracesOutsideStrings(trimmed)
		if currentMsg != "" && braceDepth < msgDepth {
			currentMsg = ""
		}
	}

	// Pass 2: extract services and RPC methods.
	var endpoints []Endpoint
	currentSvc := ""
	braceDepth = 0
	svcDepth := 0
	for lineNum, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		if sm := reProtoService.FindStringSubmatch(trimmed); len(sm) > 1 {
			currentSvc = sm[1]
			svcDepth = braceDepth + 1
		} else if currentSvc != "" && braceDepth == svcDepth {
			if rm := reProtoRPC.FindStringSubmatch(trimmed); len(rm) > 5 {
				methodName := rm[1]
				clientStream := strings.TrimSpace(rm[2]) != ""
				reqType := rm[3]
				serverStream := strings.TrimSpace(rm[4]) != ""
				respType := rm[5]

				fullSvc := currentSvc
				if pkg != "" {
					fullSvc = pkg + "." + currentSvc
				}
				routePath := "/" + fullSvc + "/" + methodName
				streamSummary := "Unary RPC"
				switch {
				case clientStream && serverStream:
					streamSummary = "Bidirectional streaming RPC"
				case clientStream:
					streamSummary = "Client streaming RPC"
				case serverStream:
					streamSummary = "Server streaming RPC"
				}
				summary, desc := extractLeadingDocComment(lines, lineNum)
				if summary == "" {
					summary = streamSummary
				}
				deprecated := strings.Contains(trimmed, "deprecated = true") ||
					(lineNum+1 < len(lines) && strings.Contains(lines[lineNum+1], "deprecated = true"))

				simpleReq := simpleProtoType(reqType)
				simpleResp := simpleProtoType(respType)
				reqFields := messages[simpleReq]
				respFields := messages[simpleResp]

				endpoints = append(endpoints, Endpoint{
					Method:      "RPC",
					Path:        routePath,
					Framework:   "gRPC",
					Protocol:    EndpointProtocolGRPC,
					Direction:   EndpointDirectionServer,
					Handler:     currentSvc + "." + methodName,
					File:        f.rel,
					Line:        lineNum,
					Summary:     summary,
					Description: desc,
					Tags:        []string{currentSvc},
					RequestBody: &EndpointBody{
						ContentType: "application/grpc",
						TypeName:    reqType,
						Fields:      reqFields,
						SampleJSON:  synthesizeSampleJSON(reqFields, 0),
					},
					Responses: []EndpointResponse{
						{
							Status:      "0 (OK)",
							ContentType: "application/grpc",
							TypeName:    respType,
							Description: streamSummary,
							Fields:      respFields,
						},
					},
					Deprecated: deprecated,
					SourceKind: "proto",
				})
			}
		}
		braceDepth += countBracesOutsideStrings(trimmed)
		if currentSvc != "" && braceDepth < svcDepth {
			currentSvc = ""
		}
	}
	return endpoints, messages
}

func simpleProtoType(t string) string {
	if dot := strings.LastIndexByte(t, '.'); dot >= 0 {
		return t[dot+1:]
	}
	return t
}

// --- GraphQL Bridge (reuses Folder.DiscoverGraphQL) ---

func discoverGraphQLEndpoints(ctx context.Context, root *Folder, overlays map[string]string) []Endpoint {
	if root == nil {
		return nil
	}
	schemas, err := root.DiscoverGraphQL(ctx, overlays)
	if err != nil || len(schemas) == 0 {
		return nil
	}

	var endpoints []Endpoint
	for _, s := range schemas {
		defaultURL := ""
		if len(s.Endpoints) > 0 {
			defaultURL = s.Endpoints[0].URL
		}

		// 1. Emit configured GraphQL endpoints from graphql.config.yml
		for _, ep := range s.Endpoints {
			var params []EndpointParam
			for _, h := range ep.Headers {
				params = append(params, EndpointParam{
					Name:    h.Name,
					In:      "header",
					Type:    "string",
					Default: h.Value,
				})
			}
			endpoints = append(endpoints, Endpoint{
				Method:     "POST",
				Path:       "/graphql",
				Framework:  "GraphQL",
				Protocol:   EndpointProtocolGraphQL,
				Direction:  EndpointDirectionSpec,
				Handler:    ep.Name,
				File:       filepath.ToSlash(s.Config),
				Line:       ep.Line,
				BaseURL:    ep.URL,
				Summary:    fmt.Sprintf("GraphQL endpoint (%s)", ep.Name),
				Params:     params,
				SourceKind: "graphql",
			})
		}

		// 2. Emit compiled Query / Mutation / Subscription schema operations.
		if s.compiled == nil {
			continue
		}
		type rootOp struct {
			verb     string
			typeName string
		}
		for _, op := range []rootOp{
			{"QUERY", "Query"},
			{"MUTATION", "Mutation"},
			{"SUBSCRIPTION", "Subscription"},
		} {
			def := s.compiled.Types[op.typeName]
			if def == nil {
				continue
			}
			fields := slices.Clone(def.Fields)
			slices.SortStableFunc(fields, func(a, b *ast.FieldDefinition) int {
				return cmp.Compare(a.Name, b.Name)
			})
			for _, f := range fields {
				if f == nil || strings.HasPrefix(f.Name, "__") {
					continue
				}
				file := ""
				line := 0
				if f.Position != nil && f.Position.Src != nil {
					file = filepath.ToSlash(f.Position.Src.Name)
					line = max(0, f.Position.Line-1)
				}
				var params []EndpointParam
				for _, arg := range f.Arguments {
					if arg == nil {
						continue
					}
					defVal := ""
					if arg.DefaultValue != nil {
						defVal = arg.DefaultValue.String()
					}
					params = append(params, EndpointParam{
						Name:        arg.Name,
						In:          "argument",
						Type:        arg.Type.String(),
						Required:    arg.Type.NonNull,
						Default:     defVal,
						Description: strings.TrimSpace(arg.Description),
					})
				}
				retType := ""
				if f.Type != nil {
					retType = f.Type.String()
				}
				deprecated := f.Directives.ForName("deprecated") != nil
				desc := strings.TrimSpace(f.Description)
				summary := desc
				if nl := strings.IndexByte(summary, '\n'); nl >= 0 {
					summary = strings.TrimSpace(summary[:nl])
				}
				endpoints = append(endpoints, Endpoint{
					Method:      op.verb,
					Path:        "/graphql#" + op.typeName + "." + f.Name,
					Framework:   "GraphQL",
					Protocol:    EndpointProtocolGraphQL,
					Direction:   EndpointDirectionServer,
					Handler:     op.typeName + "." + f.Name,
					File:        file,
					Line:        line,
					BaseURL:     defaultURL,
					Summary:     summary,
					Description: desc,
					Tags:        []string{op.typeName},
					Params:      params,
					Responses: []EndpointResponse{
						{
							Status:      "200",
							ContentType: "application/json",
							TypeName:    retType,
							Description: "GraphQL response",
						},
					},
					Deprecated: deprecated,
					SourceKind: "graphql",
				})
			}
		}
	}
	return endpoints
}
