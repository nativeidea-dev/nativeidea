package workspace

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// sanitizeHTTPSingleLine strips CR/LF and NUL characters to prevent HTTP header or request-line injection.
func sanitizeHTTPSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.TrimSpace(s)
}

// sanitizeHTTPHeaderName strips CR/LF/colon/whitespace from header names to prevent header injection.
func sanitizeHTTPHeaderName(s string) string {
	s = sanitizeHTTPSingleLine(s)
	s = strings.ReplaceAll(s, ":", "")
	return strings.TrimSpace(s)
}

// FormatEndpointHTTPRequest builds a runnable .http request document for an endpoint.
func FormatEndpointHTTPRequest(ep Endpoint) string {
	proto := ep.Protocol
	if proto == "" {
		proto = EndpointProtocolHTTP
	}

	switch proto {
	case EndpointProtocolGRPC:
		return formatGRPCHTTPRequest(ep)
	case EndpointProtocolWebSocket:
		return formatWebSocketHTTPRequest(ep)
	case EndpointProtocolGraphQL:
		return formatGraphQLHTTPRequest(ep)
	}

	method := strings.ToUpper(sanitizeHTTPSingleLine(ep.Method))
	if method == "" || method == "ANY" {
		method = "GET"
	}
	target := resolveEndpointRequestURL(ep)

	var b strings.Builder
	titlePath := sanitizeHTTPSingleLine(ep.Path)
	if titlePath == "" {
		titlePath = "/"
	}
	title := method + " " + titlePath
	if h := sanitizeHTTPSingleLine(ep.Handler); h != "" {
		title += " (" + h + ")"
	}
	b.WriteString("### " + title + "\n")
	if ep.File != "" {
		b.WriteString(fmt.Sprintf("# Source: %s:%d [%s]\n", sanitizeHTTPSingleLine(ep.File), ep.Line+1, sanitizeHTTPSingleLine(ep.Framework)))
	}
	b.WriteString(method + " " + target + "\n")

	accept := "application/json"
	if len(ep.Produces) > 0 && sanitizeHTTPSingleLine(ep.Produces[0]) != "" {
		accept = sanitizeHTTPSingleLine(ep.Produces[0])
	}
	hasAccept := false
	hasContentType := false
	for _, p := range ep.Params {
		if strings.EqualFold(p.In, "header") {
			name := sanitizeHTTPHeaderName(p.Name)
			if name == "" {
				continue
			}
			if strings.EqualFold(name, "Accept") {
				hasAccept = true
			}
			if strings.EqualFold(name, "Content-Type") {
				hasContentType = true
			}
			val := sanitizeHTTPSingleLine(p.Default)
			if val == "" {
				val = sanitizeHTTPSingleLine(exampleValueForParam(p))
			}
			b.WriteString(fmt.Sprintf("%s: %s\n", name, val))
		}
	}
	if !hasAccept {
		b.WriteString("Accept: " + accept + "\n")
	}

	needsBody := method == "POST" || method == "PUT" || method == "PATCH" || ep.RequestBody != nil
	if needsBody {
		ct := "application/json"
		if ep.RequestBody != nil && sanitizeHTTPSingleLine(ep.RequestBody.ContentType) != "" {
			ct = sanitizeHTTPSingleLine(ep.RequestBody.ContentType)
		} else if len(ep.Consumes) > 0 && sanitizeHTTPSingleLine(ep.Consumes[0]) != "" {
			ct = sanitizeHTTPSingleLine(ep.Consumes[0])
		}
		if !hasContentType {
			b.WriteString("Content-Type: " + ct + "\n")
		}
		body := "{\n}"
		if ep.RequestBody != nil {
			if strings.TrimSpace(ep.RequestBody.SampleJSON) != "" {
				body = strings.TrimSpace(ep.RequestBody.SampleJSON)
			} else if len(ep.RequestBody.Fields) > 0 {
				body = synthesizeSampleJSON(ep.RequestBody.Fields, 0)
			}
		}
		b.WriteString("\n" + body + "\n")
	} else {
		b.WriteString("\n")
	}
	return b.String()
}

