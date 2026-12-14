# Perses MCP server SDK

The Go module `github.com/perses/mcp-server/sdk` is the contract between the [Perses MCP server](../README.md) and the datasource plugins that provide MCP tools, e.g. Prometheus and Loki. A plugin describes its tools in a toolset; the server registers them, resolves the datasource of each call and lets the tools query it through the Perses proxy.

The plugins depend on this module only: they must not import the MCP server itself.

## Scope and trust model

The SDK is for the datasource plugins of [perses/plugins](https://github.com/perses/plugins). Their toolsets are compiled into the MCP server and listed in its registry (see [Registration in the server](#registration-in-the-server)): they are reviewed and trusted as the server code is, and run in its process. Third-party plugins and plugins loaded at run time are not supported, and the SDK doesn't isolate the server from the code of a plugin.

The untrusted input is the MCP client: the arguments of the tool calls, written by an LLM. The runtime protects the server against it:

- the `datasource` argument is validated, so that it can't select a path outside the proxy of a datasource;
- the requests are only sent to the Perses proxy of the resolved datasource, as tool arguments end up in their paths, and redirects are not followed;
- the URL of Perses can't contain credentials (user info or query): it is part of the errors of the tools, which are sent to the MCP client. The credentials are configured on the Perses client, e.g. as headers;
- the response bodies are capped.

The HTTP client adds the Perses credentials to the requests so that the plugins don't have to handle them. This is a convenience, not a security boundary between the server and the plugins.

## Packages

| Package                                        | Description                                                                                                                                                         |
|------------------------------------------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| [`toolset`](./toolset)                         | The contract: `Toolset`, `Tool`, `Env`, `Datasource`, and helpers for the tools (`NewTool`, `JSONResult`, `ReadOnlyAnnotations`, `HTTPError`, `MaxBodyBytes`, ...). |
| [`toolruntime`](./toolruntime)                 | Runs the toolsets in the server: binds their tools, resolves the datasources through the Perses API and queries them through the Perses proxy.                      |
| [`toolset/toolsettest`](./toolset/toolsettest) | Tests the toolsets end to end: a fake Perses API, an MCP session on the bound tools, and the conformance check `Check`.                                             |

## Responsibilities

The plugin provides:

- a lowercase toolset name (`^[a-z0-9_-]+$`), the value of the `resources` setting that enables its tools;
- the tool definitions: names starting with `perses_` and containing the toolset name, read-only annotations, short descriptions, and closed input schemas (`additionalProperties: {not: {}}` or `false`) **without** a `datasource` property or root `minProperties`/`maxProperties`;
- `Parse`, which reads the plugin spec of a datasource of its kind and returns the settings that the tools apply (available as `Datasource.Settings()`), or an error when the tools can't use the datasource, e.g. `toolset.DirectURLError` for a datasource without a Perses proxy;
- the handlers, which check their input, then resolve the datasource with `Env.Datasource` and query it with `Datasource.HTTPClient` and `Datasource.URL`.

The host (the MCP server, through `toolruntime`) provides:

- the `datasource` argument, added to every tool: the datasource by name and project, else the default datasource of the kind;
- the resolution of the datasource through the Perses API, with the Perses permissions of the user, and the call of `Parse`, cached;
- the HTTP client for the Perses proxy of the datasource: it adds the Perses credentials, refuses the URLs outside the proxy of the datasource, doesn't follow redirects and caps the response bodies at `toolset.MaxBodyBytes` (`toolset.ErrResponseTooLarge`);
- the validation of the toolset and of the arguments against the input schemas, before the handlers run.

### Input schema constraints

Declare all arguments in the root `properties`. Root `allOf`, `anyOf` and `oneOf` branches may contain only
`required` lists naming those arguments (plus `title`, `description` and `$comment`). For example, an exclusive choice
between two arguments can use:

```json
{
  "type": "object",
  "properties": {
    "query": {"type": "string"},
    "trace_id": {"type": "string"}
  },
  "additionalProperties": false,
  "oneOf": [
    {"required": ["query"]},
    {"required": ["trace_id"]}
  ]
}
```

`Bind` rejects other constraints on the whole input object: root references (`$ref`, `$dynamicRef`, `$recursiveRef`),
`enum`, `const`, `minProperties`, `maxProperties`, `patternProperties`, `propertyNames`, `unevaluatedProperties`,
`not`, `if`/`then`/`else`, and dependency keywords (`dependentSchemas`, `dependencies`, `dependentRequired`). It also
rejects composition branches that declare properties, close the object, or otherwise constrain it. These restrictions
keep the added `datasource` argument from changing the meaning of the plugin's schema. Use handler validation for
unsupported cross-field rules.

Schemas inside individual properties are not restricted by this guard: nested composition, property-count constraints
and references to `$defs` remain supported. `toolsettest.Check` enforces the binding restrictions.

## Example

A minimal toolset for a fictional `AcmeDatasource` plugin, with one tool. The same code is tested in [`toolset/example_test.go`](./toolset/example_test.go).

```go
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/sdk/toolset"
)

// Toolset returns the toolset of a fictional AcmeDatasource plugin.
func Toolset() *toolset.Toolset {
	return &toolset.Toolset{
		Name:        "acme",
		Kind:        "AcmeDatasource",
		DisplayName: "Acme",
		Parse:       parseAcme,
		Tools: []toolset.Tool{
			toolset.NewTool(&mcp.Tool{
				Name:        "perses_list_acme_services",
				Description: "Lists the services of an Acme datasource, optionally filtered by a search string.",
				Annotations: toolset.ReadOnlyAnnotations("List Acme services"),
				InputSchema: &jsonschema.Schema{
					Type: "object",
					Properties: map[string]*jsonschema.Schema{
						"search": {Type: "string", Description: "Case-insensitive substring of the service names."},
					},
					// Closed schema: unknown properties are rejected. The server adds the datasource property.
					AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
				},
			}, listServices),
		},
	}
}

// parseAcme checks the plugin spec of a datasource: the tools only query datasources with a Perses proxy.
func parseAcme(ref toolset.Ref, pluginSpec json.RawMessage) (any, error) {
	var spec struct {
		Proxy *json.RawMessage `json:"proxy"`
	}
	if err := json.Unmarshal(pluginSpec, &spec); err != nil {
		return nil, fmt.Errorf("invalid plugin spec of %s: %w", ref, err)
	}
	if spec.Proxy == nil {
		return nil, toolset.DirectURLError(ref)
	}
	return nil, nil
}

type listServicesInput struct {
	Search string `json:"search,omitempty"`
}

type listServicesOutput struct {
	Datasource toolset.Ref `json:"datasource"`
	Services   []string    `json:"services"`
}

func listServices(ctx context.Context, env toolset.Env, input listServicesInput) (any, error) {
	// Check the input before resolving the datasource, which may query Perses.
	if len(input.Search) > 100 {
		return nil, errors.New("search must have at most 100 characters")
	}
	ds, err := env.Datasource(ctx)
	if err != nil {
		return nil, err
	}
	address := ds.URL("api/v1/services")
	query := address.Query()
	query.Set("search", input.Search)
	address.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := ds.HTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("error querying %s: %w", ds.Ref(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("error querying %s: %w", ds.Ref(), err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &toolset.HTTPError{Status: resp.Status, Message: toolset.ErrorMessage(body)}
	}
	output := listServicesOutput{Datasource: ds.Ref()}
	if err := json.Unmarshal(body, &output.Services); err != nil {
		return nil, fmt.Errorf("invalid Acme response from %s: %w", ds.Ref(), err)
	}
	return &output, nil
}

```

`toolset.NewTool` decodes the arguments, without `datasource`, into the input type, and returns the output as compact JSON. The errors are sent to the client as tool errors: write them for the model, e.g. with a hint to narrow the request.

For real examples, see the Prometheus and Loki toolsets in [`pkg/tools/prometheus/mcptools`](../pkg/tools/prometheus/mcptools) and [`pkg/tools/loki/mcptools`](../pkg/tools/loki/mcptools).

## Testing

`toolsettest` runs the tools as the server does, against a fake Perses API:

```go
func TestAcmeToolset(t *testing.T) {
	toolsettest.Check(t, Toolset())
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{
			Name: "acme", Kind: "AcmeDatasource", Default: true,
			PluginSpec: map[string]any{"proxy": map[string]any{"kind": "HTTPProxy", "spec": map[string]any{"url": "http://acme.invalid"}}},
		}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/proxy/globaldatasources/acme/api/v1/services" || r.URL.Query().Get("search") != "pay" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, `["payments"]`)
		}),
	}
	session := toolsettest.Connect(t, Toolset(), toolsettest.NewClient(t, perses))
	res, got := toolsettest.CallTool(t, session, "perses_list_acme_services", map[string]any{"search": "pay"})
	if want := `{"datasource":{"name":"acme"},"services":["payments"]}`; res.IsError || got != want {
		t.Errorf("perses_list_acme_services = %s, want %s", got, want)
	}
}
```

- `Perses` serves the datasources (global ones without `Project`) and passes the other requests, e.g. to the proxy (`/proxy/globaldatasources/<name>/...` or `/proxy/projects/<project>/datasources/<name>/...`), to `Handler`. `Received` and `Count` return the requests it got, e.g. to check that an invalid input doesn't query the datasource.
- `Connect` binds the toolset with the runtime of the server and returns an MCP client session on its tools. `WithRuntime(toolruntime.WithClock(...))` fixes the time of the tools (`Env.Now`).
- `CallTool` calls a tool and returns its result and its text.
- `Check` checks the conventions of the server: the toolset binds, the tool names, the read-only annotations, the length of the descriptions, and the tools mentioned by the instructions.

## Registration in the server

The server registers the toolsets of [`internal/permcp/toolsets.go`](../internal/permcp/toolsets.go): to add one, require the Go module of the plugin and add its `Toolset()` to `datasourceToolsets`, then document its tools in the [README](../README.md) and the [docs](../docs/tools.md).

- The name of the toolset is a resource of the `resources` setting, which enables its tools: it must differ from the core resources and from the other toolsets.
- The tools annotated as read-only stay available in read-only mode (`read_only`).
- The tool names must be unique across the server.
- `Instructions`, if set, adds steps to the server instructions, given the tools that are registered. A step may point from the raw datasource proxy tools of the server (`toolset.GlobalDatasourceProxyToolName`, `toolset.ProjectDatasourceProxyToolName`) to the tools of the toolset, when they are registered.

## Versioning

The module has its own version, independent of the server's, like the plugins of [perses/plugins](https://github.com/perses/plugins/blob/main/RELEASE.md). While its major version is v0, the contract may change between minor versions: the plugins and the server update together.

The server always builds with the `sdk/` of its own revision (`replace` in its `go.mod`). The versions are for the plugins: when they need a change of the sdk, a maintainer tags the commit of `main` that contains it:

```bash
git tag sdk/vX.Y.Z <commit>
git push origin sdk/vX.Y.Z
```

Dependabot then proposes the new version in perses/plugins.
