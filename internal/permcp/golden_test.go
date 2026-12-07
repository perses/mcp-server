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
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	apiclient "github.com/perses/perses/pkg/client/api"
	"github.com/perses/perses/pkg/client/perseshttp"
	"github.com/perses/spec/go/common"

	"github.com/perses/mcp-server/pkg/mcpapp"
)

const goldenTestPanelsView = "<html>test view</html>"

// goldenSurface is what an MCP client sees of the server: tools/list, resources/list and resources/templates/list.
type goldenSurface struct {
	Tools             []*mcp.Tool             `json:"tools"`
	Resources         []*mcp.Resource         `json:"resources"`
	ResourceTemplates []*mcp.ResourceTemplate `json:"resourceTemplates"`
}

// connectGoldenClient builds the server as New does, and connects a client to it, declaring MCP Apps when mcpApps is
// true.
func connectGoldenClient(t *testing.T, cfg Config, mcpApps bool) *mcp.ClientSession {
	t.Helper()
	client := apiclient.NewWithClient(&perseshttp.RESTClient{BaseURL: common.MustParseURL("http://127.0.0.1:1")})
	mcpServer, _, err := newMCPServer(cfg, client, datasourceToolsets(), goldenTestPanelsView)
	if err != nil {
		t.Fatal(err)
	}

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := mcpServer.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatalf("connecting the server: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	options := &mcp.ClientOptions{}
	if mcpApps {
		options.Capabilities = &mcp.ClientCapabilities{}
		options.Capabilities.AddExtension(mcpapp.ExtensionID, map[string]any{"mimeTypes": []any{mcpapp.ResourceMIMEType}})
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client"}, options).Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatalf("connecting the client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func listGoldenSurface(t *testing.T, session *mcp.ClientSession) goldenSurface {
	t.Helper()
	surface := goldenSurface{Tools: []*mcp.Tool{}, Resources: []*mcp.Resource{}, ResourceTemplates: []*mcp.ResourceTemplate{}}
	for tool, err := range session.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatalf("listing the tools: %v", err)
		}
		surface.Tools = append(surface.Tools, tool)
	}
	for resource, err := range session.Resources(t.Context(), nil) {
		if err != nil {
			t.Fatalf("listing the resources: %v", err)
		}
		surface.Resources = append(surface.Resources, resource)
	}
	for template, err := range session.ResourceTemplates(t.Context(), nil) {
		if err != nil {
			t.Fatalf("listing the resource templates: %v", err)
		}
		surface.ResourceTemplates = append(surface.ResourceTemplates, template)
	}
	slices.SortFunc(surface.Tools, func(a, b *mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(surface.Resources, func(a, b *mcp.Resource) int { return strings.Compare(a.URI, b.URI) })
	slices.SortFunc(surface.ResourceTemplates, func(a, b *mcp.ResourceTemplate) int {
		return strings.Compare(a.URITemplate, b.URITemplate)
	})
	return surface
}

func marshalGolden(t *testing.T, value any) []byte {
	t.Helper()
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		t.Fatalf("encoding the golden content: %v", err)
	}
	return buf.Bytes()
}

// checkGolden compares got with the golden file, which is written first with -update.
func checkGolden(t *testing.T, golden string, got []byte) {
	t.Helper()
	golden = filepath.Clean(golden)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(golden), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("reading the golden file (run with -update to create it): %v", err)
	}
	if bytes.Equal(got, want) {
		return
	}
	gotLines := strings.Split(string(got), "\n")
	wantLines := strings.Split(string(want), "\n")
	for i := range max(len(gotLines), len(wantLines)) {
		var gotLine, wantLine string
		if i < len(gotLines) {
			gotLine = gotLines[i]
		}
		if i < len(wantLines) {
			wantLine = wantLines[i]
		}
		if gotLine != wantLine || i >= len(gotLines) || i >= len(wantLines) {
			t.Errorf("%s differs at line %d (run with -update to update it):\n got: %q\nwant: %q", golden, i+1, gotLine, wantLine)
			return
		}
	}
}

// TestGolden snapshots the full MCP surface of the server, as listed by a client declaring MCP Apps. Run
// `go test ./internal/permcp -run TestGolden -update` to update it.
func TestGolden(t *testing.T) {
	cfg := Config{}
	if err := cfg.Verify(); err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	session := connectGoldenClient(t, cfg, true)
	checkGolden(t, filepath.Join("testdata", "golden", "default.tools-mcp-apps.json"), marshalGolden(t, listGoldenSurface(t, session)))
}

// TestSurface checks the tools listed for each configuration, and that a client without MCP Apps sees the same surface
// minus the MCP Apps only tool.
func TestSurface(t *testing.T) {
	const appOnlyTool = "perses_query_prometheus_data"
	tests := []struct {
		name  string
		cfg   Config
		tools []string // nil when not checked: the full list is in the golden file.
	}{
		{name: "default", cfg: Config{}},
		{
			name: "read-only",
			cfg:  Config{ReadOnly: true},
			tools: []string{
				"perses_get_dashboard_by_name", "perses_get_ephemeral_dashboard_by_name",
				"perses_get_global_datasource_by_name", "perses_get_global_role_binding_by_name",
				"perses_get_global_role_by_name", "perses_get_global_variable_by_name", "perses_get_plugin_schema",
				"perses_get_project_by_name", "perses_get_project_datasource_by_name",
				"perses_get_project_role_binding_by_name", "perses_get_project_role_by_name",
				"perses_get_project_variable_by_name", "perses_get_prometheus_metric_metadata", "perses_list_dashboards",
				"perses_list_ephemeral_dashboards", "perses_list_global_datasources", "perses_list_global_role_bindings",
				"perses_list_global_roles", "perses_list_global_variables", "perses_list_loki_label_names",
				"perses_list_loki_label_values", "perses_list_plugin_schemas", "perses_list_plugins",
				"perses_list_project_datasources", "perses_list_project_role_bindings", "perses_list_project_roles",
				"perses_list_project_variables", "perses_list_projects", "perses_list_prometheus_label_names",
				"perses_list_prometheus_label_values", "perses_list_prometheus_metric_names", "perses_migrate_dashboard",
				"perses_query_global_datasource", "perses_query_project_datasource", "perses_query_prometheus",
				"perses_render_panels", "perses_top_loki_streams", "perses_validate_dashboard", "perses_validate_variable",
			},
		},
		{
			name: "prometheus-loki",
			cfg:  Config{Resources: "prometheus,loki"},
			tools: []string{
				"perses_get_prometheus_metric_metadata", "perses_list_loki_label_names", "perses_list_loki_label_values",
				"perses_list_prometheus_label_names", "perses_list_prometheus_label_values",
				"perses_list_prometheus_metric_names", "perses_query_prometheus", "perses_render_panels",
				"perses_top_loki_streams",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg
			if err := cfg.Verify(); err != nil {
				t.Fatalf("Verify() error = %v", err)
			}
			surface := listGoldenSurface(t, connectGoldenClient(t, cfg, false))
			appsSurface := listGoldenSurface(t, connectGoldenClient(t, cfg, true))

			if tt.tools != nil {
				var names []string
				for _, tool := range surface.Tools {
					names = append(names, tool.Name)
				}
				if !slices.Equal(names, tt.tools) {
					t.Errorf("tools = %v, want %v", names, tt.tools)
				}
			}

			if !slices.ContainsFunc(appsSurface.Tools, func(tool *mcp.Tool) bool { return tool.Name == appOnlyTool }) {
				t.Fatalf("%s is not listed for a client declaring MCP Apps", appOnlyTool)
			}
			appsSurface.Tools = slices.DeleteFunc(appsSurface.Tools, func(tool *mcp.Tool) bool { return tool.Name == appOnlyTool })
			if got, want := marshalGolden(t, surface), marshalGolden(t, appsSurface); !bytes.Equal(got, want) {
				t.Errorf("the surface without MCP Apps differs from the surface with MCP Apps minus %s", appOnlyTool)
			}
		})
	}
}