func resolveEndpointRequestURL(ep Endpoint) string {
	baseURL := strings.TrimRight(sanitizeHTTPSingleLine(ep.BaseURL), "/")
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}
	route := sanitizeHTTPSingleLine(ep.Path)
	if route == "" {
		route = "/"
	} else if !strings.HasPrefix(route, "/") && !strings.HasPrefix(route, "http://") && !strings.HasPrefix(route, "https://") && !strings.HasPrefix(route, "ws://") && !strings.HasPrefix(route, "wss://") {
		route = "/" + route
	}
	target := baseURL + route
	if strings.HasPrefix(route, "http://") || strings.HasPrefix(route, "https://") || strings.HasPrefix(route, "ws://") || strings.HasPrefix(route, "wss://") {
		target = route
	}
	var queryParts []string
	for _, p := range ep.Params {
		if strings.EqualFold(p.In, "query") && p.Name != "" {
			val := sanitizeHTTPSingleLine(p.Default)
			if val == "" {
				val = sanitizeHTTPSingleLine(exampleValueForParam(p))
			}
			queryParts = append(queryParts, url.QueryEscape(sanitizeHTTPSingleLine(p.Name))+"="+url.QueryEscape(val))
		}
	}
	if len(queryParts) > 0 {
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		target += sep + strings.Join(queryParts, "&")
	}
	return sanitizeHTTPSingleLine(target)
}

func formatGRPCHTTPRequest(ep Endpoint) string {
	host := sanitizeHTTPSingleLine(ep.BaseURL)
	if host == "" {
		host = "localhost:50051"
	}
	host = strings.TrimPrefix(strings.TrimPrefix(host, "http://"), "https://")
	host = strings.TrimRight(host, "/")
	route := strings.TrimPrefix(sanitizeHTTPSingleLine(ep.Path), "/")
	var b strings.Builder
	b.WriteString("### gRPC " + sanitizeHTTPSingleLine(ep.Path) + "\n")
	if ep.File != "" {
		b.WriteString(fmt.Sprintf("# Source: %s:%d [%s]\n", sanitizeHTTPSingleLine(ep.File), ep.Line+1, sanitizeHTTPSingleLine(ep.Framework)))
	}
	b.WriteString("GRPC " + host + "/" + route + "\n\n")
	body := "{\n}"
	if ep.RequestBody != nil {
		if strings.TrimSpace(ep.RequestBody.SampleJSON) != "" {
			body = strings.TrimSpace(ep.RequestBody.SampleJSON)
		} else if len(ep.RequestBody.Fields) > 0 {
			body = synthesizeSampleJSON(ep.RequestBody.Fields, 0)
		}
	}
	b.WriteString(body + "\n")
	return b.String()
}

func formatWebSocketHTTPRequest(ep Endpoint) string {
	baseURL := strings.TrimRight(sanitizeHTTPSingleLine(ep.BaseURL), "/")
	if baseURL == "" {
		baseURL = "ws://localhost:8080"
	} else if strings.HasPrefix(baseURL, "https://") {
		baseURL = "wss://" + strings.TrimPrefix(baseURL, "https://")
	} else if strings.HasPrefix(baseURL, "http://") {
		baseURL = "ws://" + strings.TrimPrefix(baseURL, "http://")
	}
	route := sanitizeHTTPSingleLine(ep.Path)
	if route == "" {
		route = "/"
	} else if !strings.HasPrefix(route, "/") && !strings.HasPrefix(route, "ws://") && !strings.HasPrefix(route, "wss://") {
		route = "/" + route
	}
	target := baseURL + route
	if strings.HasPrefix(route, "ws://") || strings.HasPrefix(route, "wss://") {
		target = route
	}
	var b strings.Builder
	b.WriteString("### WS " + route + "\n")
	if ep.File != "" {
		b.WriteString(fmt.Sprintf("# Source: %s:%d [%s]\n", sanitizeHTTPSingleLine(ep.File), ep.Line+1, sanitizeHTTPSingleLine(ep.Framework)))
	}
	b.WriteString("WEBSOCKET " + target + "\n")
	b.WriteString("Content-Type: application/json\n\n{\n  \"message\": \"hello\"\n}\n")
	return b.String()
}

