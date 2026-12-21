# Changelog

## Unreleased

### Breaking changes

- **Installation:** `go install github.com/perses/mcp-server/cmd/permcp@version` no longer works because the server uses a local `replace` for its SDK. Download a [release binary](https://github.com/perses/mcp-server/releases) or check out the desired server tag and run `make build` from the repository root.
- **Configuration:** The server now rejects `perses_server.url` values containing user information, a query string or a fragment. Keep the base path, remove fragments and move credentials to a [Perses authentication method](docs/configuration.md#choosing-an-authentication-method). For example, change `https://perses.example.com/perses?tenant=demo` to `https://perses.example.com/perses` and configure the tenant through `perses_server.headers` if your gateway supports it. If it requires a query parameter, update the gateway before upgrading.
