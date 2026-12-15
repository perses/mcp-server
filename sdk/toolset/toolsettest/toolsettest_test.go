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

package toolsettest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/perses/pkg/client/perseshttp"
)

type countInput struct {
	Path string `json:"path"`
}

// echoToolset is a toolset with a tool that returns the answer of the datasource proxy for a path.
func echoToolset() *toolset.Toolset {
	return &toolset.Toolset{
		Name:        "echo",
		Kind:        "EchoDatasource",
		DisplayName: "Echo",
		Parse: func(ref toolset.Ref, pluginSpec json.RawMessage) (any, error) {
			var spec struct {
				Prefix string `json:"prefix"`
			}
			if err := json.Unmarshal(pluginSpec, &spec); err != nil {
				return nil, err
			}
			if spec.Prefix == "" {
				return nil, toolset.DirectURLError(ref)
			}
			return spec.Prefix, nil
		},
		Tools: []toolset.Tool{toolset.NewTool(&mcp.Tool{
			Name:        "perses_get_echo",
			Description: "Get a path of an echo datasource.",
			Annotations: toolset.ReadOnlyAnnotations("Gets a path"),
			InputSchema: &jsonschema.Schema{
				Type:                 "object",
				Properties:           map[string]*jsonschema.Schema{"path": {Type: "string"}},
				AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
			},
		}, func(ctx context.Context, env toolset.Env, input countInput) (any, error) {
			datasource, err := env.Datasource(ctx)
			if err != nil {
				return nil, err
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, datasource.URL(input.Path).String(), nil)
			if err != nil {
				return nil, err
			}
			resp, err := datasource.HTTPClient().Do(req)
			if err != nil {
				return nil, err
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"datasource": datasource.Ref(), "prefix": datasource.Settings(), "body": string(body), "at": env.Now(),
			}, nil
		})},
		Instructions: func(registered func(string) bool) []string {
			if !registered("perses_get_echo") {
				return nil
			}
			return []string{"Find the datasource with `perses_list_global_datasources`, then call `perses_get_echo`."}
		},
	}
}

func TestPersesServesTheDatasourcesAndForwardsTheOtherRequests(t *testing.T) {
	perses := &Perses{
		Datasources: []Datasource{
			{Name: "a", Kind: "EchoDatasource", Default: true, PluginSpec: map[string]any{"prefix": "x"}},
			{Name: "b", Project: "demo", Kind: "EchoDatasource"},
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "forwarded")
		}),
	}
	client := NewClient(t, perses)
	globals, err := client.GlobalDatasource().List("")
	if err != nil || len(globals) != 1 || globals[0].Metadata.Name != "a" || !globals[0].Spec.Default || globals[0].Spec.Plugin.Kind != "EchoDatasource" {
		t.Fatalf("global datasources = %+v, %v", globals, err)
	}
	project, err := client.Datasource("demo").Get("b")
	if err != nil || project.Metadata.Name != "b" || project.Metadata.Project != "demo" {
		t.Fatalf("project datasource = %+v, %v", project, err)
	}
	if _, err = client.GlobalDatasource().Get("b"); err == nil {
		t.Error("missing datasource found")
	}
	if list, listErr := client.Datasource("other").List(""); listErr != nil || len(list) != 0 {
		t.Errorf("datasources of another project = %+v, %v", list, listErr)
	}

	rest := client.RESTClient()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rest.BaseURL.String()+"/proxy/globaldatasources/a/x", strings.NewReader("q=1"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", Authorization)
	resp, err := rest.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "forwarded" {
		t.Errorf("forwarded answer = %s", body)
	}
	want := Request{Method: http.MethodPost, Path: "/proxy/globaldatasources/a/x", Body: "q=1", ContentType: "application/x-www-form-urlencoded", Authorization: Authorization}
	if received := perses.Received(); len(received) != 5 || received[4] != want || received[0].Authorization != Authorization {
		t.Errorf("received = %+v", received)
	}
	if perses.Count(http.MethodGet, "/api/v1/globaldatasources") != 1 || perses.Count(http.MethodGet, "/api/v1/globaldatasources/b") != 1 {
		t.Errorf("counts are wrong: %+v", perses.Received())
	}

	_, err = NewClient(t, &Perses{Datasources: perses.Datasources, ForbidGlobalList: true}).GlobalDatasource().List("")
	var reqErr *perseshttp.RequestError
	if !errors.As(err, &reqErr) || reqErr.StatusCode != http.StatusForbidden {
		t.Errorf("forbidden global list error = %v", err)
	}
}

func TestPersesWithoutHandlerAnswers404(t *testing.T) {
	perses := &Perses{}
	rest := NewClient(t, perses).RESTClient()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rest.BaseURL.String()+"/proxy/globaldatasources/a", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := rest.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || perses.Count(http.MethodGet, "/proxy/globaldatasources/a") != 1 {
		t.Errorf("status = %s, requests = %v", resp.Status, perses.Received())
	}
}