func buildGraphQLHTTPRequest(ep Endpoint) HTTPRequest {
	baseURL := strings.TrimRight(sanitizeHTTPSingleLine(ep.BaseURL), "/")
	if baseURL == "" {
		baseURL = "http://localhost:8080/graphql"
	} else if !strings.HasSuffix(baseURL, "/graphql") && !strings.Contains(baseURL, "graphql") {
		baseURL += "/graphql"
	}
	opKind := "query"
	switch strings.ToUpper(sanitizeHTTPSingleLine(ep.Method)) {
	case "MUTATION":
		opKind = "mutation"
	case "SUBSCRIPTION":
		opKind = "subscription"
	}
	fieldName := sanitizeHTTPSingleLine(ep.Handler)
	if idx := strings.LastIndex(fieldName, "."); idx >= 0 {
		fieldName = fieldName[idx+1:]
	}
	if fieldName == "" {
		fieldName = "health"
	}
	var args []string
	for _, p := range ep.Params {
		if strings.EqualFold(p.In, "argument") && p.Name != "" {
			args = append(args, fmt.Sprintf("%s: %s", sanitizeHTTPSingleLine(p.Name), graphqlExampleLiteral(p.Type)))
		}
	}
	call := fieldName
	if len(args) > 0 {
		call += "(" + strings.Join(args, ", ") + ")"
	}
	queryDoc := fmt.Sprintf("%s { %s }", opKind, call)
	payload, _ := json.MarshalIndent(map[string]any{"query": queryDoc}, "", "  ")

	headers := []HTTPHeader{{Name: "Content-Type", Value: "application/json"}}
	for _, p := range ep.Params {
		if strings.EqualFold(p.In, "header") {
			name := sanitizeHTTPHeaderName(p.Name)
			if name == "" || strings.EqualFold(name, "Content-Type") {
				continue
			}
			headers = append(headers, HTTPHeader{Name: name, Value: sanitizeHTTPSingleLine(p.Default)})
		}
	}
	return HTTPRequest{
		Method:  "POST",
		URL:     baseURL,
		Headers: headers,
		Body:    string(payload),
	}
}

func formatGraphQLHTTPRequest(ep Endpoint) string {
	req := buildGraphQLHTTPRequest(ep)
	var b strings.Builder
	b.WriteString("### GraphQL " + sanitizeHTTPSingleLine(ep.Handler) + "\n")
	if ep.File != "" {
		b.WriteString(fmt.Sprintf("# Source: %s:%d [%s]\n", sanitizeHTTPSingleLine(ep.File), ep.Line+1, sanitizeHTTPSingleLine(ep.Framework)))
	}
	b.WriteString(req.Method + " " + req.URL + "\n")
	for _, h := range req.Headers {
		b.WriteString(fmt.Sprintf("%s: %s\n", h.Name, h.Value))
	}
	b.WriteString("\n" + req.Body + "\n")
	return b.String()
}

func graphqlExampleLiteral(typeName string) string {
	t := strings.ToLower(strings.Trim(typeName, "[]! "))
	switch {
	case strings.Contains(t, "int"):
		return "1"
	case strings.Contains(t, "float"):
		return "1.0"
	case strings.Contains(t, "bool"):
		return "true"
	default:
		return `"example"`
	}
}

func exampleValueForParam(p EndpointParam) string {
	if strings.TrimSpace(p.Default) != "" {
		return strings.TrimSpace(p.Default)
	}
	t := strings.ToLower(strings.TrimSpace(p.Type))
	switch {
	case strings.Contains(t, "int") || strings.Contains(t, "long") || strings.Contains(t, "short"):
		return "1"
	case strings.Contains(t, "float") || strings.Contains(t, "double") || strings.Contains(t, "number") || strings.Contains(t, "decimal"):
		return "1.0"
	case strings.Contains(t, "bool"):
		return "true"
	case strings.Contains(t, "uuid"):
		return "00000000-0000-0000-0000-000000000000"
	default:
		if p.Name != "" {
			return "{{" + p.Name + "}}"
		}
		return "example"
	}
}

// FormatEndpointExamples builds a ready-to-use client snippet for an endpoint in the requested language:
// "curl", "http", "fetch", "go", or "python".
func FormatEndpointExamples(ep Endpoint, lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "http", "rest":
		return FormatEndpointHTTPRequest(ep)
	case "fetch", "js", "javascript", "ts", "typescript":
		return formatFetchExample(ep)
	case "go", "golang":
		return formatGoExample(ep)
	case "python", "py", "requests":
		return formatPythonExample(ep)
	default:
		return formatCurlExample(ep)
	}
}

