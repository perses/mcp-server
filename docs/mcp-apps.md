# MCP Apps

The Perses MCP Server supports [MCP Apps](https://modelcontextprotocol.io/extensions/apps/overview), an extension of
MCP that lets a tool come with an interactive view. In the MCP clients that support it, the agent can answer a question
about your metrics with real Perses panels, displayed in the chat.

![Perses panels in VS Code with GitHub Copilot: the time range changes and the panels query the data again](./images/mcp-apps-vscode.gif)

You can use the panels like on a Perses dashboard:

- hover a chart to see the values,
- drag on a chart to zoom in,
- change the time range or refresh the data,
- open the panels in fullscreen.

The panels use the theme and the time zone of the MCP client.

## Supported MCP clients

The panels are displayed by the MCP clients that support MCP Apps, for example Claude (web and Desktop), VS Code with
GitHub Copilot, ChatGPT, Microsoft 365 Copilot and Goose. The
[client matrix](https://modelcontextprotocol.io/extensions/client-matrix) lists all of them.

The panels are not tied to these clients: any agent or chat application that supports MCP Apps can display them,
including one you build yourself, without any code specific to Perses. To add MCP Apps support to your own agent, see
the [MCP Apps documentation](https://modelcontextprotocol.io/extensions/apps/overview#client-support).

The MCP clients that don't support MCP Apps don't display the panels. The agent still gets statistics of the data
(see [How it works](#how-it-works)) and can answer with them.

## Setup

There is nothing to enable. The panels are available when:

- you use a [release](./installation.md) of the MCP server (binary or image). A server built from the sources only
  includes the panels if `npm` was installed at build time;
- the [`prometheus` resource](./configuration.md#resources) is registered, which is the case by default. The panels
  are also available in [read-only mode](./configuration.md#definition).

Then [connect the MCP server to your MCP client](./clients.md) as usual.

## Ask for panels

Ask a question about your metrics and ask for a Perses chart, for example:

- "Which pods in my cluster use the most CPU and memory? Show me Perses charts."
- "Show me the error rate of the job `api` over the last 6 hours in Perses."

The agent then calls the tool [`perses_render_panels`](./tools.md#panels). Without "Perses" in the request, some agents
answer with text, or draw a chart of their own instead.

The agent can show up to 6 panels at once, with up to 5 PromQL queries each. The supported panels are:

| Panel                | Use                                          |
|----------------------|----------------------------------------------|
| `TimeSeriesChart`    | Values over time (default)                   |
| `StatChart`          | A single value                               |
| `GaugeChart`         | A value against thresholds                   |
| `BarChart`           | One bar per series, e.g. the top consumers   |
| `PieChart`           | The share of each series                     |
| `Table`              | The values of the series                     |
| `TimeSeriesTable`    | The values of the series over time           |
| `StatusHistoryChart` | States over time                             |
| `HeatMapChart`       | A native histogram over time                 |
| `HistogramChart`     | A native histogram                           |

The panel plugin must be installed in your Perses instance.

## How it works

1. The agent picks the panels and writes their PromQL queries.
2. The MCP server checks the panels with Perses, against the schemas of its plugins, and runs the queries.
3. The agent gets statistics of each series: minimum, maximum, average, last value, and when the minimum and the
   maximum happened. Its answer is based on the same data as the panels.
4. The MCP client displays the panels.

The panels are built with the panel plugins of Perses. They load their data through the MCP server and the
[Perses datasource proxy](https://perses.dev/docs/perses/latest/concepts/proxy/): the view doesn't connect to
Prometheus itself, and the credentials of the datasources stay in Perses.

When you change the time range or refresh the panels, only the panels query the data again: the agent isn't involved.
In the MCP clients that support it, the view then tells the agent the new time range, so you can keep asking
questions about what you see. The automatic refresh stops while the panels are scrolled out of the chat.

The panels work with any Prometheus-compatible datasource of Perses, such as Thanos or VictoriaMetrics. Panels for
other data, such as logs and traces, are planned: follow
[#155](https://github.com/perses/mcp-server/issues/155).

See [Panels](./tools.md#panels) for all the parameters of `perses_render_panels`.

## Troubleshooting

**The agent answers with text or draws its own chart.** Ask for a Perses chart explicitly, as in the examples above.

**The agent uses `perses_render_panels`, but no panels are displayed.** Your MCP client doesn't support MCP Apps: check the [client matrix](https://modelcontextprotocol.io/extensions/client-matrix).

**The tool `perses_render_panels` is not available.**

- If you restrict the tools with [`resources`](./configuration.md#resources), add `prometheus`.
- If you built the MCP server from the sources, check its logs: it logs a warning at startup when it was built
  without the panels. Build it again with `npm` installed.

**The tool returns an error instead of panels.** The message tells the agent what to fix, and the agent usually
retries. Common causes are a query returning no data (for example a metric that doesn't exist) and a panel plugin that
isn't installed in Perses.
