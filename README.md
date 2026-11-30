<div align="center">
<img src="https://raw.githubusercontent.com/perses/perses/main/docs/images/perses_logo_cropped.svg" alt="Perses">
    <h1 align="center">MCP Server for Perses</h1>
</div>


## Overview

The Perses MCP Server is a local [Model Context Protocol (MCP)](https://modelcontextprotocol.io/introduction) Server that enables the LLM hosts (OpenCode, Claude Desktop, VS Code, Cursor) to interact with the Perses Application in a standardized way.

The complete documentation is available in the [docs](./docs/overview.md) folder.

## Demo

### OpenCode

https://github.com/user-attachments/assets/03706209-abef-47f2-8067-67c723537750

## Getting Started

### Prerequisites

- A running [Perses](https://github.com/perses/perses) instance
- The MCP server binary — download from the [releases page](https://github.com/perses/mcp-server/releases), extract it, and make it executable:
  ```bash
  chmod +x /path/to/perses-mcp-server
  ```

### 1. Create a configuration file

Create a YAML configuration file (e.g., `perses-mcp-config.yaml`). See [Authentication](#authentication) for details on each auth method.

```yaml
# MCP transport mode: "stdio" or "http"
transport: stdio

# Address to listen on for HTTP transport (e.g., ":8000")
listen_address: ":8000"

# Restrict the server to read-only operations
read_only: false

# Comma-separated list of resources to register (if empty, all resources are registered)
resources: ""

# Perses server connection configuration
perses_server:
  url: "http://localhost:8080"

  # Authentication (choose one method):
  # It is recommended to use environment variables for sensitive values.
  # Refer the "Environment Variables" section.

  # Option 1: Basic authentication (login/password)
  # native_auth:
  #   login: "admin"
  #   password: "password"

  # Option 2: Bearer token (e.g., from `percli whoami --show-token`)
  # authorization:
  #   type: Bearer
  #   credentials: "<YOUR_TOKEN>"
  #   # credentialsFile: "/path/to/token/file"  # Alternative: read token from file

  # TLS configuration (optional)
  # tls_config:
  #   caFile: "/path/to/ca.pem"
  #   insecureSkipVerify: false
```

> [!NOTE]
> Configuration values are resolved in this order (later wins): built-in defaults < YAML configuration file < environment variables.

#### Available Resources

The `resources` field accepts the following resource names (case-insensitive, comma-separated):

| Resource | Description |
|---------|-------------|
| `dashboard` | Dashboard management tools |
| `ephemeraldashboard` | Ephemeral dashboard management tools |
| `project` | Project management tools |
| `datasource` | Project-level datasource tools |
| `globaldatasource` | Global datasource tools |
| `role` | Project-level role tools |
| `globalrole` | Global role tools |
| `rolebinding` | Project-level role binding tools |
| `globalrolebinding` | Global role binding tools |
| `variable` | Project-level variable tools |
| `globalvariable` | Global variable tools |
| `plugin` | Plugin tools |
| `migrate` | Grafana → Perses dashboard migration tool |
| `schema` | Plugin schema tools (requires Perses v0.55+) |
| `validate` | Dashboard and variable validation tools |
| `prometheus` | Prometheus metric discovery and query tools |
| `loki` | Loki label discovery and stream summaries |

#### Environment Variables

Configuration values in the YAML file can be overridden using environment variables with the `PERMCP_` prefix. The variable name is derived by uppercasing each YAML key and joining nested keys with `_`.

For example, the YAML path `perses_server.native_auth.password` becomes `PERMCP_PERSES_SERVER_NATIVE_AUTH_PASSWORD`.

This is particularly useful for sensitive values like passwords and tokens that should not be stored in the config file.

| Environment Variable | Config Path | Description |
|---------------------|-------------|-------------|
| `PERMCP_TRANSPORT` | `transport` | Transport mode |
| `PERMCP_LISTEN_ADDRESS` | `listen_address` | HTTP listen address |
| `PERMCP_READ_ONLY` | `read_only` | Read-only mode |
| `PERMCP_RESOURCES` | `resources` | Resources to register |
| `PERMCP_PERSES_SERVER_URL` | `perses_server.url` | Perses server URL |
| `PERMCP_PERSES_SERVER_NATIVE_AUTH_LOGIN` | `perses_server.native_auth.login` | Basic auth username |
| `PERMCP_PERSES_SERVER_NATIVE_AUTH_PASSWORD` | `perses_server.native_auth.password` | Basic auth password |
| `PERMCP_PERSES_SERVER_AUTHORIZATION_TYPE` | `perses_server.authorization.type` | Authorization type (e.g., `Bearer`) |
| `PERMCP_PERSES_SERVER_AUTHORIZATION_CREDENTIALS` | `perses_server.authorization.credentials` | Authorization token |

For more details about how environment variables override the configuration file, see the [Perses Configuration docs](https://perses.dev/perses/docs/configuration/configuration/?h=perses_#configuration-file).

### 2. Add the MCP server to your client

**Standard config** works in most clients:

```json
{
  "mcpServers": {
    "perses-mcp": {
      "command": "<ABSOLUTE_PATH_TO_PERSES_MCP_BINARY>",
      "args": [
        "--config",
        "<ABSOLUTE_PATH_TO_CONFIG_YAML>"
      ]
    }
  }
}
```

> [!TIP]
> Pass sensitive auth values as environment variables instead of storing them in the config file:
>
> **Basic auth**: `PERMCP_PERSES_SERVER_NATIVE_AUTH_LOGIN` and `PERMCP_PERSES_SERVER_NATIVE_AUTH_PASSWORD`
>
> **Bearer token**: `PERMCP_PERSES_SERVER_AUTHORIZATION_CREDENTIALS`
>
> See [Environment Variables](#environment-variables) for the full list.

<details>
<summary>OpenCode</summary>

Add the following to your [OpenCode config](https://opencode.ai/docs/config/) under `mcp`. See [OpenCode MCP documentation](https://opencode.ai/docs/mcp-servers/) for more details.

```json
{
  "mcp": {
    "perses": {
      "command": [
        "<ABSOLUTE_PATH_TO_PERSES_MCP_BINARY>",
        "--config",
        "<ABSOLUTE_PATH_TO_CONFIG_YAML>"
      ],
      "environment": {
        "PERMCP_PERSES_SERVER_NATIVE_AUTH_LOGIN": "{env:PERMCP_PERSES_SERVER_NATIVE_AUTH_LOGIN}",
        "PERMCP_PERSES_SERVER_NATIVE_AUTH_PASSWORD": "{env:PERMCP_PERSES_SERVER_NATIVE_AUTH_PASSWORD}"
      },
      "enabled": true,
      "type": "local"
    }
  }
}
```
</details>

<details>
<summary>Claude Code</summary>

Use the Claude Code CLI to add the Perses MCP server. See [Claude Code MCP documentation](https://docs.anthropic.com/en/docs/claude-code/mcp) for more details.

```bash
claude mcp add --transport stdio \
  --env PERMCP_PERSES_SERVER_NATIVE_AUTH_LOGIN=<YOUR_LOGIN> \
  --env PERMCP_PERSES_SERVER_NATIVE_AUTH_PASSWORD=<YOUR_PASSWORD> \
  perses-mcp -- <ABSOLUTE_PATH_TO_PERSES_MCP_BINARY> --config <ABSOLUTE_PATH_TO_CONFIG_YAML>
```
</details>

<details>
<summary>Claude Desktop</summary>

Create or edit the Claude Desktop configuration file at:

- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Windows: `%APPDATA%\Claude\claude_desktop_config.json`
- Linux: `~/.config/Claude/claude_desktop_config.json`

You can also access this file via `Claude > Settings > Developer > Edit Config`.

```json
{
  "mcpServers": {
    "perses-mcp": {
      "command": "<ABSOLUTE_PATH_TO_PERSES_MCP_BINARY>",
      "args": [
        "--config",
        "<ABSOLUTE_PATH_TO_CONFIG_YAML>"
      ],
      "env": {
        "PERMCP_PERSES_SERVER_NATIVE_AUTH_LOGIN": "<YOUR_LOGIN>",
        "PERMCP_PERSES_SERVER_NATIVE_AUTH_PASSWORD": "<YOUR_PASSWORD>"
      }
    }
  }
}
```

Restart Claude Desktop for the changes to take effect.
</details>

<details>
<summary>VS Code</summary>

Add the following to your VS Code MCP config file. See [VS Code MCP documentation](https://code.visualstudio.com/docs/copilot/chat/mcp-servers) for more details.

```json
{
  "servers": {
    "perses-mcp": {
      "command": "<ABSOLUTE_PATH_TO_PERSES_MCP_BINARY>",
      "args": [
        "--config",
        "<ABSOLUTE_PATH_TO_CONFIG_YAML>"
      ],
      "env": {
        "PERMCP_PERSES_SERVER_NATIVE_AUTH_LOGIN": "<YOUR_LOGIN>",
        "PERMCP_PERSES_SERVER_NATIVE_AUTH_PASSWORD": "<YOUR_PASSWORD>"
      }
    }
  }
}
```
</details>

## Streamable HTTP Mode

The Streamable HTTP mode allows the MCP server to communicate with LLM hosts over HTTP. This is useful for remote hosting or allowing multiple clients to connect to the same server instance.

For more details, see the [MCP Protocol Specification docs](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports#streamable-http).

Set `transport: http` in your configuration file:

```yaml
transport: http
listen_address: ":8000"
perses_server:
  url: "http://localhost:8080"
  native_auth:
    login: "admin"
    password: "password"
```

Then point your MCP client to the HTTP endpoint:

<details>
<summary>VS Code</summary>

```json
{
  "servers": {
    "perses-http": {
      "type": "http",
      "url": "http://localhost:8000/mcp"
    }
  }
}
```
</details>

## Authentication

There are two ways to authenticate the MCP server with your Perses instance. Add the relevant block under `perses_server` in your [configuration file](#1-create-a-configuration-file).

### Basic Authentication (Username/Password)

Use your Perses username and password directly:

```yaml
native_auth:
  login: "your-username"
  password: "your-password"
```

### Bearer Token (via `percli`)

1. Install [percli](https://perses.dev/perses/docs/cli/) and login to your Perses server:

```bash
percli login <PERSES_SERVER_URL>
```

For example, `percli login https://demo.perses.dev`

2. After successful login, retrieve your token:

```bash
percli whoami --show-token
```

3. Use the token in your configuration file:

```yaml
authorization:
  type: Bearer
  credentials: "<YOUR_TOKEN>"
```

> [!WARNING]
> The bearer token automatically expires based on the `access_token_ttl` setting (default: 15 minutes) of the Perses server. You can change this in the Perses app [configuration](https://perses.dev/perses/docs/configuration/configuration/?h=configu).

## Command-Line Usage

```bash
perses-mcp-server --config /path/to/config.yaml
```

| Flag | Default | Description |
|------|---------|-------------|
| `--config` | `""` | Path to the YAML configuration file |
| `-log.level` | `info` | Log level (options: `panic`, `fatal`, `error`, `warning`, `info`, `debug`, `trace`) |
| `-log.format` | `text` | Log format (options: `text`, `json`) |
| `-log.method-trace` | `false` | Include the calling method as a field in the log |

## Tools

> [!NOTE]  
> When running in read-only mode (`read_only: true` in config), only tools that retrieve information are available. All write operations (create, update, delete) are disabled in read-only mode.

### Projects

| Tool                         | Description                  | Required Parameters |
| ---------------------------- | ---------------------------- | ------------------- |
| `perses_list_projects`       | List all projects            | -                   |
| `perses_get_project_by_name` | Get a project by name        | `name`              |
| `perses_create_project`      | Create a new project         | `project`           |
| `perses_update_project`      | Update an existing project   | `name`              |
| `perses_delete_project`      | Delete a project             | `name`              |

### Dashboards

| Tool                                | Description                                                                                                     | Required Parameters          |
| ----------------------------------- | --------------------------------------------------------------------------------------------------------------- | ---------------------------- |
| `perses_list_dashboards`            | List the dashboards of a project (name, display name, version, panel count)                                     | `project`                    |
| `perses_get_dashboard_by_name`      | Get an outline by default; `summary: false` returns complete JSON for read-modify-write, `panels: [keys]` returns those full panels regardless of `summary` (unknown keys come back in `missing` with the `available` keys) | `project`, `name` |
| `perses_create_dashboard`           | Create a dashboard (JSON object); fails if it exists; options `dry_run`, `include_dashboard`                      | `project`, `dashboard`       |
| `perses_update_dashboard`           | Replace an existing dashboard; options `expected_version`, `dry_run`, `include_dashboard`                       | `project`, `dashboard`       |
| `perses_delete_dashboard`           | Delete a dashboard from a project                                                                               | `project`, `name`            |
| `perses_set_dashboard_panels`       | Add, replace or `remove` panels; new panels are appended to a panel `group`                                    | `project`, `name`; at least one entry in `panels` or `remove` |
| `perses_set_dashboard_variables`    | Add, replace (matched by `spec.name`) or `remove` dashboard variables                                         | `project`, `name`; at least one entry in `variables` or `remove` |
| `perses_set_dashboard_layout`       | Define, replace or `remove` a panel group (`panels`, `panels_per_line`, `panel_height`, `collapsed`)            | `project`, `name`, `title`   |

Perses validates the dashboard against its schemas when the write tools save it (with `dry_run: true`, through its
validation API without saving). The tools return a short summary (`project`, `name`, `version`, `url`, counts,
`changes`) instead of echoing the whole dashboard. Validation failures are returned as a tool error with the error of
the Perses client, unchanged.
The incremental `set_*` tools read the dashboard, modify it in memory and write it back; pass
`expected_version` to reject a dashboard whose version has changed before editing. This is a client-side
preflight check, not an atomic server-side lock; a concurrent write after the check can still race. The edits made
through one MCP server, `perses_update_dashboard` included, are serialized, so parallel tool calls do not lose each
other's changes. Errors in `panels` or `variables` name the element (`panels."<key>": `, `variables[<index>]: `).

Grid layouts are edited as panel groups, like the Perses SDKs build them: every panel of a group has the same
size, `24 / panels_per_line` columns wide and `panel_height` rows high, and panels fill the rows in order.
`perses_set_dashboard_layout` defines a group from an ordered list of panel keys, moving them out of other Grid
groups. Groups match by exact title, else ignoring case; several matching groups are an error.
`perses_set_dashboard_panels` keeps the position of a replaced panel and appends new panels to `group`
(the last group by default, created with 2 panels per line and height 8 if missing, titled `Panel Group` when no
`group` is given) with the size of its first panel: a group laid out like the SDKs is laid out again, while a group
arranged by hand keeps its positions and gets the new panels below its lowest one. When panels are removed or moved
to another group, the groups laid out like the SDKs are laid out again to close the gaps. Tabs layouts are left
untouched; `perses_set_dashboard_layout` reports a listed panel that a tab also displays. Custom positions need `perses_update_dashboard`.

`perses_update_dashboard` reads the dashboard first only for `expected_version` or `dry_run`, so a plain
update needs only the update permission.

`perses_validate_dashboard` checks the JSON against installed plugin CUE schemas without saving it.
`perses_get_plugin_schema` provides plugin field definitions.

For dashboard configuration, see [Perses Dashboards](https://github.com/perses/perses/blob/main/docs/api/dashboard.md)

### Ephemeral Dashboards

Ephemeral dashboards are temporary dashboards with a TTL (time-to-live). They are automatically cleaned up after expiry.

| Tool                                     | Description                                                               | Required Parameters    |
| ---------------------------------------- | ------------------------------------------------------------------------- | ---------------------- |
| `perses_list_ephemeral_dashboards`       | List all ephemeral dashboards for a specific project                      | `project`              |
| `perses_get_ephemeral_dashboard_by_name` | Get an ephemeral dashboard by name for a project                          | `project`, `name`      |
| `perses_create_ephemeral_dashboard`      | Create an ephemeral dashboard given a project and dashboard configuration | `project`, `dashboard` |
| `perses_update_ephemeral_dashboard`      | Update an existing ephemeral dashboard in a project                       | `project`, `dashboard` |
| `perses_delete_ephemeral_dashboard`      | Delete an ephemeral dashboard from a project                              | `project`, `name`      |

To check an ephemeral dashboard without saving it, pass `perses_validate_dashboard` a copy with kind `Dashboard` and
`spec.ttl` omitted (TTL is not validated).
`perses_get_plugin_schema` provides plugin field definitions.

For ephemeral dashboard configuration, see [Perses EphemeralDashboard](https://github.com/perses/perses/blob/main/docs/api/ephemeral-dashboard.md)

### Datasources

| Tool                                    | Description                                                                          | Required Parameters          | Optional Parameters                                   |
| --------------------------------------- | ------------------------------------------------------------------------------------ | ---------------------------- | ----------------------------------------------------- |
| `perses_list_global_datasources`        | List all global datasources                                                          | -                            | -                                                     |
| `perses_get_global_datasource_by_name`  | Get a global datasource by name                                                      | `name`                       | -                                                     |
| `perses_query_global_datasource`        | Send an HTTP request to a global datasource backend through the Perses proxy         | `datasource_name`            | `method`, `path`, `query_params`, `body`, `headers`   |
| `perses_create_global_datasource`       | Create a new global datasource                                                       | `name`, `type`, `url`        | `display_name`, `proxy_type`                          |
| `perses_update_global_datasource`       | Update an existing global datasource                                                 | `name`, `type`, `url`        | `display_name`, `proxy_type`                          |
| `perses_delete_global_datasource`       | Delete a global datasource                                                           | `name`                       | -                                                     |
| `perses_list_project_datasources`       | List all datasources for a specific project                                          | `project`                    | -                                                     |
| `perses_get_project_datasource_by_name` | Get a project datasource by name                                                     | `project`, `name`            | -                                                     |
| `perses_query_project_datasource`       | Send an HTTP request to a project datasource backend through the Perses proxy        | `project`, `datasource_name` | `method`, `path`, `query_params`, `body`, `headers`   |
| `perses_create_project_datasource`      | Create a new datasource in a project                                                 | `project`, `datasource`      | -                                                     |
| `perses_update_project_datasource`      | Update an existing datasource in a project                                           | `project`, `datasource`      | -                                                     |
| `perses_delete_project_datasource`      | Delete a datasource from a project                                                   | `project`, `name`            | -                                                     |

#### Querying Datasources

`perses_query_project_datasource` and `perses_query_global_datasource` forward HTTP requests to a configured datasource backend through the Perses proxy. This means:

- **Credentials are automatically injected** — datasource secrets configured in Perses (Bearer tokens, Basic auth, OAuth) are applied server-side; they are never exposed to the tool caller.
- **Allowed endpoints are enforced** — only endpoints permitted by the datasource's `allowedEndpoints` configuration are reachable.
- **`method`** defaults to `GET`. Only `GET` and `POST` are accepted.
- **`path`** is the datasource-relative endpoint path, e.g. `/api/v1/query_range` for Prometheus or `/loki/api/v1/query_range` for Loki.
- **`query_params`** is an object of key/value string pairs appended as query string parameters.
- **`body`** is a raw string body (JSON or `application/x-www-form-urlencoded`). Content-Type defaults to `application/json` when a body is provided.
- **`headers`** allows passing additional request headers. The `Authorization` header is always blocked in tool input; use Perses secrets for authentication.
- On success (HTTP 2xx), the tool returns the response body of the datasource unchanged (e.g. the JSON document of the Prometheus API). Response headers are not returned.
- On an HTTP error status, the tool returns an error (`isError: true`) containing the HTTP status and the response body.
- Response bodies are capped at **1 MiB** to avoid exceeding LLM context limits. When a body is larger, it is truncated and the marker `[response truncated: exceeded 1 MiB limit]` is appended on a new line.

**Example — Prometheus instant query via a global datasource:**

```json
{
  "datasource_name": "my-prometheus",
  "method": "POST",
  "path": "/api/v1/query",
  "query_params": {
    "query": "up",
    "time": "2024-01-01T00:00:00Z"
  }
}
```

**Example — Prometheus range query via a project datasource:**

```json
{
  "project": "my-project",
  "datasource_name": "my-prometheus",
  "method": "POST",
  "path": "/api/v1/query_range",
  "query_params": {
    "query": "rate(http_requests_total[5m])",
    "start": "2024-01-01T00:00:00Z",
    "end": "2024-01-01T01:00:00Z",
    "step": "60"
  }
}
```

### Prometheus

Resource: `prometheus`

These read-only tools discover and query the metrics of Prometheus datasources through the Perses proxy and return
compact JSON: range queries return statistics per series (min, max, avg, last) instead of raw points. `datasource` is
optional: the default Prometheus datasource is used when it is omitted.

| Tool                                    | Description                                    | Required Parameters |
|-----------------------------------------|------------------------------------------------|---------------------|
| `perses_list_prometheus_metric_names`   | List metric names                              | -                   |
| `perses_list_prometheus_label_names`    | List label names                               | -                   |
| `perses_list_prometheus_label_values`   | List the values of a label                     | `label`             |
| `perses_get_prometheus_metric_metadata` | Get the type, help and unit of metrics         | `metrics`           |
| `perses_query_prometheus`               | Run a PromQL query and get a compact result    | `query`             |
| `perses_render_panels`                  | Show Prometheus queries as Perses panels       | `panels`            |

`perses_render_panels` is an [MCP App](https://modelcontextprotocol.io/docs/extensions/apps): the clients that support
MCP Apps display the live Perses panels inline in the chat, the other clients get statistics of the series. See
[Prometheus tools](./docs/tools.md#prometheus) and [Panels](./docs/tools.md#panels) for details.

### Loki

Resource: `loki`

These read-only tools discover labels and summarize streams through the Perses datasource proxy.

| Tool | Description | Required parameters |
|------|-------------|---------------------|
| `perses_list_loki_label_names` | List stream label names | |
| `perses_list_loki_label_values` | List values for a stream label | `label` |
| `perses_top_loki_streams` | Rank streams by log entry count over a time window | `match` |

See [Loki tools](./docs/tools.md#loki) for datasource selection, inputs and results.

### Roles

| Tool                                      | Description                              | Required Parameters      |
| ----------------------------------------- | ---------------------------------------- | ------------------------ |
| `perses_list_global_roles`                | List all global roles                    | -                        |
| `perses_get_global_role_by_name`          | Get a global role by name                | `name`                   |
| `perses_create_global_role`               | Create a new global role                 | `name`, `actions`, `scopes` |
| `perses_update_global_role`               | Update an existing global role           | `name`, `actions`, `scopes` |
| `perses_delete_global_role`               | Delete a global role                     | `name`                   |
| `perses_list_global_role_bindings`        | List all global role bindings            | -                        |
| `perses_get_global_role_binding_by_name`  | Get a global role binding by name        | `name`                   |
| `perses_create_global_role_binding`       | Create a new global role binding         | `name`, `role`, `subjects` |
| `perses_update_global_role_binding`       | Update an existing global role binding   | `name`, `role`, `subjects` |
| `perses_delete_global_role_binding`       | Delete a global role binding             | `name`                   |
| `perses_list_project_roles`               | List all roles for a specific project    | `project`                |
| `perses_get_project_role_by_name`         | Get a project role by name               | `project`, `name`        |
| `perses_create_project_role`              | Create a new project role                | `project`, `name`, `actions`, `scopes` |
| `perses_update_project_role`              | Update an existing project role          | `project`, `name`, `actions`, `scopes` |
| `perses_delete_project_role`              | Delete a project role                    | `project`, `name`        |
| `perses_list_project_role_bindings`       | List all role bindings for a project     | `project`                |
| `perses_get_project_role_binding_by_name` | Get a project role binding by name       | `project`, `name`        |
| `perses_create_project_role_binding`      | Create a new project role binding        | `project`, `name`, `role`, `subjects` |
| `perses_update_project_role_binding`      | Update an existing project role binding  | `project`, `name`, `role`, `subjects` |
| `perses_delete_project_role_binding`      | Delete a project role binding            | `project`, `name`        |

### Plugins

| Tool                  | Description      | Required Parameters |
| --------------------- | ---------------- | ------------------- |
| `perses_list_plugins` | List all plugins | -                   |

### Schemas

The schema tools return the [CUE](https://cuelang.org/) schemas of the plugins installed on the Perses server, so that the LLM writes panels, queries, variables, annotations and datasources that the server accepts. They require Perses v0.55 or later. On Perses v0.55.x, shared types such as calculation, format and thresholds are referenced but not defined; [perses/perses#4738](https://github.com/perses/perses/pull/4738) fixes this but isn't released yet.

| Tool                         | Description                                                                        | Required Parameters |
| ---------------------------- | ---------------------------------------------------------------------------------- | ------------------- |
| `perses_list_plugin_schemas` | List the schemas of all installed plugins                                          | -                   |
| `perses_get_plugin_schema`   | Get the latest installed schema of a plugin kind (e.g. `StatChart`)                | `kind`              |

### Validation

Resource: `validate`

These tools validate resources without creating or modifying anything, and stay available in read-only mode.
They take resources as JSON objects and return `{valid: true}`, or `{valid: false, error}` when the resource cannot be
decoded or Perses rejects it. When the resource could not be validated (e.g. Perses unreachable or a server error),
the tool returns the error of the Perses client unchanged.

| Tool                        | Description                           | Required Parameters |
|-----------------------------|---------------------------------------|---------------------|
| `perses_validate_dashboard` | Validate a dashboard                  | `dashboard`         |
| `perses_validate_variable`  | Validate a project or global variable | `variable`          |

See [Validation tools](./docs/tools.md#validation) for details.

### Variables

| Tool                                  | Description                               | Required Parameters   |
| ------------------------------------- | ----------------------------------------- | --------------------- |
| `perses_list_global_variables`        | List all global variables                 | -                     |
| `perses_get_global_variable_by_name`  | Get a global variable by name             | `name`                |
| `perses_create_global_variable`       | Create a new global variable              | `name`, `value`       |
| `perses_update_global_variable`       | Update an existing global variable        | `name`, `value`       |
| `perses_delete_global_variable`       | Delete a global variable                  | `name`                |
| `perses_list_project_variables`       | List all variables for a specific project | `project`             |
| `perses_get_project_variable_by_name` | Get a project variable by name            | `project`, `name`     |
| `perses_create_project_variable`      | Create a project level variable           | `name`, `project`     |
| `perses_update_project_variable`      | Update an existing project variable       | `project`, `name`, `value` |
| `perses_delete_project_variable`      | Delete a project variable                 | `project`, `name`     |

## Local Development

### Build from Source

If you want to build the MCP server from source code (for development or contribution purposes), run the following command from the source code root directory:

```bash
make build
```

This creates a `bin` directory containing the binary named `perses-mcp-server`. The tool `perses_render_panels` needs [Node.js](https://nodejs.org/) (`npm`) at build time: without it, the server is built without this tool. Copy the absolute path to the binary to use in your MCP server configuration.

## License

The code is licensed under an [Apache 2.0](./LICENSE) license.
