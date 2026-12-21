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

// Package toolset is the contract between the Perses MCP server and the datasource plugins that provide MCP tools.
//
// A plugin describes its tools in a Toolset. The server registers them: it adds the datasource argument to every tool,
// resolves the datasource (the one named by the argument, else the default one), and gives the handlers an HTTP client
// for the Perses proxy of the datasource. The client adds the Perses credentials, so that the handlers don't handle
// them, and the Perses permissions apply to their requests.
//
// The contract is for the plugins of github.com/perses/plugins, which are compiled into the server and trusted as the
// server code is. The untrusted input is the arguments of the MCP client. See the README of the module.
package toolset

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	segmentiojson "github.com/segmentio/encoding/json"
)

// DatasourceArgument is the name of the argument that selects the datasource. The server adds it to the input schema
// of every tool, and removes it from the arguments passed to the handlers.
const DatasourceArgument = "datasource"

// The tools of the server that query a datasource through its raw proxy. The instructions of a toolset may mention them
// when they are registered, e.g. to prefer the tools of the toolset.
const (
	GlobalDatasourceProxyToolName  = "perses_query_global_datasource"
	ProjectDatasourceProxyToolName = "perses_query_project_datasource"
)

// Ref identifies a datasource. Project is empty for a global datasource.
type Ref struct {
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
}

func (r Ref) String() string {
	if r.Project == "" {
		return fmt.Sprintf("global datasource '%s'", r.Name)
	}
	return fmt.Sprintf("datasource '%s' of project '%s'", r.Name, r.Project)
}

// Toolset is the set of tools that a plugin provides for its datasources.
type Toolset struct {
	// Name is the resource name of the toolset, e.g. "prometheus": the value of the resources setting that enables
	// its tools. It must match ^[a-z0-9_-]+$.
	Name string
	// Kind is the plugin kind of the datasources that the tools query, e.g. "PrometheusDatasource".
	Kind string
	// DisplayName is the name of the datasource in descriptions and errors, e.g. "Prometheus".
	DisplayName string
	// Parse reads the plugin spec of a datasource of the kind and returns the settings that the tools apply, e.g. the
	// query parameters of the datasource. It returns an error when the tools can't use the datasource, e.g. when it has
	// no proxy (see DirectURLError). The settings are cached with the resolved datasource.
	Parse func(ref Ref, pluginSpec json.RawMessage) (any, error)
	// Tools are the tools of the toolset.
	Tools []Tool
	// Instructions returns the steps that the toolset adds to the server instructions, given the registered tools
	// (some tools may be left out, e.g. by the resources setting). It may be nil.
	Instructions func(registered func(tool string) bool) []string
}

// Tool is a tool of a toolset.
type Tool struct {
	// Definition is the MCP definition of the tool. InputSchema must be a closed *jsonschema.Schema object.
	// Declare arguments in Properties and Required, without datasource: the server adds it. Leave OutputSchema nil.
	Definition *mcp.Tool
	// Handler runs the tool.
	Handler Handler
}

// Handler runs a tool with its arguments, validated against its input schema, without the datasource argument.
// A returned error is sent to the client as a tool error.
type Handler func(ctx context.Context, env Env, args json.RawMessage) (*mcp.CallToolResult, error)

// Env is the environment of a tool call.
type Env interface {
	// Datasource resolves the datasource of the call: the one of the datasource argument, else the default one. It may
	// query Perses: check the input of the tool first. The datasource is resolved once per call.
	Datasource(ctx context.Context) (Datasource, error)
	// Now returns the current time. Tests replace it.
	Now() time.Time
}

// Datasource is a resolved datasource, queried through the Perses proxy.
type Datasource interface {
	// Ref identifies the datasource.
	Ref() Ref
	// Settings are the settings returned by the Parse function of the toolset. The value is cached with the
	// datasource and shared by the concurrent tool calls: treat it as read-only.
	Settings() any
	// HTTPClient returns a new HTTP client for the proxy of the datasource: it adds the Perses credentials, doesn't
	// follow redirects, fails with ErrResponseTooLarge on bodies larger than MaxBodyBytes and refuses the URLs outside
	// the proxy of the datasource. Its Transport may be wrapped.
	HTTPClient() *http.Client
	// URL returns the URL of a path of the datasource API through the proxy, e.g. URL("api/v1/labels"). The leading
	// slash is optional; URL("") is the proxy URL of the datasource.
	URL(path string) *url.URL
}

// NewTool returns a tool whose handler decodes the arguments into In, calls run and returns its output as compact
// JSON text (see JSONResult).
//
// The arguments are decoded as the go-sdk decodes the typed tool inputs: the property names match the JSON names of
// the fields case-sensitively, so that the handler sees the properties that the input schema validated, e.g. a "Query"
// argument (rejected by a closed schema anyway) is never decoded into a field named "query".
func NewTool[In any](tool *mcp.Tool, run func(ctx context.Context, env Env, input In) (any, error)) Tool {
	return Tool{
		Definition: tool,
		Handler: func(ctx context.Context, env Env, args json.RawMessage) (*mcp.CallToolResult, error) {
			var input In
			if len(args) > 0 {
				if err := decodeArguments(args, &input); err != nil {
					return nil, err
				}
			}
			output, err := run(ctx, env, input)
			if err != nil {
				return nil, err
			}
			result, err := JSONResult(output)
			if err != nil {
				return nil, fmt.Errorf("error marshalling the result: %w", err)
			}
			return result, nil
		},
	}
}

// decodeArguments decodes the arguments of a tool into input, matching the field names case-sensitively as the go-sdk
// does (encoding/json matches them case-insensitively).
func decodeArguments(args json.RawMessage, input any) error {
	decoder := segmentiojson.NewDecoder(bytes.NewReader(args))
	decoder.DontMatchCaseInsensitiveStructFields()
	return decoder.Decode(input)
}
