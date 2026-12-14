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

// Package runtime runs the toolsets of the datasource plugins in the MCP server: it adds the datasource argument to
// their tools, resolves the datasources through the Perses API and gives the tools an HTTP client for the Perses proxy
// of the datasource, with the Perses credentials.
package toolruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/sdk/toolset"
	apiClient "github.com/perses/perses/pkg/client/api/v1"
)

// Option configures a Runtime.
type Option func(*Runtime)

// WithClock sets the clock of the tools (Env.Now) and of the datasource cache. Tests use it.
func WithClock(now func() time.Time) Option {
	return func(r *Runtime) { r.now = now }
}

// Runtime runs toolsets against a Perses API. It is safe for concurrent use.
type Runtime struct {
	client    apiClient.ClientInterface
	now       func() time.Time
	mutex     sync.Mutex
	resolvers map[resolverKey]*resolver
}

// resolverKey identifies the resolver of a toolset: the toolsets are compared by name and kind, as their functions
// can't be compared.
type resolverKey struct {
	name string
	kind string
}

// New returns a runtime that resolves the datasources with client and queries them through its Perses proxy, with
// its credentials.
func New(client apiClient.ClientInterface, opts ...Option) *Runtime {
	r := &Runtime{client: client, now: time.Now, resolvers: map[resolverKey]*resolver{}}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Binding is a tool of a toolset, ready to register on an MCP server.
type Binding struct {
	// Tool is the tool as listed by the server: a copy of the tool of the toolset, with the datasource argument.
	Tool *mcp.Tool
	// ReadOnly reports whether the tool is annotated as read-only.
	ReadOnly bool
	// Register adds the tool to a server.
	Register func(server *mcp.Server)
}

// Bind validates the toolset and returns its tools ready to register. The tools resolve their datasources with a
// resolver shared with Resolve.
//
// The runtime identifies a toolset by its Name and Kind: the toolsets with the same Name and Kind share one resolver and
// its cache of resolved datasources, and the Parse function of the first toolset bound or resolved is the one applied
// to all of them.
//
// The input schema of every tool must be an object schema that rejects the unknown properties (additionalProperties
// {not: {}} or false), without a datasource property. Declare the arguments in root properties; root allOf, anyOf
// and oneOf branches may only require those arguments. Other constraints on the whole object are unsupported because
// adding datasource can change their meaning. Schemas inside properties are unaffected. See sdk/README.md.
func (r *Runtime) Bind(ts *toolset.Toolset) ([]Binding, error) {
	if err := validate(ts); err != nil {
		return nil, err
	}
	res := r.resolverOf(ts)
	bindings := make([]Binding, 0, len(ts.Tools))
	for _, tool := range ts.Tools {
		binding, err := r.bind(ts, res, tool)
		if err != nil {
			return nil, fmt.Errorf("toolset %s: tool %s: %w", ts.Name, tool.Definition.Name, err)
		}
		bindings = append(bindings, binding)
	}
	return bindings, nil
}

// Resolve resolves a datasource of the toolset kind as its tools do, e.g. for the tools of the host that query the
// datasources of a toolset. A nil ref selects the default datasource, as do empty names. The names of the ref are
// validated as the datasource argument of the tools (see DatasourceSchema), as the host tools may not validate them
// against that schema.
//
// As in Bind, the toolset is identified by its Name and Kind: Resolve and the tools of the toolsets with the same Name
// and Kind share their resolver, its cache and the Parse function of the first toolset bound or resolved.
func (r *Runtime) Resolve(ctx context.Context, ts *toolset.Toolset, ref *toolset.Ref) (toolset.Datasource, error) {
	if err := validate(ts); err != nil {
		return nil, err
	}
	return r.resolve(ctx, r.resolverOf(ts), ref)
}

func (r *Runtime) resolve(ctx context.Context, res *resolver, ref *toolset.Ref) (toolset.Datasource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	if r.client == nil {
		return nil, errors.New("perses client is not configured")
	}
	rest := r.client.RESTClient()
	if rest == nil || rest.Client == nil || rest.BaseURL == nil || rest.BaseURL.URL == nil {
		return nil, errors.New("perses REST client is not configured")
	}
	if err := checkBaseURL(rest.BaseURL.URL); err != nil {
		return nil, err
	}
	datasource, err := res.Resolve(ctx, ref)
	if err != nil {
		return nil, err
	}
	return datasource, nil
}

func (r *Runtime) resolverOf(ts *toolset.Toolset) *resolver {
	key := resolverKey{name: ts.Name, kind: ts.Kind}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	res, ok := r.resolvers[key]
	if !ok {
		res = newResolver(r.client, ts, r.now)
		r.resolvers[key] = res
	}
	return res
}

func (r *Runtime) bind(ts *toolset.Toolset, res *resolver, tool toolset.Tool) (Binding, error) {
	schema, err := inputSchema(ts, tool.Definition)
	if err != nil {
		return Binding{}, err
	}
	bound := *tool.Definition
	if tool.Definition.Annotations != nil {
		annotations := *tool.Definition.Annotations
		bound.Annotations = &annotations
	}
	bound.InputSchema = schema
	name := bound.Name
	handler := func(ctx context.Context, _ *mcp.CallToolRequest, args json.RawMessage) (*mcp.CallToolResult, any, error) { //nolint:unparam
		ref, rest, err := splitDatasource(args)
		if err != nil {
			return nil, nil, err
		}
		result, err := tool.Handler(ctx, &env{runtime: r, resolver: res, ref: ref}, rest)
		if err != nil {
			return nil, nil, err
		}
		if result == nil {
			return nil, nil, fmt.Errorf("the tool %s returned no result", name)
		}
		return result, nil, nil
	}
	return Binding{
		Tool:     &bound,
		ReadOnly: bound.Annotations != nil && bound.Annotations.ReadOnlyHint,
		Register: func(server *mcp.Server) { mcp.AddTool(server, &bound, handler) },
	}, nil
}

// splitDatasource removes the datasource argument from the arguments, validated against the input schema.
func splitDatasource(args json.RawMessage) (*toolset.Ref, json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &fields); err != nil {
			return nil, nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	raw, found := fields[toolset.DatasourceArgument]
	if !found {
		return nil, args, nil
	}
	var ref toolset.Ref
	if err := json.Unmarshal(raw, &ref); err != nil {
		return nil, nil, fmt.Errorf("invalid %s argument: %w", toolset.DatasourceArgument, err)
	}
	delete(fields, toolset.DatasourceArgument)
	rest, err := json.Marshal(fields)
	if err != nil {
		return nil, nil, err
	}
	return &ref, rest, nil
}

// env is the environment of a tool call. The datasource is resolved on the first call of Datasource.
type env struct {
	runtime  *Runtime
	resolver *resolver
	ref      *toolset.Ref
	once     sync.Once
	resolved toolset.Datasource
	err      error
}

func (e *env) Datasource(ctx context.Context) (toolset.Datasource, error) {
	e.once.Do(func() { e.resolved, e.err = e.runtime.resolve(ctx, e.resolver, e.ref) })
	return e.resolved, e.err
}

func (e *env) Now() time.Time { return e.runtime.now() }

// validate checks a toolset before binding its tools.
func validate(ts *toolset.Toolset) error {
	if ts == nil {
		return errors.New("nil toolset")
	}
	switch {
	case ts.Name == "":
		return errors.New("toolset without name")
	case !toolsetNameRegexp.MatchString(ts.Name):
		// The resources setting that enables the toolset is lowercased and comma-separated.
		return fmt.Errorf("toolset %s: the name must match %s", ts.Name, toolsetNamePattern)
	case ts.Kind == "":
		return fmt.Errorf("toolset %s: no kind", ts.Name)
	case ts.DisplayName == "":
		return fmt.Errorf("toolset %s: no display name", ts.Name)
	case ts.Parse == nil:
		return fmt.Errorf("toolset %s: no Parse function", ts.Name)
	}
	names := map[string]bool{}
	for i, tool := range ts.Tools {
		if tool.Definition == nil || tool.Definition.Name == "" {
			return fmt.Errorf("toolset %s: tool %d has no name", ts.Name, i)
		}
		if names[tool.Definition.Name] {
			return fmt.Errorf("toolset %s: duplicate tool %s", ts.Name, tool.Definition.Name)
		}
		names[tool.Definition.Name] = true
		if tool.Handler == nil {
			return fmt.Errorf("toolset %s: tool %s has no handler", ts.Name, tool.Definition.Name)
		}
	}
	return nil
}

// inputSchema returns a copy of the input schema of a tool with the datasource argument.
func inputSchema(ts *toolset.Toolset, tool *mcp.Tool) (*jsonschema.Schema, error) {
	var schema *jsonschema.Schema
	switch s := tool.InputSchema.(type) {
	case nil:
		return nil, errors.New("no input schema")
	case *jsonschema.Schema:
		if s == nil {
			return nil, errors.New("no input schema")
		}
		schema = s.CloneSchemas()
	default:
		// Another representation, e.g. a map: decoding it makes a copy.
		data, err := json.Marshal(s)
		if err != nil {
			return nil, fmt.Errorf("invalid input schema: %w", err)
		}
		if err = json.Unmarshal(data, &schema); err != nil {
			return nil, fmt.Errorf("invalid input schema: %w", err)
		}
		// e.g. a nil map or a JSON null.
		if schema == nil {
			return nil, errors.New("no input schema")
		}
	}
	if schema.Type != "object" {
		return nil, fmt.Errorf("the input schema has type %q, want object", schema.Type)
	}
	if schema.MinProperties != nil || schema.MaxProperties != nil {
		// They would count the datasource argument, which the handlers don't receive.
		return nil, errors.New("the input schema can't have minProperties or maxProperties")
	}
	if !closedSchema(schema) {
		return nil, errors.New("the input schema must reject the unknown properties (additionalProperties: {not: {}})")
	}
	if _, found := schema.Properties[toolset.DatasourceArgument]; found {
		return nil, fmt.Errorf("the input schema has a %s property: the runtime adds it", toolset.DatasourceArgument)
	}
	if err := checkInputObjectConstraints(schema); err != nil {
		return nil, err
	}
	if schema.Properties == nil {
		schema.Properties = map[string]*jsonschema.Schema{}
	}
	schema.Properties[toolset.DatasourceArgument] = DatasourceSchema(ts)
	// The server resolves the schema when the tool is registered, and panics when it is invalid.
	if _, err := schema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true}); err != nil {
		return nil, fmt.Errorf("invalid input schema: %w", err)
	}
	return schema, nil
}

