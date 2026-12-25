package workspace

import (
	"context"
	"strings"
	"testing"
)

func TestDiscoverOpenAPISwaggerGRPCAndGraphQLEndpoints(t *testing.T) {
	root := t.TempDir()

	// 1. OpenAPI 3.0.3 YAML with $ref, circular $ref protection, path params, requestBody & responses
	writeTestFile(t, root, "specs/openapi.yaml", `openapi: 3.0.3
info:
  title: Orders API
  version: 1.0.0
servers:
  - url: https://api.orders.example
paths:
  /orders/{orderId}:
    parameters:
      - name: orderId
        in: path
        required: true
        schema:
          type: string
    get:
      operationId: getOrder
      summary: Fetch an order by ID
      tags:
        - Orders
      parameters:
        - name: expand
          in: query
          schema:
            type: boolean
            default: "false"
      responses:
        "200":
          description: Order found
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Order"
    post:
      operationId: updateOrder
      deprecated: true
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/Node"
      responses:
        "200":
          description: Updated
components:
  schemas:
    Order:
      type: object
      required:
        - id
      properties:
        id:
          type: string
          example: ord_123
        total:
          type: integer
    Node:
      type: object
      properties:
        label:
          type: string
        parent:
          $ref: "#/components/schemas/Node"
`)

	// 2. Swagger 2.0 JSON
	writeTestFile(t, root, "specs/swagger.json", `{
  "swagger": "2.0",
  "host": "legacy.example.com",
  "basePath": "/v2",
  "schemes": ["https"],
  "consumes": ["application/json"],
  "produces": ["application/json"],
  "paths": {
    "/customers": {
      "post": {
        "operationId": "createCustomer",
        "summary": "Register customer",
        "parameters": [
          {
            "name": "body",
            "in": "body",
            "schema": { "$ref": "#/definitions/Customer" }
          }
        ],
        "responses": {
          "201": { "description": "Created" }
        }
      }
    }
  },
  "definitions": {
    "Customer": {
      "type": "object",
      "properties": {
        "email": { "type": "string", "example": "a@example.com" }
      }
    }
  }
}`)

	// 3. gRPC .proto with unary & streaming RPCs and message definitions
	writeTestFile(t, root, "proto/billing.proto", `syntax = "proto3";
package acme.billing.v1;

message ChargeRequest {
  string account_id = 1;
  int64 amount = 2;
}

message ChargeResponse {
  string receipt_id = 1;
  bool ok = 2;
}

service BillingService {
  // Charge an account synchronously.
  rpc Charge (ChargeRequest) returns (ChargeResponse);
  rpc WatchEvents (ChargeRequest) returns (stream ChargeResponse);
}
`)

	// 4. GraphQL schema + graphql.config.yml
	writeTestFile(t, root, "graphql.config.yml", `schema: schema.graphql
extensions:
  endpoints:
    local:
      url: http://localhost:4000/graphql
      headers:
        Authorization: Bearer token
`)
	writeTestFile(t, root, "schema.graphql", `type Query {
  "Look up an invoice"
  invoice(id: ID!): String
}

type Mutation {
  closeInvoice(id: ID!): Boolean @deprecated(reason: "use archive")
}
`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	endpoints, err := DiscoverEndpoints(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("DiscoverEndpoints: %v", err)
	}

	find := func(proto EndpointProtocol, method, route string) *Endpoint {
		for i := range endpoints {
			ep := &endpoints[i]
			if ep.Protocol == proto && ep.Method == method && ep.Path == route {
				return ep
			}
		}
		return nil
	}

	// OpenAPI 3.0 assertions
	getOrd := find(EndpointProtocolOpenAPI, "GET", "/orders/{orderId}")
	if getOrd == nil {
		t.Fatalf("missing OpenAPI GET /orders/{orderId}; got %+v", endpoints)
	}
	if getOrd.BaseURL != "https://api.orders.example" || getOrd.Handler != "getOrder" || getOrd.Direction != EndpointDirectionSpec {
		t.Errorf("unexpected OpenAPI metadata: %+v", getOrd)
	}
	if getOrd.Line <= 0 {
		t.Errorf("expected exact YAML line > 0, got %d", getOrd.Line)
	}
	if len(getOrd.Params) != 2 {
		t.Errorf("expected path + query params, got %+v", getOrd.Params)
	}
	if len(getOrd.Responses) == 0 || len(getOrd.Responses[0].Fields) != 2 {
		t.Errorf("expected resolved Order response schema fields, got %+v", getOrd.Responses)
	}

	// Circular $ref must terminate safely and still extract non-recursive fields
	updOrd := find(EndpointProtocolOpenAPI, "POST", "/orders/{orderId}")
	if updOrd == nil || !updOrd.Deprecated || updOrd.RequestBody == nil || !strings.Contains(updOrd.RequestBody.SampleJSON, `"label"`) {
		t.Errorf("unexpected circular-$ref OpenAPI endpoint: %+v", updOrd)
	}

	// Swagger 2.0 assertions
	sw := find(EndpointProtocolOpenAPI, "POST", "/customers")
	if sw == nil || sw.Framework != "Swagger 2.0" || sw.BaseURL != "https://legacy.example.com/v2" {
		t.Errorf("unexpected Swagger 2.0 endpoint: %+v", sw)
	}
	if sw.RequestBody == nil || !strings.Contains(sw.RequestBody.SampleJSON, `"email"`) {
		t.Errorf("missing Swagger 2.0 body schema: %+v", sw.RequestBody)
	}

	// gRPC assertions
	charge := find(EndpointProtocolGRPC, "RPC", "/acme.billing.v1.BillingService/Charge")
	if charge == nil {
		t.Fatalf("missing gRPC Charge RPC; got %+v", endpoints)
	}
	if charge.Summary != "Charge an account synchronously." {
		t.Errorf("charge.Summary = %q", charge.Summary)
	}
	if charge.RequestBody == nil || !strings.Contains(charge.RequestBody.SampleJSON, `"account_id"`) {
		t.Errorf("missing gRPC ChargeRequest sample JSON: %+v", charge.RequestBody)
	}
	watch := find(EndpointProtocolGRPC, "RPC", "/acme.billing.v1.BillingService/WatchEvents")
	if watch == nil || len(watch.Responses) == 0 || !strings.Contains(watch.Responses[0].Description, "Server streaming") {
		t.Errorf("unexpected streaming gRPC endpoint: %+v", watch)
	}

	// GraphQL bridge assertions
	gqlQ := find(EndpointProtocolGraphQL, "QUERY", "/graphql#Query.invoice")
	if gqlQ == nil || gqlQ.BaseURL != "http://localhost:4000/graphql" || len(gqlQ.Params) != 1 || gqlQ.Params[0].Name != "id" {
		t.Errorf("unexpected GraphQL Query endpoint: %+v", gqlQ)
	}
	gqlM := find(EndpointProtocolGraphQL, "MUTATION", "/graphql#Mutation.closeInvoice")
	if gqlM == nil || !gqlM.Deprecated {
		t.Errorf("unexpected GraphQL Mutation endpoint: %+v", gqlM)
	}
	gqlCfg := find(EndpointProtocolGraphQL, "POST", "/graphql")
	if gqlCfg == nil || gqlCfg.BaseURL != "http://localhost:4000/graphql" {
		t.Errorf("missing graphql.config.yml endpoint: %+v", gqlCfg)
	}
}

func TestOpenAPISchemaCyclesDAGBudgetAndAliasBomb(t *testing.T) {
	root := t.TempDir()

	// Indirect property-level $ref cycle (A -> B -> A), diamond DAG (L0..L10), and YAML alias bomb in example.
	writeTestFile(t, root, "specs/openapi.yaml", `openapi: 3.0.3
info:
  title: Hardened Spec
  version: 1.0.0
paths:
  /cycle:
    post:
      operationId: testCycle
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/CycleA"
            example:
              a: &a ["x", "x", "x", "x"]
              b: &b [*a, *a, *a, *a]
              c: &c [*b, *b, *b, *b]
      responses:
        "200":
          description: ok
  /dag:
    post:
      operationId: testDAG
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/L0"
      responses:
        "200":
          description: ok
components:
  schemas:
    CycleA:
      type: object
      properties:
        name:
          type: string
        b:
          $ref: "#/components/schemas/CycleB"
    CycleB:
      type: object
      properties:
        code:
          type: integer
        a:
          $ref: "#/components/schemas/CycleA"
    L0:
      type: object
      properties:
        left: { $ref: "#/components/schemas/L1" }
        right: { $ref: "#/components/schemas/L1" }
    L1:
      type: object
      properties:
        left: { $ref: "#/components/schemas/L2" }
        right: { $ref: "#/components/schemas/L2" }
    L2:
      type: object
      properties:
        left: { $ref: "#/components/schemas/L3" }
        right: { $ref: "#/components/schemas/L3" }
    L3:
      type: object
      properties:
        left: { $ref: "#/components/schemas/L4" }
        right: { $ref: "#/components/schemas/L4" }
    L4:
      type: object
      properties:
        left: { $ref: "#/components/schemas/L5" }
        right: { $ref: "#/components/schemas/L5" }
    L5:
      type: object
      properties:
        left: { $ref: "#/components/schemas/L6" }
        right: { $ref: "#/components/schemas/L6" }
    L6:
      type: object
      properties:
        leaf: { type: string }
`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	endpoints, err := DiscoverEndpoints(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("DiscoverEndpoints: %v", err)
	}
	var cycleEp, dagEp *Endpoint
	for i := range endpoints {
		if endpoints[i].Path == "/cycle" {
			cycleEp = &endpoints[i]
		}
		if endpoints[i].Path == "/dag" {
			dagEp = &endpoints[i]
		}
	}
	if cycleEp == nil || cycleEp.RequestBody == nil {
		t.Fatalf("missing /cycle endpoint")
	}
	// Alias bomb example must be rejected, falling back cleanly to synthesized schema JSON.
	if strings.Contains(cycleEp.RequestBody.SampleJSON, `"c"`) {
		t.Fatalf("YAML alias bomb example should have been rejected, got:\n%s", cycleEp.RequestBody.SampleJSON)
	}
	if !strings.Contains(cycleEp.RequestBody.SampleJSON, `"name"`) {
		t.Fatalf("expected synthesized schema JSON for CycleA, got:\n%s", cycleEp.RequestBody.SampleJSON)
	}
	if dagEp == nil || dagEp.RequestBody == nil {
		t.Fatalf("missing /dag endpoint")
	}
	// Count total fields in DAG tree to verify node budget capped exponential blowup.
	var countFields func([]EndpointField) int
	countFields = func(fs []EndpointField) int {
		n := len(fs)
		for _, f := range fs {
			n += countFields(f.Children)
		}
		return n
	}
	if total := countFields(dagEp.RequestBody.Fields); total > openAPIMaxSchemaNodes {
		t.Fatalf("DAG schema expanded to %d fields, exceeding budget %d", total, openAPIMaxSchemaNodes)
	}
}

func TestDiscoverOpenAPILineAndUTF16ColumnAccuracy(t *testing.T) {
	root := t.TempDir()

	yamlSpec := strings.Join([]string{
		"openapi: 3.0.3",
		"info:",
		"  title: Location API",
		"  version: 1.0.0",
		"paths:",
		"  /alpha:",
		"    get:",
		"      operationId: getAlpha",
		"      summary: Fetch alpha",
		"    post:",
		"      operationId: createAlpha",
		"      summary: Create alpha",
	}, "\n") + "\n"
	writeTestFile(t, root, "specs/api.yaml", yamlSpec)

	// Minified single-line JSON with CJK + supplementary emoji (2 UTF-16 units) before subsequent operations.
	compactJSON := `{"openapi":"3.0.3","info":{"title":"Compact","version":"1.0"},"paths":{"/first":{"post":{"summary":"新增数据🚀"}},"/second":{"get":{"summary":"查询详情"}},"/third":{"delete":{"summary":"删除"}}}}`
	writeTestFile(t, root, "specs/compact.json", compactJSON)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatalf("OpenFolder: %v", err)
	}
	endpoints, err := DiscoverEndpoints(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("DiscoverEndpoints: %v", err)
	}

	find := func(file, method, route string) *Endpoint {
		for i := range endpoints {
			ep := &endpoints[i]
			if ep.File == file && ep.Method == method && ep.Path == route {
				return ep
			}
		}
		return nil
	}

	getAlpha := find("specs/api.yaml", "GET", "/alpha")
	if getAlpha == nil || getAlpha.Line != 6 || getAlpha.Column != 4 {
		t.Fatalf("GET /alpha = %+v, want Line=6 Column=4", getAlpha)
	}
	postAlpha := find("specs/api.yaml", "POST", "/alpha")
	if postAlpha == nil || postAlpha.Line != 9 || postAlpha.Column != 4 {
		t.Fatalf("POST /alpha = %+v, want Line=9 Column=4", postAlpha)
	}

	firstJSON := find("specs/compact.json", "POST", "/first")
	secondJSON := find("specs/compact.json", "GET", "/second")
	thirdJSON := find("specs/compact.json", "DELETE", "/third")
	if firstJSON == nil || secondJSON == nil || thirdJSON == nil {
		t.Fatalf("missing minified OpenAPI JSON endpoints: %+v", endpoints)
	}
	wantFirstCol := UTF16Len(compactJSON[:strings.Index(compactJSON, `"post"`)])
	wantSecondCol := UTF16Len(compactJSON[:strings.Index(compactJSON, `"get"`)])
	wantThirdCol := UTF16Len(compactJSON[:strings.Index(compactJSON, `"delete"`)])
	if firstJSON.Line != 0 || firstJSON.Column != wantFirstCol {
		t.Fatalf("POST /first = line %d col %d, want line 0 col %d", firstJSON.Line, firstJSON.Column, wantFirstCol)
	}
	if secondJSON.Line != 0 || secondJSON.Column != wantSecondCol {
		t.Fatalf("GET /second = line %d col %d, want line 0 col %d", secondJSON.Line, secondJSON.Column, wantSecondCol)
	}
	if thirdJSON.Line != 0 || thirdJSON.Column != wantThirdCol {
		t.Fatalf("DELETE /third = line %d col %d, want line 0 col %d", thirdJSON.Line, thirdJSON.Column, wantThirdCol)
	}
}
