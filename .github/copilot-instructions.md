# Review instructions

## Trust model of the datasource toolsets (`sdk/`)

- `sdk/toolset` defines the shared contract and `sdk/toolruntime` runs the toolsets. Only datasource plugins from
  [perses/plugins](https://github.com/perses/plugins) are in scope. Their toolsets (`pkg/tools/*/mcptools`) are
  compiled into the MCP server, run in its process and are trusted as the server code is. Third-party plugins and
  plugins loaded at run time are out of scope.
- Tool inputs must be closed object schemas (`*jsonschema.Schema`). The runtime adds `datasource` at the root,
  so `Bind` rejects root composition. Composition inside individual properties is supported. See the
  [input schema constraints](../sdk/README.md#input-schema-constraints).
- Don't report that the code of a plugin or of a tool handler could read, replace or log the Perses credentials, e.g.
  through request headers, `http.Response.Request`, context values, `httptrace` hooks, formatting verbs or reflection.
  The SDK is not a security boundary between the server and the plugins.
- The untrusted input is the MCP client: the arguments of the tool calls, written by an LLM, and what the server
  returns to it. Do report the issues on that path: an argument that reaches a URL outside the Perses proxy of the
  resolved datasource, a followed redirect, or a tool result or error that contains the Perses credentials.

- The URL of Perses can't contain user info, a query or a fragment: the configuration and the sdk runtime reject it.
  Don't report that such credentials could be exposed by URLs, redirects or errors.

See [`sdk/README.md`](../sdk/README.md#scope-and-trust-model).
