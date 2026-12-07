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

package permcp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	apiclient "github.com/perses/perses/pkg/client/api"
	"github.com/perses/perses/pkg/client/perseshttp"
	"github.com/perses/spec/go/common"

	"github.com/perses/mcp-server/pkg/tools"
	"github.com/perses/mcp-server/pkg/tools/dashboard"
	"github.com/perses/mcp-server/pkg/tools/datasource"
	"github.com/perses/mcp-server/pkg/tools/globaldatasource"
	"github.com/perses/mcp-server/pkg/tools/panels"
	"github.com/perses/mcp-server/sdk/toolset"
)

// TestProxyToolNames checks the names of the raw datasource proxy tools that the toolsets may mention.
func TestProxyToolNames(t *testing.T) {
	if toolset.GlobalDatasourceProxyToolName != globaldatasource.QueryToolName {
		t.Errorf("toolset.GlobalDatasourceProxyToolName = %q, want %q", toolset.GlobalDatasourceProxyToolName, globaldatasource.QueryToolName)
	}
	if toolset.ProjectDatasourceProxyToolName != datasource.QueryToolName {
		t.Errorf("toolset.ProjectDatasourceProxyToolName = %q, want %q", toolset.ProjectDatasourceProxyToolName, datasource.QueryToolName)
	}
}

func TestValidResources(t *testing.T) {
	want := []tools.Resource{
		"dashboard", "ephemeraldashboard", "datasource", "project", "globaldatasource", "role", "globalrole",
		"rolebinding", "globalrolebinding", "variable", "globalvariable", "plugin", "migrate", "schema", "validate",
		"prometheus", "loki",
	}
	if got := validResources(); !slices.Equal(got, want) {
		t.Errorf("validResources() = %v, want %v", got, want)
	}
}

func TestVerifyResources(t *testing.T) {
	for _, tt := range []struct {
		resources string
		want      []string
		wantErr   string
	}{
		{resources: " Prometheus, loki ,dashboard", want: []string{"prometheus", "loki", "dashboard"}},
		{
			resources: "prometheus,tempo,foo",
			wantErr: "invalid resource(s): tempo, foo. Valid resources are: dashboard, ephemeraldashboard, datasource, " +
				"project, globaldatasource, role, globalrole, rolebinding, globalrolebinding, variable, globalvariable, " +
				"plugin, migrate, schema, validate, prometheus, loki",
		},
	} {
		t.Run(tt.resources, func(t *testing.T) {
			cfg := Config{Resources: tt.resources}
			err := cfg.Verify()
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("Verify() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Verify() error = %v", err)
			}
			if !slices.Equal(cfg.AllowedResources, tt.want) {
				t.Errorf("AllowedResources = %v, want %v", cfg.AllowedResources, tt.want)
			}
		})
	}
}

// TestBuiltToolsHaveValidResources checks that every tool can be selected by the resources setting, and that the
// tool names are unique.
func TestBuiltToolsHaveValidResources(t *testing.T) {
	valid := validResources()
	names := map[string]bool{}
	for _, tool := range allTestTools(t) {
		if !slices.Contains(valid, tool.ResourceType) {
			t.Errorf("%s has the invalid resource %q", tool.MCPTool.Name, tool.ResourceType)
		}
		if names[tool.MCPTool.Name] {
			t.Errorf("duplicate tool %s", tool.MCPTool.Name)
		}
		names[tool.MCPTool.Name] = true
	}
}

// testToolset returns a toolset with a read-only and a write tool, and the given instructions.
func testToolset(instructions func(registered func(string) bool) []string) *toolset.Toolset {
	tool := func(name string, readOnly bool) toolset.Tool {
		return toolset.Tool{
			Definition: &mcp.Tool{
				Name:        name,
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly},
				InputSchema: &jsonschema.Schema{Type: "object", AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}}},
			},
			Handler: func(context.Context, toolset.Env, json.RawMessage) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			},
		}
	}
	return &toolset.Toolset{
		Name:         "test",
		Kind:         "TestDatasource",
		DisplayName:  "Test",
		Parse:        func(toolset.Ref, json.RawMessage) (any, error) { return nil, nil },
		Tools:        []toolset.Tool{tool("perses_read_test", true), tool("perses_write_test", false)},
		Instructions: instructions,
	}
}

func testClient() apiclient.ClientInterface {
	return apiclient.NewWithClient(&perseshttp.RESTClient{BaseURL: common.MustParseURL("http://127.0.0.1:1")})
}

func TestBuildToolsBindsTheToolsets(t *testing.T) {
	all, err := buildTools(testClient(), []*toolset.Toolset{testToolset(nil)}, "")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]*tools.Tool{}
	for _, tool := range all {
		if tool.ResourceType == "test" {
			found[tool.MCPTool.Name] = tool
		}
	}
	if len(found) != 2 {
		t.Fatalf("tools of the test resource = %v, want perses_read_test and perses_write_test", found)
	}
	if tool := found["perses_read_test"]; tool == nil || tool.IsWriteTool {
		t.Errorf("perses_read_test = %+v, want a read tool", tool)
	}
	if tool := found["perses_write_test"]; tool == nil || !tool.IsWriteTool {
		t.Errorf("perses_write_test = %+v, want a write tool", tool)
	}
	schema, ok := found["perses_read_test"].MCPTool.InputSchema.(*jsonschema.Schema)
	if !ok || schema.Properties[toolset.DatasourceArgument] == nil {
		t.Errorf("the input schema of perses_read_test has no datasource argument: %v", found["perses_read_test"].MCPTool.InputSchema)
	}
}

