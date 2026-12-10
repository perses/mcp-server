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
	"github.com/perses/mcp-server/pkg/tools"
	lokimcp "github.com/perses/mcp-server/pkg/tools/loki/mcptools"
	prommcp "github.com/perses/mcp-server/pkg/tools/prometheus/mcptools"
	"github.com/perses/mcp-server/sdk/toolset"
)

// datasourceToolsets returns the toolsets of the datasource plugins served by the server. Their names are resources
// of the resources setting, and their tools and instructions follow this order.
func datasourceToolsets() []*toolset.Toolset {
	return []*toolset.Toolset{prommcp.Toolset(), lokimcp.Toolset()}
}

// validResources returns the resources of the resources setting: the core resources, then the datasource toolsets.
func validResources() []tools.Resource {
	toolsets := datasourceToolsets()
	resources := make([]tools.Resource, 0, len(tools.CoreResources)+len(toolsets))
	resources = append(resources, tools.CoreResources...)
	for _, ts := range toolsets {
		resources = append(resources, tools.Resource(ts.Name))
	}
	return resources
}