func TestConnectAndCallTool(t *testing.T) {
	perses := &Perses{
		Datasources: []Datasource{{Name: "a", Kind: "EchoDatasource", Default: true, PluginSpec: map[string]any{"prefix": "x"}}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "proxied")
		}),
	}
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	session := Connect(t, echoToolset(), NewClient(t, perses), WithRuntime(toolruntime.WithClock(func() time.Time { return now })))
	result, text := CallTool(t, session, "perses_get_echo", map[string]any{"path": "hello"})
	wantText := `{"at":"2026-01-02T12:00:00Z","body":"proxied","datasource":{"name":"a"},"prefix":"x"}`
	if result.IsError || text != wantText {
		t.Errorf("result = %v, %s\nwant %s", result.IsError, text, wantText)
	}
	want := Request{Method: http.MethodGet, Path: "/proxy/globaldatasources/a/hello", Authorization: Authorization}
	if received := perses.Received(); len(received) != 2 || received[1] != want {
		t.Errorf("received = %+v", received)
	}
	result, text = CallTool(t, session, "perses_get_echo", map[string]any{"datasource": map[string]any{"name": "missing"}})
	if !result.IsError || !strings.Contains(text, "global datasource 'missing'") {
		t.Errorf("missing datasource = %v, %s", result.IsError, text)
	}
}

func TestConnectWithClientOptionsAndMiddleware(t *testing.T) {
	perses := &Perses{
		Datasources: []Datasource{{Name: "a", Kind: "EchoDatasource", Default: true, PluginSpec: map[string]any{"prefix": "x"}}},
		Handler:     http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
	}
	options := &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}}
	options.Capabilities.AddExtension("io.example/test", map[string]any{})
	var mutex sync.Mutex
	var methods, extensions []string
	middleware := func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			mutex.Lock()
			methods = append(methods, method)
			if call, ok := req.(*mcp.CallToolRequest); ok && call.ClientCapabilities() != nil {
				for extension := range call.ClientCapabilities().Extensions {
					extensions = append(extensions, extension)
				}
			}
			mutex.Unlock()
			return next(ctx, method, req)
		}
	}
	session := Connect(t, echoToolset(), NewClient(t, perses), WithClientOptions(options), WithReceivingMiddleware(middleware))
	if result, text := CallTool(t, session, "perses_get_echo", nil); result.IsError {
		t.Fatal(text)
	}
	mutex.Lock()
	defer mutex.Unlock()
	if !slices.Contains(methods, "tools/call") {
		t.Errorf("methods received by the middleware = %v", methods)
	}
	if !slices.Equal(extensions, []string{"io.example/test"}) {
		t.Errorf("extensions of the client = %v", extensions)
	}
}

func TestCheck(t *testing.T) {
	Check(t, echoToolset())

	bad := echoToolset()
	tool := *bad.Tools[0].Definition
	tool.Name = "perses_get_other"
	tool.Description = strings.Repeat("x", MaxDescriptionLength+1)
	tool.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
	bad.Tools[0].Definition = &tool
	bad.Instructions = func(func(string) bool) []string {
		return []string{"Call `perses_get_echo`, then `perses_list_global_datasources`."}
	}
	problems := check(bad)
	for _, want := range []string{
		"tool perses_get_other: the name must start with perses_ and contain echo",
		"tool perses_get_other: the annotations must be read-only and not destructive",
		"tool perses_get_other: the description has 1501 characters",
		"the instructions mention perses_get_echo, which is not a tool of the toolset",
		"the instructions mention perses_get_echo when no tool is registered",
	} {
		if !slices.ContainsFunc(problems, func(problem string) bool { return strings.HasPrefix(problem, want) }) {
			t.Errorf("problems %q, want %q", problems, want)
		}
	}
	if len(problems) != 5 {
		t.Errorf("%d problems, want 5: %q", len(problems), problems)
	}

	bad.Kind = ""
	if problems = check(bad); len(problems) != 1 || !strings.Contains(problems[0], "binding the toolset: toolset echo: no kind") {
		t.Errorf("problems of an invalid toolset = %q", problems)
	}

	open := echoToolset()
	openTool := *open.Tools[0].Definition
	openTool.InputSchema = &jsonschema.Schema{Type: "object"}
	open.Tools[0].Definition = &openTool
	if problems = check(open); len(problems) != 1 || !strings.Contains(problems[0], "tool perses_get_echo: the input schema must reject the unknown properties") {
		t.Errorf("problems of an open input schema = %q", problems)
	}

	hyphen := echoToolset()
	hyphen.Name = "echo-logs"
	hyphenTool := *hyphen.Tools[0].Definition
	hyphenTool.Name = "perses_get_echo-logs"
	hyphen.Tools[0].Definition = &hyphenTool
	hyphen.Instructions = func(func(string) bool) []string { return []string{"Call `perses_get_echo-logs-other`."} }
	if problems = check(hyphen); len(problems) != 2 || !strings.Contains(problems[0], "mention perses_get_echo-logs-other") {
		t.Errorf("problems of a toolset name with a hyphen = %q", problems)
	}
}

func TestCheckRejectsOutputSchemasAtBinding(t *testing.T) {
	for name, schema := range map[string]*jsonschema.Schema{
		"valid":   {Type: "object"},
		"invalid": {Ref: "#/$defs/missing"},
	} {
		ts := echoToolset()
		ts.Tools[0].Definition.OutputSchema = schema
		problems := check(ts)
		if len(problems) != 1 || !strings.Contains(problems[0], "toolset echo: tool perses_get_echo: output schemas are not supported") {
			t.Errorf("%s output schema: expected a binding error, got %q", name, problems)
		}
	}
}