func endpointResolvedHTTPRequest(ep Endpoint) HTTPRequest {
	if ep.Protocol == EndpointProtocolGraphQL {
		return buildGraphQLHTTPRequest(ep)
	}
	method := strings.ToUpper(sanitizeHTTPSingleLine(ep.Method))
	if method == "" || method == "ANY" {
		method = "GET"
	}
	req := HTTPRequest{
		Method: method,
		URL:    resolveEndpointRequestURL(ep),
	}
	accept := "application/json"
	if len(ep.Produces) > 0 && sanitizeHTTPSingleLine(ep.Produces[0]) != "" {
		accept = sanitizeHTTPSingleLine(ep.Produces[0])
	}
	req.Headers = append(req.Headers, HTTPHeader{Name: "Accept", Value: accept})
	for _, p := range ep.Params {
		if strings.EqualFold(p.In, "header") {
			name := sanitizeHTTPHeaderName(p.Name)
			if name == "" || strings.EqualFold(name, "Accept") {
				continue
			}
			val := sanitizeHTTPSingleLine(p.Default)
			if val == "" {
				val = sanitizeHTTPSingleLine(exampleValueForParam(p))
			}
			req.Headers = append(req.Headers, HTTPHeader{Name: name, Value: val})
		}
	}
	if method == "POST" || method == "PUT" || method == "PATCH" || ep.RequestBody != nil {
		ct := "application/json"
		if ep.RequestBody != nil && sanitizeHTTPSingleLine(ep.RequestBody.ContentType) != "" {
			ct = sanitizeHTTPSingleLine(ep.RequestBody.ContentType)
		} else if len(ep.Consumes) > 0 && sanitizeHTTPSingleLine(ep.Consumes[0]) != "" {
			ct = sanitizeHTTPSingleLine(ep.Consumes[0])
		}
		req.Headers = httpDefaultHeader(req.Headers, "Content-Type", ct)
		if ep.RequestBody != nil && strings.TrimSpace(ep.RequestBody.SampleJSON) != "" {
			req.Body = strings.TrimSpace(ep.RequestBody.SampleJSON)
		} else if ep.RequestBody != nil && len(ep.RequestBody.Fields) > 0 {
			req.Body = synthesizeSampleJSON(ep.RequestBody.Fields, 0)
		} else {
			req.Body = "{}"
		}
	}
	return req
}

func formatCurlExample(ep Endpoint) string {
	return endpointResolvedHTTPRequest(ep).Curl()
}

func formatFetchExample(ep Endpoint) string {
	req := endpointResolvedHTTPRequest(ep)
	var b strings.Builder
	fmt.Fprintf(&b, "const response = await fetch(%q, {\n", req.URL)
	fmt.Fprintf(&b, "  method: %q,\n", req.Method)
	if len(req.Headers) > 0 {
		b.WriteString("  headers: {\n")
		for _, h := range req.Headers {
			fmt.Fprintf(&b, "    %q: %q,\n", h.Name, h.Value)
		}
		b.WriteString("  },\n")
	}
	if req.Body != "" {
		if json.Valid([]byte(req.Body)) {
			fmt.Fprintf(&b, "  body: JSON.stringify(%s),\n", req.Body)
		} else {
			fmt.Fprintf(&b, "  body: %q,\n", req.Body)
		}
	}
	b.WriteString("});\nconst data = await response.json();\n")
	return b.String()
}

func formatGoExample(ep Endpoint) string {
	req := endpointResolvedHTTPRequest(ep)
	var b strings.Builder
	b.WriteString("package main\n\nimport (\n\t\"fmt\"\n\t\"io\"\n\t\"net/http\"\n")
	if req.Body != "" {
		b.WriteString("\t\"strings\"\n")
	}
	b.WriteString(")\n\nfunc main() {\n")
	if req.Body != "" {
		fmt.Fprintf(&b, "\tbody := strings.NewReader(%q)\n", req.Body)
		fmt.Fprintf(&b, "\treq, err := http.NewRequest(%q, %q, body)\n", req.Method, req.URL)
	} else {
		fmt.Fprintf(&b, "\treq, err := http.NewRequest(%q, %q, nil)\n", req.Method, req.URL)
	}
	b.WriteString("\tif err != nil {\n\t\tpanic(err)\n\t}\n")
	for _, h := range req.Headers {
		fmt.Fprintf(&b, "\treq.Header.Set(%q, %q)\n", h.Name, h.Value)
	}
	b.WriteString("\tresp, err := http.DefaultClient.Do(req)\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\tdefer resp.Body.Close()\n\tdata, _ := io.ReadAll(resp.Body)\n\tfmt.Println(resp.Status, string(data))\n}\n")
	return b.String()
}