// checkInputObjectConstraints keeps root predicates independent of the injected datasource. It deliberately does not
// follow property schemas or rewrite composed schemas: only required-only branches are supported on the whole input.
func checkInputObjectConstraints(schema *jsonschema.Schema) error {
	data, err := json.Marshal(schema)
	if err != nil {
		return fmt.Errorf("invalid input schema: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return fmt.Errorf("invalid input schema: %w", err)
	}
	for _, keyword := range []string{
		"$ref", "$dynamicRef", "$recursiveRef", "enum", "const",
		"patternProperties", "propertyNames", "unevaluatedProperties",
		"not", "if", "then", "else", "dependentSchemas", "dependencies", "dependentRequired",
	} {
		if _, found := fields[keyword]; found {
			return fmt.Errorf("input schema root %s is unsupported when adding %s", keyword, toolset.DatasourceArgument)
		}
	}
	checkRequired := func(required []string, location string) error {
		for _, name := range required {
			if _, found := schema.Properties[name]; !found {
				return fmt.Errorf("input schema %s requires %q: only arguments declared in root properties can be required", location, name)
			}
		}
		return nil
	}
	if err := checkRequired(schema.Required, "required"); err != nil {
		return err
	}
	for _, composition := range []struct {
		keyword  string
		branches []*jsonschema.Schema
	}{
		{"allOf", schema.AllOf}, {"anyOf", schema.AnyOf}, {"oneOf", schema.OneOf},
	} {
		for i, branch := range composition.branches {
			location := fmt.Sprintf("%s[%d]", composition.keyword, i)
			if branch == nil {
				return fmt.Errorf("input schema %s must be a required-only schema", location)
			}
			// Remove the supported keywords from a shallow copy to detect all other constraints, including Extra.
			rest := *branch
			rest.Required, rest.Title, rest.Description, rest.Comment = nil, "", "", ""
			remaining, err := json.Marshal(rest)
			if err != nil {
				return fmt.Errorf("invalid input schema %s: %w", location, err)
			}
			if string(remaining) != "true" && string(remaining) != "{}" {
				return fmt.Errorf("input schema %s may only contain required, title, description and $comment; declare arguments in root properties", location)
			}
			if err := checkRequired(branch.Required, location); err != nil {
				return err
			}
		}
	}
	return nil
}

// closedSchema reports whether an object schema rejects the unknown properties: the arguments that the handlers
// decode are then the arguments that the schema validates.
func closedSchema(schema *jsonschema.Schema) bool {
	if schema.AdditionalProperties == nil {
		return false
	}
	// {not: {}} is encoded as false.
	additional, err := json.Marshal(schema.AdditionalProperties)
	return err == nil && (string(additional) == "false" || string(additional) == `{"not":{}}`)
}

// The constraints of the Perses resource names, as validated by Perses.
const (
	resourceNamePattern   = "^[a-zA-Z0-9_.-]+$"
	resourceNameMaxLength = 75
)

var resourceNameRegexp = regexp.MustCompile(resourceNamePattern)

const toolsetNamePattern = "^[a-z0-9_-]+$"

var toolsetNameRegexp = regexp.MustCompile(toolsetNamePattern)

// validateRef checks the names of a datasource reference as DatasourceSchema does.
func validateRef(ref *toolset.Ref) error {
	if ref == nil {
		return nil
	}
	for _, field := range []struct{ name, value string }{{"name", ref.Name}, {"project", ref.Project}} {
		if err := validateResourceName(field.value); err != nil {
			return fmt.Errorf("invalid %s.%s %q: %w", toolset.DatasourceArgument, field.name, field.value, err)
		}
	}
	return nil
}

// validateResourceName checks an optional resource name: empty, or a valid Perses resource name.
func validateResourceName(name string) error {
	switch {
	case name == "":
		return nil
	case len(name) > resourceNameMaxLength:
		return fmt.Errorf("the name has more than %d characters", resourceNameMaxLength)
	case name == "." || name == "..":
		return errors.New(`the name can't be "." or ".."`)
	case !resourceNameRegexp.MatchString(name):
		return fmt.Errorf("the name must match %s", resourceNamePattern)
	}
	return nil
}

// DatasourceSchema returns the schema of the datasource argument that the runtime adds to the tools of a toolset.
// The tools of the host that take the same argument (see Runtime.Resolve) use it in their input schema.
func DatasourceSchema(ts *toolset.Toolset) *jsonschema.Schema {
	name := func(description string) *jsonschema.Schema {
		return &jsonschema.Schema{
			Type: "string", MinLength: new(1), MaxLength: new(resourceNameMaxLength), Pattern: resourceNamePattern,
			Not: &jsonschema.Schema{Enum: []any{".", ".."}}, Description: description,
		}
	}
	return &jsonschema.Schema{
		Type: "object",
		Description: fmt.Sprintf("The %[1]s datasource to query. Omit it (or omit name) to use the default %[1]s "+
			"datasource: the project's default when project is set, else the global default.", ts.DisplayName),
		Properties: map[string]*jsonschema.Schema{
			"name":    name(fmt.Sprintf("Datasource name, e.g. %q.", ts.Name)),
			"project": name("Project of a project datasource. Omit for a global datasource."),
		},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}
