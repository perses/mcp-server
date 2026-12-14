// Copyright The Perses Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package toolruntime_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
)

var testNow = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func closedObject(properties map[string]*jsonschema.Schema, required ...string) *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "object", Properties: properties, Required: required,
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

// echoTool returns its arguments, the time and, unless offline is set, the datasource and the answer of its proxy.
func echoTool() toolset.Tool {
	return toolset.Tool{
		Definition: &mcp.Tool{
			Name:        "perses_echo_test",
			Description: "Echo.",
			Annotations: toolset.ReadOnlyAnnotations("Echoes"),
			InputSchema: closedObject(map[string]*jsonschema.Schema{
				"query":   {Type: "string", MinLength: new(1)},
				"limit":   {Type: "integer", Default: json.RawMessage("10")},
				"offline": {Type: "boolean"},
				"fail":    {Type: "boolean"},
			}, "query"),
		},
		Handler: func(ctx context.Context, env toolset.Env, args json.RawMessage) (*mcp.CallToolResult, error) {
			var input struct {
				Offline bool `json:"offline"`
				Fail    bool `json:"fail"`
			}
			if err := json.Unmarshal(args, &input); err != nil {
				return nil, err
			}
			if input.Fail {
				return nil, errors.New("the tool failed")
			}
			output := map[string]any{"args": args, "now": env.Now()}
			if !input.Offline {
				datasource, err := env.Datasource(ctx)
				if err != nil {
					return nil, err
				}
				// Resolved once per call.
				if again, againErr := env.Datasource(ctx); againErr != nil || again != datasource {
					return nil, errors.New("the datasource was resolved twice")
				}
				_, body, err := fetch(ctx, datasource, datasource.URL("api/echo").String())
				if err != nil {
					return nil, err
				}
				output["datasource"] = datasource.Ref()
				output["settings"] = datasource.Settings()
				output["body"] = body
			}
			return toolset.JSONResult(output)
		},
	}
}

func connect(t *testing.T, tools ...toolset.Tool) (*mcp.ClientSession, *toolsettest.Perses) {
	t.Helper()
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{
			{Name: "global", Kind: testKind, Default: true, PluginSpec: proxied},
			{Name: "local", Project: "demo", Kind: testKind, PluginSpec: proxied},
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("echo"))
		}),
	}
	session := toolsettest.Connect(t, newToolset(tools...), toolsettest.NewClient(t, perses), toolsettest.WithRuntime(toolruntime.WithClock(func() time.Time { return testNow })))
	return session, perses
}

func TestBindAddsTheDatasourceArgumentToACopy(t *testing.T) {
	tool := echoTool()
	original, err := json.Marshal(tool.Definition)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := toolruntime.New(nil).Bind(newToolset(tool))
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := json.Marshal(tool.Definition); string(after) != string(original) {
		t.Errorf("the tool of the toolset was modified: %s", after)
	}
	if len(bindings) != 1 || !bindings[0].ReadOnly || bindings[0].Tool == tool.Definition || bindings[0].Tool.Name != "perses_echo_test" {
		t.Fatalf("bindings = %+v", bindings)
	}
	schema := bindings[0].Tool.InputSchema.(*jsonschema.Schema)
	datasource, err := json.Marshal(schema.Properties[toolset.DatasourceArgument])
	if err != nil {
		t.Fatal(err)
	}
	name := `"type":"string","description":"Datasource name, e.g. \"test\".","minLength":1,"maxLength":75,"pattern":"^[a-zA-Z0-9_.-]+$","not":{"enum":[".",".."]}`
	project := `"type":"string","description":"Project of a project datasource. Omit for a global datasource.","minLength":1,"maxLength":75,"pattern":"^[a-zA-Z0-9_.-]+$","not":{"enum":[".",".."]}`
	want := `{"type":"object","properties":{"name":{` + name + `},"project":{` + project + `}},"description":"The Test ` +
		`datasource to query. Omit it (or omit name) to use the default Test datasource: the project's default when ` +
		`project is set, else the global default.","additionalProperties":false}`
	if string(datasource) != want {
		t.Errorf("datasource schema =\n%s\nwant\n%s", datasource, want)
	}
	if len(schema.Properties) != 5 || len(schema.Required) != 1 {
		t.Errorf("schema = %+v", schema)
	}
}