func formatPythonExample(ep Endpoint) string {
	req := endpointResolvedHTTPRequest(ep)
	var b strings.Builder
	b.WriteString("import requests\n\n")
	fmt.Fprintf(&b, "url = %q\n", req.URL)
	if len(req.Headers) > 0 {
		b.WriteString("headers = {\n")
		for _, h := range req.Headers {
			fmt.Fprintf(&b, "    %q: %q,\n", h.Name, h.Value)
		}
		b.WriteString("}\n")
	}
	if req.Body != "" {
		var parsed any
		dec := json.NewDecoder(strings.NewReader(req.Body))
		dec.UseNumber()
		if err := dec.Decode(&parsed); err == nil && json.Valid([]byte(req.Body)) {
			fmt.Fprintf(&b, "payload = %s\n", formatPythonLiteral(parsed, 0))
			fmt.Fprintf(&b, "response = requests.request(%q, url, headers=headers, json=payload)\n", req.Method)
		} else {
			fmt.Fprintf(&b, "data = %q\n", req.Body)
			fmt.Fprintf(&b, "response = requests.request(%q, url, headers=headers, data=data)\n", req.Method)
		}
	} else {
		fmt.Fprintf(&b, "response = requests.request(%q, url, headers=headers)\n", req.Method)
	}
	b.WriteString("print(response.status_code, response.text)\n")
	return b.String()
}

func formatPythonLiteral(v any, indent int) string {
	pad := strings.Repeat("    ", indent)
	nextPad := strings.Repeat("    ", indent+1)
	switch val := v.(type) {
	case nil:
		return "None"
	case bool:
		if val {
			return "True"
		}
		return "False"
	case json.Number:
		return val.String()
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case string:
		return strconv.Quote(val)
	case []any:
		if len(val) == 0 {
			return "[]"
		}
		var b strings.Builder
		b.WriteString("[\n")
		for _, item := range val {
			fmt.Fprintf(&b, "%s%s,\n", nextPad, formatPythonLiteral(item, indent+1))
		}
		fmt.Fprintf(&b, "%s]", pad)
		return b.String()
	case map[string]any:
		if len(val) == 0 {
			return "{}"
		}
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var b strings.Builder
		b.WriteString("{\n")
		for _, k := range keys {
			fmt.Fprintf(&b, "%s%q: %s,\n", nextPad, k, formatPythonLiteral(val[k], indent+1))
		}
		fmt.Fprintf(&b, "%s}", pad)
		return b.String()
	default:
		return strconv.Quote(fmt.Sprint(val))
	}
}

// --- OpenAPI 3.0.3 Spec Generation ---

type openAPIDoc struct {
	OpenAPI    string                    `yaml:"openapi" json:"openapi"`
	Info       openAPIInfo               `yaml:"info" json:"info"`
	Servers    []openAPIServer           `yaml:"servers,omitempty" json:"servers,omitempty"`
	Paths      map[string]map[string]any `yaml:"paths" json:"paths"`
	Components *openAPIComponents        `yaml:"components,omitempty" json:"components,omitempty"`
}

type openAPIInfo struct {
	Title   string `yaml:"title" json:"title"`
	Version string `yaml:"version" json:"version"`
}

type openAPIServer struct {
	URL string `yaml:"url" json:"url"`
}

type openAPIComponents struct {
	Schemas map[string]any `yaml:"schemas,omitempty" json:"schemas,omitempty"`
}

// toOpenAPIPath converts framework-specific route parameter syntax (:id, <int:id>, {id:[0-9]+})
// into OpenAPI 3.0.3 path template syntax ({id}).
func toOpenAPIPath(route string) string {
	norm := normalizeEndpointPath(route)
	// Strip regex constraints inside {param:regex} -> {param}
	norm = rePathBraceParam.ReplaceAllString(norm, "{$1}")
	// Convert :param -> /{param}
	norm = rePathColonParam.ReplaceAllString(norm, "/{$1}")
	// Convert <type:param> or <param> -> {param}
	norm = rePathAngleParam.ReplaceAllString(norm, "{$2}")
	return normalizeEndpointPath(norm)
}

