package workspace

import (
	"encoding/json"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestGenerateOpenAPIAndExamples(t *testing.T) {
	ep := Endpoint{
		Method:      "POST",
		Path:        "/api/orders/{id}",
		Framework:   "Spring",
		Protocol:    EndpointProtocolHTTP,
		Direction:   EndpointDirectionServer,
		Handler:     "OrderController.createOrder",
		File:        "src/OrderController.java",
		Line:        24,
		BaseURL:     "http://localhost:8090",
		Summary:     `Create order: "priority" & fast`,
		Description: "Line 1\nLine 2: with colon",
		Tags:        []string{"Orders"},
		Consumes:    []string{"application/json"},
		Produces:    []string{"application/json"},
		Params: []EndpointParam{
			{Name: "id", In: "path", Type: "string", Required: true},
			{Name: "dryRun", In: "query", Type: "boolean", Default: "false"},
			{Name: "X-Trace-Id", In: "header", Type: "string", Default: "abc-123"},
		},
		RequestBody: &EndpointBody{
			ContentType: "application/json",
			TypeName:    "CreateOrderReq",
			Fields: []EndpointField{
				{Name: "sku", Type: "string", Required: true, Example: "SKU-1"},
				{Name: "qty", Type: "int", Required: true},
			},
			SampleJSON: "{\n  \"qty\": 0,\n  \"sku\": \"SKU-1\"\n}",
		},
		Responses: []EndpointResponse{
			{
				Status:      "201",
				ContentType: "application/json",
				TypeName:    "CreateOrderReq",
				Description: "Order created",
				Fields: []EndpointField{
					{Name: "sku", Type: "string", Required: true},
				},
			},
		},
	}

	// 1. YAML generation must be valid YAML with escaped special characters & components.schemas
	yamlOut := GenerateEndpointOpenAPI(ep, "yaml")
	var yamlParsed map[string]any
	if err := yaml.Unmarshal([]byte(yamlOut), &yamlParsed); err != nil {
		t.Fatalf("GenerateEndpointOpenAPI(yaml) produced invalid YAML: %v\n%s", err, yamlOut)
	}
	if yamlParsed["openapi"] != "3.0.3" {
		t.Fatalf("openapi version = %v, want 3.0.3", yamlParsed["openapi"])
	}
	if !strings.Contains(yamlOut, "CreateOrderReq") || !strings.Contains(yamlOut, "#/components/schemas/CreateOrderReq") {
		t.Fatalf("missing deduplicated schema ref in YAML:\n%s", yamlOut)
	}

	// 2. JSON generation must be valid JSON
	jsonOut := GenerateProjectOpenAPI("Demo API", []Endpoint{ep, {
		Method:   "WS",
		Path:     "/ws/skip",
		Protocol: EndpointProtocolWebSocket,
	}}, "json")
	var jsonParsed map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &jsonParsed); err != nil {
		t.Fatalf("GenerateProjectOpenAPI(json) produced invalid JSON: %v\n%s", err, jsonOut)
	}
	paths, _ := jsonParsed["paths"].(map[string]any)
	if _, ok := paths["/api/orders/{id}"]; !ok {
		t.Fatalf("missing /api/orders/{id} in JSON OpenAPI:\n%s", jsonOut)
	}
	if _, leaked := paths["/ws/skip"]; leaked {
		t.Fatalf("WebSocket endpoint should not leak into OpenAPI paths")
	}

	// 3. Upgraded FormatEndpointHTTPRequest must include query params, headers, and DTO sample JSON
	httpReq := FormatEndpointHTTPRequest(ep)
	for _, want := range []string{
		"POST http://localhost:8090/api/orders/{id}?dryRun=false",
		"X-Trace-Id: abc-123",
		"Content-Type: application/json",
		`"sku": "SKU-1"`,
	} {
		if !strings.Contains(httpReq, want) {
			t.Errorf("FormatEndpointHTTPRequest missing %q:\n%s", want, httpReq)
		}
	}

	// 4. Multi-protocol HTTP request snippets
	if grpcReq := FormatEndpointHTTPRequest(Endpoint{
		Protocol: EndpointProtocolGRPC, Method: "RPC", Path: "/pkg.Svc/Call",
		RequestBody: &EndpointBody{SampleJSON: `{"id": "1"}`},
	}); !strings.Contains(grpcReq, "GRPC localhost:50051/pkg.Svc/Call") {
		t.Errorf("unexpected gRPC request:\n%s", grpcReq)
	}
	if wsReq := FormatEndpointHTTPRequest(Endpoint{
		Protocol: EndpointProtocolWebSocket, Method: "WS", Path: "/ws/chat", BaseURL: "https://chat.example.com",
	}); !strings.Contains(wsReq, "WEBSOCKET wss://chat.example.com/ws/chat") {
		t.Errorf("unexpected WebSocket request:\n%s", wsReq)
	}
	if gqlReq := FormatEndpointHTTPRequest(Endpoint{
		Protocol: EndpointProtocolGraphQL, Method: "QUERY", Handler: "Query.user",
		Params: []EndpointParam{{Name: "id", In: "argument", Type: "ID!"}},
	}); !strings.Contains(gqlReq, `"query": "query { user(id: \"example\") }"`) {
		t.Errorf("unexpected GraphQL request:\n%s", gqlReq)
	}

	// 5. FormatEndpointExamples across all supported languages
	for _, tc := range []struct {
		lang string
		want string
	}{
		{"curl", "curl -X POST 'http://localhost:8090/api/orders/{id}?dryRun=false'"},
		{"http", "POST http://localhost:8090/api/orders/{id}?dryRun=false"},
		{"fetch", "await fetch(\"http://localhost:8090/api/orders/{id}?dryRun=false\""},
		{"go", "http.NewRequest(\"POST\", \"http://localhost:8090/api/orders/{id}?dryRun=false\""},
		{"python", "requests.request(\"POST\", url"},
	} {
		out := FormatEndpointExamples(ep, tc.lang)
		if !strings.Contains(out, tc.want) {
			t.Errorf("FormatEndpointExamples(%q) missing %q:\n%s", tc.lang, tc.want, out)
		}
	}
}