func TestBoundToolsResolveTheDatasourceAndStripTheArgument(t *testing.T) {
	session, perses := connect(t, echoTool())
	for _, tt := range []struct {
		args map[string]any
		want string
	}{
		{
			map[string]any{"query": "up"},
			`{"args":{"limit":10,"query":"up"},"body":"echo","datasource":{"name":"global"},"now":"2026-01-02T12:00:00Z","settings":{"Spec":` +
				`"{\"proxy\":{\"kind\":\"HTTPProxy\",\"spec\":{\"url\":\"http://test.invalid\"}}}"}}`,
		},
		{
			map[string]any{"query": "up", "limit": 2, "datasource": map[string]any{"name": "local", "project": "demo"}},
			`{"args":{"limit":2,"query":"up"},"body":"echo","datasource":{"name":"local","project":"demo"},"now":"2026-01-02T12:00:00Z","settings":{"Spec":` +
				`"{\"proxy\":{\"kind\":\"HTTPProxy\",\"spec\":{\"url\":\"http://test.invalid\"}}}"}}`,
		},
	} {
		result, text := toolsettest.CallTool(t, session, "perses_echo_test", tt.args)
		if result.IsError || text != tt.want {
			t.Errorf("echo(%v) = %v, %s\nwant %s", tt.args, result.IsError, text, tt.want)
		}
	}
	for _, path := range []string{
		"/api/v1/globaldatasources", "/proxy/globaldatasources/global/api/echo",
		"/api/v1/projects/demo/datasources/local", "/proxy/projects/demo/datasources/local/api/echo",
	} {
		if got := perses.Count(http.MethodGet, path); got != 1 {
			t.Errorf("%d requests to %s, want 1", got, path)
		}
	}
}

func TestBoundToolsResolveLazily(t *testing.T) {
	session, perses := connect(t, echoTool())
	result, text := toolsettest.CallTool(t, session, "perses_echo_test", map[string]any{
		"query": "up", "offline": true, "datasource": map[string]any{"name": "missing"},
	})
	if result.IsError || text != `{"args":{"limit":10,"offline":true,"query":"up"},"now":"2026-01-02T12:00:00Z"}` {
		t.Errorf("offline echo = %v, %s", result.IsError, text)
	}
	if requests := perses.Received(); len(requests) > 0 {
		t.Errorf("requests sent without Env.Datasource: %v", requests)
	}
	result, text = toolsettest.CallTool(t, session, "perses_echo_test", map[string]any{
		"query": "up", "datasource": map[string]any{"name": "missing"},
	})
	if !result.IsError || !strings.Contains(text, "error retrieving global datasource 'missing'") {
		t.Errorf("echo of a missing datasource = %v, %s", result.IsError, text)
	}
}

func TestBoundToolsRejectInvalidArgumentsWithoutRequest(t *testing.T) {
	session, perses := connect(t, echoTool())
	for _, args := range []map[string]any{
		{},
		{"query": ""},
		{"query": "up", "unknown": true},
		{"query": "up", "datasource": "global"},
		{"query": "up", "datasource": map[string]any{"name": ".."}},
		{"query": "up", "datasource": map[string]any{"name": "a/b"}},
		{"query": "up", "datasource": map[string]any{"project": ""}},
		{"query": "up", "datasource": map[string]any{"name": "global", "kind": "x"}},
	} {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "perses_echo_test", Arguments: args})
		if err == nil && !result.IsError {
			t.Errorf("invalid arguments %v accepted", args)
		}
	}
	if requests := perses.Received(); len(requests) > 0 {
		t.Errorf("requests sent for invalid arguments: %v", requests)
	}
}

func TestBoundToolsReturnErrorsAsToolErrors(t *testing.T) {
	nilResult := toolset.Tool{
		Definition: &mcp.Tool{Name: "perses_nil_test", InputSchema: closedObject(nil)},
		Handler:    func(context.Context, toolset.Env, json.RawMessage) (*mcp.CallToolResult, error) { return nil, nil },
	}
	session, _ := connect(t, echoTool(), nilResult)
	result, text := toolsettest.CallTool(t, session, "perses_echo_test", map[string]any{"query": "up", "fail": true})
	if !result.IsError || text != "the tool failed" {
		t.Errorf("failing tool = %v, %s", result.IsError, text)
	}
	result, text = toolsettest.CallTool(t, session, "perses_nil_test", nil)
	if !result.IsError || text != "the tool perses_nil_test returned no result" {
		t.Errorf("nil result = %v, %s", result.IsError, text)
	}
}

