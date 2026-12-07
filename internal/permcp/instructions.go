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
	"fmt"
	"strings"

	"github.com/perses/common/set"

	"github.com/perses/mcp-server/pkg/tools"
	"github.com/perses/mcp-server/pkg/tools/dashboard"
	"github.com/perses/mcp-server/pkg/tools/datasource"
	"github.com/perses/mcp-server/pkg/tools/globaldatasource"
	"github.com/perses/mcp-server/pkg/tools/panels"
	"github.com/perses/mcp-server/sdk/toolset"
)

// buildInstructions returns the server instructions sent to every client on initialize: what Perses is and how to
// answer questions about monitored systems. They only mention the registered tools. They describe the order and the
// choice of the tools: what a tool does and its parameters are in its description.
//
// The steps about the monitored systems are the steps of the datasource toolsets, framed by the steps of the server:
// the choice of the datasource first, the panels last. They are left out when no toolset has steps. The toolsets may
// mention the raw datasource proxy tools (toolset.GlobalDatasourceProxyToolName, ...) when they are registered.
func buildInstructions(toolsets []*toolset.Toolset, registered []*tools.Tool) string {
	names := set.New[string]()
	for _, tool := range registered {
		names.Add(tool.MCPTool.Name)
	}
	// code returns the registered tools among toolNames, formatted as code.
	code := func(toolNames ...string) []string {
		var available []string
		for _, name := range toolNames {
			if names.Contains(name) {
				available = append(available, "`"+name+"`")
			}
		}
		return available
	}

	var b strings.Builder
	b.WriteString("Perses is an open-source observability dashboard tool. " +
		"This server gives access to Perses resources.\n")

	var toolsetSteps []string
	for _, ts := range toolsets {
		if ts.Instructions != nil {
			toolsetSteps = append(toolsetSteps, ts.Instructions(names.Contains)...)
		}
	}
	if len(toolsetSteps) == 0 {
		return b.String()
	}

	datasourceStep := "Datasource: use the same `datasource` for discovery and queries"
	if listTools := code(globaldatasource.ListToolName, datasource.ListToolName); len(listTools) > 0 {
		datasourceStep += "; find the other datasources with " + strings.Join(listTools, " and ")
	}
	datasourceStep += "."

	steps := append([]string{datasourceStep}, toolsetSteps...)
	if names.Contains(panels.RenderPanelsToolName) {
		steps = append(steps, fmt.Sprintf("When a chart or a table helps the user, show the data with `%s`: it "+
			"returns statistics of the series, and clients that support MCP Apps display the panels.",
			panels.RenderPanelsToolName))
	}
	b.WriteString("\nTo answer questions about monitored systems (metrics):\n")
	for i, step := range steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, step)
	}

	if dashboards := code(dashboard.ListToolName, dashboard.GetToolName); len(dashboards) > 0 {
		fmt.Fprintf(&b, "\nThe panels of existing dashboards (%s) show which metrics and queries matter for a system.\n",
			strings.Join(dashboards, ", "))
	}
	return b.String()
}