func TestOpenAPI303SpecComplianceExamplesAndHeaderSafety(t *testing.T) {
	// 1. Python literal formatting for JSON booleans/null, and non-JSON body safety in Python & Fetch.
	jsonBoolEp := Endpoint{
		Method: "POST", Path: "/flags", Protocol: EndpointProtocolHTTP,
		RequestBody: &EndpointBody{
			ContentType: "application/json",
			SampleJSON:  `{"active": true, "deleted": false, "note": null}`,
		},
	}
	pyOut := FormatEndpointExamples(jsonBoolEp, "python")
	for _, want := range []string{`"active": True`, `"deleted": False`, `"note": None`, `json=payload`} {
		if !strings.Contains(pyOut, want) {
			t.Errorf("Python JSON example missing %q:\n%s", want, pyOut)
		}
	}

	xmlEp := Endpoint{
		Method: "POST", Path: "/xml", Protocol: EndpointProtocolHTTP,
		RequestBody: &EndpointBody{
			ContentType: "application/xml",
			SampleJSON:  "<order><id>1</id></order>",
		},
	}
	pyXML := FormatEndpointExamples(xmlEp, "python")
	if !strings.Contains(pyXML, `data = "<order><id>1</id></order>"`) || !strings.Contains(pyXML, `data=data`) {
		t.Errorf("Python non-JSON example should use data=:\n%s", pyXML)
	}
	fetchXML := FormatEndpointExamples(xmlEp, "fetch")
	if strings.Contains(fetchXML, "JSON.stringify(") || !strings.Contains(fetchXML, `body: "<order><id>1</id></order>"`) {
		t.Errorf("Fetch non-JSON example should escape string literal instead of JSON.stringify:\n%s", fetchXML)
	}

	// 2. GraphQL examples must not double-append /graphql#Query.user and must include real GraphQL JSON query body.
	gqlEp := Endpoint{
		Protocol: EndpointProtocolGraphQL,
		Method:   "QUERY",
		Path:     "/graphql#Query.user",
		BaseURL:  "http://localhost:4000/graphql",
		Handler:  "Query.user",
		Params:   []EndpointParam{{Name: "id", In: "argument", Type: "ID!"}},
	}
	for _, lang := range []string{"curl", "fetch", "go", "python"} {
		out := FormatEndpointExamples(gqlEp, lang)
		if strings.Contains(out, "/graphql#Query.user") {
			t.Errorf("GraphQL %s example leaked fragment path:\n%s", lang, out)
		}
		if !strings.Contains(out, "http://localhost:4000/graphql") || !strings.Contains(out, "query { user(") {
			t.Errorf("GraphQL %s example missing URL or query payload:\n%s", lang, out)
		}
	}

	// 3. OpenAPI 3.0.3 compliance: path template normalization, auto path param backfill, operationId dedup, explicit GET > ANY.
	specJSON := GenerateProjectOpenAPI("Compliance API", []Endpoint{
		{Method: "ANY", Path: "/items/:itemId", Handler: "handleItem", Summary: "Fallback ANY"},
		{Method: "GET", Path: "/items/:itemId", Handler: "handleItem", Summary: "Explicit GET"},
		{Method: "POST", Path: "/jobs/<int:job_id>", Handler: "handleItem"},
	}, "json")
	var parsed map[string]any
	if err := json.Unmarshal([]byte(specJSON), &parsed); err != nil {
		t.Fatalf("invalid OpenAPI JSON: %v\n%s", err, specJSON)
	}
	paths := parsed["paths"].(map[string]any)
	itemPath, ok := paths["/items/{itemId}"].(map[string]any)
	if !ok {
		t.Fatalf("expected normalized /items/{itemId}, got paths: %v", paths)
	}
	getOp := itemPath["get"].(map[string]any)
	if getOp["summary"] != "Explicit GET" {
		t.Errorf("explicit GET was overwritten by ANY: got summary=%v", getOp["summary"])
	}
	itemParams, _ := getOp["parameters"].([]any)
	if len(itemParams) != 1 || itemParams[0].(map[string]any)["name"] != "itemId" || itemParams[0].(map[string]any)["required"] != true {
		t.Errorf("missing auto-backfilled required path param itemId: %+v", itemParams)
	}
	jobPath, ok := paths["/jobs/{job_id}"].(map[string]any)
	if !ok {
		t.Fatalf("expected normalized /jobs/{job_id}, got paths: %v", paths)
	}
	postOp := jobPath["post"].(map[string]any)
	if getOp["operationId"] == postOp["operationId"] {
		t.Errorf("duplicate operationId not deduplicated: both %v", getOp["operationId"])
	}
	if postOp["operationId"] != "handleItem_2" {
		t.Errorf("deduplicated operationId = %v, want handleItem_2", postOp["operationId"])
	}

	// 4. CRLF injection stripping in .http generation.
	injected := FormatEndpointHTTPRequest(Endpoint{
		Method:  "GET",
		BaseURL: "http://localhost:8080\r\nX-Evil: 1",
		Path:    "/safe\nX-Injected: 2",
		Params: []EndpointParam{
			{Name: "X-Custom\r\nBcc", In: "header", Default: "ok\r\nEvil-Header: boom"},
		},
	})
	for _, line := range strings.Split(injected, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "X-Evil:") ||
			strings.HasPrefix(strings.TrimSpace(line), "X-Injected:") ||
			strings.HasPrefix(strings.TrimSpace(line), "Evil-Header:") {
			t.Fatalf("CRLF header injection leaked forged header line %q:\n%s", line, injected)
		}
	}
}
