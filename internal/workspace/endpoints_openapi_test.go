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