func TestBindRejectsInvalidToolsets(t *testing.T) {
	handler := echoTool().Handler
	tool := func(name string, schema any) toolset.Tool {
		return toolset.Tool{Definition: &mcp.Tool{Name: name, InputSchema: schema}, Handler: handler}
	}
	for _, tt := range []struct {
		name    string
		toolset *toolset.Toolset
		want    string
	}{
		{"nil", nil, "nil toolset"},
		{"no name", &toolset.Toolset{Kind: testKind, DisplayName: "Test", Parse: parseTest}, "toolset without name"},
		{"uppercase name", &toolset.Toolset{Name: "Test", Kind: testKind, DisplayName: "Test", Parse: parseTest}, "toolset Test: the name must match"},
		{"name with a comma", &toolset.Toolset{Name: "a,b", Kind: testKind, DisplayName: "Test", Parse: parseTest}, "toolset a,b: the name must match"},
		{"no kind", &toolset.Toolset{Name: "test", DisplayName: "Test", Parse: parseTest}, "toolset test: no kind"},
		{"no display name", &toolset.Toolset{Name: "test", Kind: testKind, Parse: parseTest}, "toolset test: no display name"},
		{"no parse", &toolset.Toolset{Name: "test", Kind: testKind, DisplayName: "Test"}, "toolset test: no Parse function"},
		{"no tool name", newToolset(tool("", closedObject(nil))), "toolset test: tool 0 has no name"},
		{"nil tool", newToolset(toolset.Tool{Handler: handler}), "toolset test: tool 0 has no name"},
		{"duplicate", newToolset(tool("perses_a_test", closedObject(nil)), tool("perses_a_test", closedObject(nil))), "duplicate tool perses_a_test"},
		{"no handler", newToolset(toolset.Tool{Definition: &mcp.Tool{Name: "perses_a_test", InputSchema: closedObject(nil)}}), "tool perses_a_test has no handler"},
		{"no schema", newToolset(tool("perses_a_test", nil)), "tool perses_a_test: no input schema"},
		{"nil map schema", newToolset(tool("perses_a_test", map[string]any(nil))), "tool perses_a_test: no input schema"},
		{"null schema", newToolset(tool("perses_a_test", json.RawMessage("null"))), "tool perses_a_test: no input schema"},
		{"not an object", newToolset(tool("perses_a_test", &jsonschema.Schema{Type: "string"})), `the input schema has type "string", want object`},
		{"open schema", newToolset(tool("perses_a_test", &jsonschema.Schema{Type: "object"})), "tool perses_a_test: the input schema must reject the unknown properties"},
		{
			"additional properties",
			newToolset(tool("perses_a_test", &jsonschema.Schema{Type: "object", AdditionalProperties: &jsonschema.Schema{Type: "string"}})),
			"tool perses_a_test: the input schema must reject the unknown properties",
		},
		{
			"open map schema",
			newToolset(tool("perses_a_test", map[string]any{"type": "object", "additionalProperties": true})),
			"tool perses_a_test: the input schema must reject the unknown properties",
		},
		{
			"max properties",
			newToolset(tool("perses_a_test", map[string]any{"type": "object", "additionalProperties": false, "maxProperties": 1})),
			"the input schema can't have minProperties or maxProperties",
		},
		{
			"min properties",
			newToolset(tool("perses_a_test", map[string]any{"type": "object", "additionalProperties": false, "minProperties": 1})),
			"the input schema can't have minProperties or maxProperties",
		},
		{
			"datasource property",
			newToolset(tool("perses_a_test", closedObject(map[string]*jsonschema.Schema{"datasource": {Type: "string"}}))),
			"the input schema has a datasource property",
		},
		{
			"invalid schema",
			newToolset(tool("perses_a_test", closedObject(map[string]*jsonschema.Schema{"a": {Type: "string", Pattern: "("}}))),
			"invalid input schema",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := toolruntime.New(nil).Bind(tt.toolset)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Bind() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestBindAcceptsAMapSchema(t *testing.T) {
	ts := newToolset(toolset.Tool{
		Definition: &mcp.Tool{Name: "perses_map_test", InputSchema: map[string]any{
			"type": "object", "properties": map[string]any{"a": map[string]any{"type": "string"}}, "additionalProperties": false,
		}},
		Handler: echoTool().Handler,
	})
	bindings, err := toolruntime.New(nil).Bind(ts)
	if err != nil {
		t.Fatal(err)
	}
	if schema := bindings[0].Tool.InputSchema.(*jsonschema.Schema); schema.Properties["a"] == nil || schema.Properties["datasource"] == nil {
		t.Errorf("schema = %+v", schema)
	}
	if bindings[0].ReadOnly {
		t.Error("a tool without annotations is read-only")
	}
}

func TestBindRejectsConstraintsOnTheExtendedObject(t *testing.T) {
	for _, tt := range []struct {
		name, constraint, want string
	}{
		{"composed property count", `"allOf":[{"maxProperties":1}]`, "allOf[0]"},
		{"closed branch", `"oneOf":[{"properties":{"query":{"type":"string"}},"additionalProperties":false}]`, "oneOf[0]"},
		{"branch property names", `"anyOf":[{"propertyNames":{"enum":["query"]}}]`, "anyOf[0]"},
		{"branch reference", `"$defs":{"args":{"maxProperties":1}},"allOf":[{"$ref":"#/$defs/args"}]`, "allOf[0]"},
		{"reserved requirement", `"oneOf":[{"required":["datasource"]}]`, "datasource"},
		{"undeclared requirement", `"oneOf":[{"required":["trace_id"]}]`, "trace_id"},
		{"root property names", `"propertyNames":{"enum":["query"]}`, "propertyNames"},
		{"root pattern properties", `"patternProperties":{".*":{"type":"string"}}`, "patternProperties"},
		{"root reference", `"$defs":{"args":{"maxProperties":1}},"$ref":"#/$defs/args"`, "$ref"},
		{"root condition", `"if":{"required":["query"]},"then":{"maxProperties":1}`, "if"},
		{"root negation", `"not":{"minProperties":2}`, "not"},
		{"root constant", `"const":{"query":"up"}`, "const"},
		{"root dependent schema", `"dependentSchemas":{"query":{"maxProperties":1}}`, "dependentSchemas"},
		{"root reserved requirement", `"required":["datasource"]`, "datasource"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tool := echoTool()
			tool.Definition.InputSchema = json.RawMessage(`{
				"type":"object","properties":{"query":{"type":"string"}},
				"additionalProperties":false,` + tt.constraint + `}`)
			_, err := toolruntime.New(nil).Bind(newToolset(tool))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Bind() error = %v, want an error mentioning %q", err, tt.want)
			}
		})
	}
}

func TestBoundToolsAllowRequiredOnlyComposition(t *testing.T) {
	tool := echoTool()
	tool.Definition.InputSchema = &jsonschema.Schema{
		Type: "object",
		Defs: map[string]*jsonschema.Schema{
			"selector": {Type: "string"},
		},
		Properties: map[string]*jsonschema.Schema{
			"query": {AnyOf: []*jsonschema.Schema{
				{Ref: "#/$defs/selector"},
				{Type: "array", Items: &jsonschema.Schema{Type: "string"}},
			}},
			"trace_id": {Type: "string"},
		},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
		OneOf: []*jsonschema.Schema{
			{Required: []string{"query"}, Description: "Search by expression."},
			{Required: []string{"trace_id"}},
		},
	}
	calls := 0
	tool.Handler = func(_ context.Context, _ toolset.Env, args json.RawMessage) (*mcp.CallToolResult, error) {
		calls++
		if strings.Contains(string(args), "datasource") {
			t.Errorf("handler received datasource: %s", args)
		}
		return toolset.JSONResult(args)
	}
	toolsettest.Check(t, newToolset(tool))
	session, _ := connect(t, tool)
	for _, selector := range []map[string]any{nil, {"name": "global"}} {
		for _, tt := range []struct {
			args  map[string]any
			valid bool
		}{
			{map[string]any{"query": "up"}, true},
			{map[string]any{"query": []string{"up", "down"}}, true},
			{map[string]any{"trace_id": "abc"}, true},
			{map[string]any{}, false},
			{map[string]any{"query": "up", "trace_id": "abc"}, false},
			{map[string]any{"query": 42}, false},
			{map[string]any{"query": "up", "unknown": true}, false},
		} {
			if selector != nil {
				tt.args["datasource"] = selector
			}
			before := calls
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Definition.Name, Arguments: tt.args})
			if valid := err == nil && !result.IsError; valid != tt.valid {
				t.Errorf("CallTool(%v) = %v, %v; want valid=%v", tt.args, result, err, tt.valid)
			}
			if called := calls > before; called != tt.valid {
				t.Errorf("CallTool(%v) called handler=%v, want %v", tt.args, called, tt.valid)
			}
		}
	}
}