func TestBuildToolsRejectsAnInvalidToolset(t *testing.T) {
	invalid := testToolset(nil)
	invalid.Parse = nil
	_, err := buildTools(testClient(), []*toolset.Toolset{invalid}, "")
	if err == nil || !strings.Contains(err.Error(), "invalid datasource toolset: toolset test: no Parse function") {
		t.Errorf("buildTools() error = %v, want the invalid toolset", err)
	}
}

// TestBuildToolsRejectsNameCollisions checks that the toolsets are resources of their own and that the tool names are
// unique: New fails rather than registering one tool over another or selecting two toolsets with one resource.
func TestBuildToolsRejectsNameCollisions(t *testing.T) {
	renamed := func(name string) *toolset.Toolset {
		ts := testToolset(nil)
		ts.Name = name
		ts.Kind = "Other" + ts.Kind
		for i, tool := range ts.Tools {
			definition := *tool.Definition
			definition.Name += "_" + name
			ts.Tools[i].Definition = &definition
		}
		return ts
	}
	withTool := func(name string) *toolset.Toolset {
		ts := testToolset(nil)
		definition := *ts.Tools[0].Definition
		definition.Name = name
		ts.Tools[0].Definition = &definition
		return ts
	}
	// sameTools is another toolset with the tools of the test toolset.
	sameTools := renamed("other")
	sameTools.Tools = testToolset(nil).Tools
	for _, tt := range []struct {
		name     string
		toolsets []*toolset.Toolset
		view     string
		want     string
	}{
		{name: "core resource", toolsets: []*toolset.Toolset{renamed("dashboard")}, want: "invalid datasource toolset dashboard (kind OtherTestDatasource): dashboard is already the name of a resource"},
		{name: "other toolset", toolsets: []*toolset.Toolset{testToolset(nil), renamed("test")}, want: "invalid datasource toolset test (kind OtherTestDatasource): test is already the name of a resource"},
		{name: "toolsets", toolsets: []*toolset.Toolset{testToolset(nil), sameTools}, want: "duplicate tool perses_read_test (resource other)"},
		{name: "core tool", toolsets: []*toolset.Toolset{withTool(dashboard.ListToolName)}, want: "duplicate tool perses_list_dashboards (resource test)"},
		{name: "panels tool", toolsets: []*toolset.Toolset{withTool(panels.RenderPanelsToolName)}, view: testPanelsView, want: "duplicate tool perses_render_panels (resource prometheus)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := buildTools(testClient(), tt.toolsets, tt.view); err == nil || err.Error() != tt.want {
				t.Errorf("buildTools() error = %v, want %q", err, tt.want)
			}
		})
	}
	// New fails with the error.
	_, _, err := newMCPServer(Config{}, testClient(), []*toolset.Toolset{renamed("dashboard")}, "")
	if err == nil || !strings.Contains(err.Error(), "dashboard is already the name of a resource") {
		t.Errorf("newMCPServer() error = %v, want the name collision", err)
	}
}

// TestBuildInstructionsOfTheToolsets checks the frame of the steps of the toolsets.
func TestBuildInstructionsOfTheToolsets(t *testing.T) {
	registered := []*tools.Tool{
		{MCPTool: &mcp.Tool{Name: "perses_read_test"}},
		{MCPTool: &mcp.Tool{Name: globaldatasource.QueryToolName}},
	}
	withSteps := testToolset(func(registered func(string) bool) []string {
		if !registered("perses_read_test") {
			return nil
		}
		return []string{"Read with `perses_read_test`."}
	})

	if got := buildInstructions([]*toolset.Toolset{testToolset(nil)}, registered); strings.Contains(got, "monitored systems") {
		t.Errorf("instructions without toolset steps:\n%s", got)
	}
	if got := buildInstructions([]*toolset.Toolset{withSteps}, registered[1:]); strings.Contains(got, "monitored systems") {
		t.Errorf("instructions without the tool of the steps:\n%s", got)
	}
	want := "Perses is an open-source observability dashboard tool. This server gives access to Perses resources.\n\n" +
		"To answer questions about monitored systems (metrics):\n" +
		"1. Datasource: use the same `datasource` for discovery and queries.\n" +
		"2. Read with `perses_read_test`.\n" +
		"3. Read with `perses_read_test`.\n"
	if got := buildInstructions([]*toolset.Toolset{withSteps, testToolset(nil), withSteps}, registered); got != want {
		t.Errorf("instructions =\n%s\nwant\n%s", got, want)
	}
}
