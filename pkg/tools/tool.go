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

package tools

import "github.com/modelcontextprotocol/go-sdk/mcp"

const (
	SchemaTypeObject  = "object"
	SchemaTypeString  = "string"
	SchemaTypeArray   = "array"
	SchemaTypeBoolean = "boolean"
)

const (
	ResourceName        = "name"
	PatternResourceName = "^[a-zA-Z0-9_.-]+$"
)

type Resource string

const (
	DashboardResource          Resource = "dashboard"
	EphemeralDashboardResource Resource = "ephemeraldashboard"
	DatasourceResource         Resource = "datasource"
	ProjectResource            Resource = "project"
	GlobalDatasourceResource   Resource = "globaldatasource"
	RoleResource               Resource = "role"
	GlobalRoleResource         Resource = "globalrole"
	RoleBindingResource        Resource = "rolebinding"
	GlobalRoleBindingResource  Resource = "globalrolebinding"
	VariableResource           Resource = "variable"
	GlobalVariableResource     Resource = "globalvariable"
	PluginResource             Resource = "plugin"
	MigrateResource            Resource = "migrate"
	SchemaResource             Resource = "schema"
	ValidateResource           Resource = "validate"
)

// CoreResources are the resources of the tools of the server. The datasource toolsets add theirs (e.g. prometheus,
// loki): their names.
var CoreResources = []Resource{
	DashboardResource,
	EphemeralDashboardResource,
	DatasourceResource,
	ProjectResource,
	GlobalDatasourceResource,
	RoleResource,
	GlobalRoleResource,
	RoleBindingResource,
	GlobalRoleBindingResource,
	VariableResource,
	GlobalVariableResource,
	PluginResource,
	MigrateResource,
	SchemaResource,
	ValidateResource,
}

// Tool represents an MCP tool with metadata about write access requirements
type Tool struct {
	MCPTool     *mcp.Tool
	IsWriteTool bool
	// ResourceType identifies which toolset this tool belongs to (e.g., "dashboard", "project", "globaldatasource")
	ResourceType Resource
	// RegisterWith registers this tool with the given MCP server
	// This function encapsulates the typed handler registration
	RegisterWith func(server *mcp.Server)
}