// GenerateEndpointOpenAPI renders a valid OpenAPI 3.0.3 YAML (default) or JSON
// specification for a single endpoint.
func GenerateEndpointOpenAPI(ep Endpoint, format string) string {
	title := ep.Handler
	if title == "" {
		title = ep.Method + " " + ep.Path
	}
	return GenerateProjectOpenAPI(title, []Endpoint{ep}, format)
}

// GenerateProjectOpenAPI aggregates HTTP/OpenAPI endpoints into a complete,
// deterministically sorted OpenAPI 3.0.3 YAML (default) or JSON specification
// with deduplicated components.schemas and unique operationIds.
func GenerateProjectOpenAPI(title string, endpoints []Endpoint, format string) string {
	if strings.TrimSpace(title) == "" {
		title = "Project API"
	}
	doc := openAPIDoc{
		OpenAPI: "3.0.3",
		Info: openAPIInfo{
			Title:   title,
			Version: "1.0.0",
		},
		Paths: make(map[string]map[string]any),
	}

	schemas := make(map[string]any)
	seenServers := make(map[string]bool)
	usedOperationIDs := make(map[string]bool)

	// Sort deterministically, placing explicit HTTP methods ahead of ANY/"" so explicit GET always wins.
	sorted := slices.Clone(endpoints)
	slices.SortStableFunc(sorted, func(a, b Endpoint) int {
		if c := cmp.Compare(toOpenAPIPath(a.Path), toOpenAPIPath(b.Path)); c != 0 {
			return c
		}
		aAny := isAnyHTTPMethod(a.Method)
		bAny := isAnyHTTPMethod(b.Method)
		if aAny != bAny {
			if aAny {
				return 1
			}
			return -1
		}
		if c := cmp.Compare(a.Method, b.Method); c != 0 {
			return c
		}
		if c := cmp.Compare(a.File, b.File); c != 0 {
			return c
		}
		return cmp.Compare(a.Line, b.Line)
	})

	for _, ep := range sorted {
		if ep.Protocol != "" && ep.Protocol != EndpointProtocolHTTP && ep.Protocol != EndpointProtocolOpenAPI {
			continue
		}
		route := toOpenAPIPath(ep.Path)
		methodKey := openAPIMethodKey(ep.Method)
		if methodKey == "" {
			continue
		}
		// Never let an ANY fallback overwrite an existing explicit GET operation on the same path.
		if isAnyHTTPMethod(ep.Method) && doc.Paths[route] != nil {
			if _, exists := doc.Paths[route][methodKey]; exists {
				continue
			}
		}

		baseURL := strings.TrimRight(sanitizeHTTPSingleLine(ep.BaseURL), "/")
		if baseURL == "" {
			baseURL = "http://localhost:8080"
		}
		if !seenServers[baseURL] {
			seenServers[baseURL] = true
			doc.Servers = append(doc.Servers, openAPIServer{URL: baseURL})
		}

		op := make(map[string]any)
		if ep.Summary != "" {
			op["summary"] = ep.Summary
		} else if ep.Handler != "" {
			op["summary"] = ep.Handler
		}
		if ep.Description != "" && ep.Description != ep.Summary {
			op["description"] = ep.Description
		}
		if ep.Handler != "" {
			op["operationId"] = allocateUniqueOperationID(sanitizeOperationID(ep.Handler, methodKey, route), usedOperationIDs)
		}
		if len(ep.Tags) > 0 {
			op["tags"] = ep.Tags
		} else if ep.Framework != "" {
			op["tags"] = []string{ep.Framework}
		}
		if ep.Deprecated {
			op["deprecated"] = true
		}

		var params []map[string]any
		presentPathParams := make(map[string]bool)
		for _, p := range ep.Params {
			in := strings.ToLower(strings.TrimSpace(p.In))
			if in != "path" && in != "query" && in != "header" && in != "cookie" {
				continue
			}
			if in == "path" {
				presentPathParams[p.Name] = true
			}
			pm := map[string]any{
				"name":     p.Name,
				"in":       in,
				"required": p.Required || in == "path",
				"schema":   openAPIScalarSchema(p.Type, p.Default),
			}
			if p.Description != "" {
				pm["description"] = p.Description
			}
			params = append(params, pm)
		}
		// Ensure every {param} template in the OpenAPI path has a required path parameter definition.
		for _, m := range rePathBraceParam.FindAllStringSubmatch(route, -1) {
			pname := m[1]
			if pname != "" && !presentPathParams[pname] {
				presentPathParams[pname] = true
				params = append(params, map[string]any{
					"name":     pname,
					"in":       "path",
					"required": true,
					"schema":   map[string]any{"type": "string"},
				})
			}
		}
		if len(params) > 0 {
			op["parameters"] = params
		}

		if ep.RequestBody != nil {
			ct := ep.RequestBody.ContentType
			if ct == "" {
				ct = "application/json"
			}
			media := map[string]any{
				"schema": openAPISchemaOrRef(ep.RequestBody.TypeName, ep.RequestBody.Fields, schemas),
			}
			if ep.RequestBody.SampleJSON != "" {
				var parsed any
				if json.Unmarshal([]byte(ep.RequestBody.SampleJSON), &parsed) == nil {
					media["example"] = parsed
				}
			}
			op["requestBody"] = map[string]any{
				"required": true,
				"content": map[string]any{
					ct: media,
				},
			}
		}

		responses := make(map[string]any)
		if len(ep.Responses) > 0 {
			for _, resp := range ep.Responses {
				code := resp.Status
				if code == "" {
					code = "200"
				}
				desc := resp.Description
				if desc == "" {
					desc = httpStatusDescription(code)
				}
				entry := map[string]any{"description": desc}
				if resp.TypeName != "" || len(resp.Fields) > 0 {
					ct := resp.ContentType
					if ct == "" {
						ct = "application/json"
					}
					entry["content"] = map[string]any{
						ct: map[string]any{
							"schema": openAPISchemaOrRef(resp.TypeName, resp.Fields, schemas),
						},
					}
				}
				responses[code] = entry
			}
		} else {
			responses["200"] = map[string]any{"description": "OK"}
		}
		op["responses"] = responses

		if doc.Paths[route] == nil {
			doc.Paths[route] = make(map[string]any)
		}
		doc.Paths[route][methodKey] = op
	}

	if len(schemas) > 0 {
		doc.Components = &openAPIComponents{Schemas: schemas}
	}

	if strings.EqualFold(strings.TrimSpace(format), "json") {
		data, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return "{}\n"
		}
		return string(data) + "\n"
	}

	var out strings.Builder
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "openapi: 3.0.3\n"
	}
	_ = enc.Close()
	return out.String()
}

func isAnyHTTPMethod(method string) bool {
	m := strings.ToUpper(strings.TrimSpace(method))
	return m == "" || m == "ANY"
}

func allocateUniqueOperationID(base string, used map[string]bool) string {
	if base == "" {
		base = "operation"
	}
	if !used[base] {
		used[base] = true
		return base
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s_%d", base, n)
		if !used[candidate] {
			used[candidate] = true
			return candidate
		}
	}
}

func openAPIMethodKey(method string) string {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "TRACE":
		return strings.ToLower(strings.TrimSpace(method))
	case "ANY", "":
		return "get"
	default:
		return ""
	}
}

func sanitizeOperationID(handler, method, route string) string {
	raw := strings.TrimSpace(handler)
	if raw == "" {
		raw = method + "_" + route
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

func openAPIScalarSchema(typeName, defaultVal string) map[string]any {
	t := strings.ToLower(strings.TrimSpace(typeName))
	schema := map[string]any{"type": "string"}
	switch {
	case strings.HasPrefix(t, "[]") || strings.HasPrefix(t, "list<") || strings.HasPrefix(t, "array<") || strings.HasSuffix(t, "[]"):
		schema["type"] = "array"
		schema["items"] = map[string]any{"type": "string"}
	case strings.Contains(t, "int") || strings.Contains(t, "long") || strings.Contains(t, "short"):
		schema["type"] = "integer"
	case strings.Contains(t, "float") || strings.Contains(t, "double") || strings.Contains(t, "number") || strings.Contains(t, "decimal"):
		schema["type"] = "number"
	case strings.Contains(t, "bool"):
		schema["type"] = "boolean"
	case t == "object" || strings.HasPrefix(t, "map<") || strings.HasPrefix(t, "map["):
		schema["type"] = "object"
	}
	if defaultVal != "" {
		schema["default"] = defaultVal
	}
	return schema
}

func openAPISchemaOrRef(typeName string, fields []EndpointField, schemas map[string]any) map[string]any {
	cleanName := sanitizeSchemaName(typeName)
	if len(fields) > 0 && cleanName != "" {
		if _, exists := schemas[cleanName]; !exists {
			schemas[cleanName] = buildOpenAPIObjectSchema(fields, 0)
		}
		return map[string]any{"$ref": "#/components/schemas/" + cleanName}
	}
	if len(fields) > 0 {
		return buildOpenAPIObjectSchema(fields, 0)
	}
	if typeName != "" {
		return openAPIScalarSchema(typeName, "")
	}
	return map[string]any{"type": "object"}
}

func sanitizeSchemaName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	// Unwrap generics like List<UserDto> or ResponseEntity<UserDto>
	if start := strings.IndexByte(name, '<'); start >= 0 {
		if end := strings.LastIndexByte(name, '>'); end > start {
			name = strings.TrimSpace(name[start+1 : end])
		}
	}
	name = strings.TrimPrefix(name, "*")
	name = strings.TrimPrefix(name, "[]")
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		name = name[dot+1:]
	}
	switch strings.ToLower(name) {
	case "", "string", "str", "int", "int32", "int64", "integer", "long", "float", "float64", "double", "number", "bool", "boolean", "any", "object", "void", "unit":
		return ""
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func buildOpenAPIObjectSchema(fields []EndpointField, depth int) map[string]any {
	if depth >= 6 {
		return map[string]any{"type": "object"}
	}
	props := make(map[string]any, len(fields))
	var required []string
	for _, f := range fields {
		if f.Name == "" {
			continue
		}
		if len(f.Children) > 0 {
			props[f.Name] = buildOpenAPIObjectSchema(f.Children, depth+1)
		} else {
			s := openAPIScalarSchema(f.Type, "")
			if f.Example != "" {
				s["example"] = f.Example
			}
			props[f.Name] = s
		}
		if f.Required {
			required = append(required, f.Name)
		}
	}
	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func httpStatusDescription(code string) string {
	switch code {
	case "200":
		return "OK"
	case "201":
		return "Created"
	case "202":
		return "Accepted"
	case "204":
		return "No Content"
	case "400":
		return "Bad Request"
	case "401":
		return "Unauthorized"
	case "403":
		return "Forbidden"
	case "404":
		return "Not Found"
	case "500":
		return "Internal Server Error"
	default:
		return "Response"
	}
}

// synthesizeSampleJSON builds an indented JSON object literal from extracted DTO/schema fields.
func synthesizeSampleJSON(fields []EndpointField, depth int) string {
	if len(fields) == 0 || depth >= 6 {
		return "{}"
	}
	obj := buildSampleJSONObject(fields, depth)
	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(data)
}

func buildSampleJSONObject(fields []EndpointField, depth int) map[string]any {
	out := make(map[string]any, len(fields))
	if depth >= 6 {
		return out
	}
	for _, f := range fields {
		if f.Name == "" {
			continue
		}
		if len(f.Children) > 0 {
			out[f.Name] = buildSampleJSONObject(f.Children, depth+1)
			continue
		}
		out[f.Name] = sampleValueForField(f)
	}
	return out
}

func sampleValueForField(f EndpointField) any {
	if f.Example != "" {
		return f.Example
	}
	t := strings.ToLower(strings.TrimSpace(f.Type))
	switch {
	case strings.HasPrefix(t, "[]") || strings.HasPrefix(t, "list<") || strings.HasPrefix(t, "array<") || strings.HasSuffix(t, "[]") || strings.HasPrefix(t, "repeated "):
		return []any{}
	case strings.Contains(t, "int") || strings.Contains(t, "long") || strings.Contains(t, "short"):
		return 0
	case strings.Contains(t, "float") || strings.Contains(t, "double") || strings.Contains(t, "number") || strings.Contains(t, "decimal"):
		return 0.0
	case strings.Contains(t, "bool"):
		return false
	case t == "object" || strings.HasPrefix(t, "map<") || strings.HasPrefix(t, "map["):
		return map[string]any{}
	default:
		return ""
	}
}
