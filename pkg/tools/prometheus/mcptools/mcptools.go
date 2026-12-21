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

// Package mcptools provides compact MCP tools to discover and query the metrics of the Prometheus datasources of
// Perses, through the Perses datasource proxy.
package mcptools

import (
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/pkg/tools/prometheus/client"
	"github.com/perses/mcp-server/sdk/toolset"
	promDatasource "github.com/perses/plugins/prometheus/sdk/go/datasource"
)

const (
	ListMetricNamesToolName   = "perses_list_prometheus_metric_names"
	ListLabelNamesToolName    = "perses_list_prometheus_label_names"
	ListLabelValuesToolName   = "perses_list_prometheus_label_values"
	GetMetricMetadataToolName = "perses_get_prometheus_metric_metadata"
	QueryToolName             = "perses_query_prometheus"
)

// Name is the name of the toolset: the resource that enables its tools.
const Name = "prometheus"

const (
	schemaTypeObject  = "object"
	schemaTypeString  = "string"
	schemaTypeArray   = "array"
	schemaTypeBoolean = "boolean"
)

// Toolset returns the Prometheus toolset.
func Toolset() *toolset.Toolset {
	return &toolset.Toolset{
		Name:         Name,
		Kind:         promDatasource.PluginKind,
		DisplayName:  "Prometheus",
		Parse:        client.Parse,
		Tools:        []toolset.Tool{listMetricNamesTool(), listLabelNamesTool(), listLabelValuesTool(), getMetricMetadataTool(), queryTool()},
		Instructions: instructions,
	}
}

// instructions returns the steps of the server instructions about the Prometheus tools, which are all registered or
// none is. The query step prefers the query tool to the raw datasource proxy tools of the server, when registered.
func instructions(registered func(tool string) bool) []string {
	if !registered(QueryToolName) {
		return nil
	}
	queryStep := fmt.Sprintf("Query with `%s`", QueryToolName)
	var proxyTools []string
	for _, name := range []string{toolset.GlobalDatasourceProxyToolName, toolset.ProjectDatasourceProxyToolName} {
		if registered(name) {
			proxyTools = append(proxyTools, "`"+name+"`")
		}
	}
	if len(proxyTools) > 0 {
		queryStep += ", not the raw datasource proxy " + strings.Join(proxyTools, " or ")
	}
	queryStep += fmt.Sprintf(". For a past time range, pass the same `time_range` to `%s`, `%s` and `%s`.",
		ListMetricNamesToolName, ListLabelNamesToolName, ListLabelValuesToolName)
	return []string{
		fmt.Sprintf("Before writing PromQL, check the metric and label names with `%s`, `%s` and `%s`, and the metric "+
			"types with `%s`.", ListMetricNamesToolName, ListLabelNamesToolName, ListLabelValuesToolName, GetMetricMetadataToolName),
		queryStep,
	}
}

func listMetricNamesTool() toolset.Tool {
	return toolset.NewTool(&mcp.Tool{
		Name: ListMetricNamesToolName,
		Description: "List the metric names of a Prometheus datasource. Use it before writing PromQL: never guess metric names. " +
			"Narrow it with `search` (e.g. \"memory\") and/or `match` (e.g. \"{job=\\\"prometheus\\\"}\"); " +
			"`include_metadata: true` adds the type (counter, gauge...) and help of each metric.",
		Annotations: toolset.ReadOnlyAnnotations("Lists Prometheus metric names"),
		InputSchema: objectSchema(map[string]*jsonschema.Schema{
			"match":      matchSchema(),
			"search":     searchSchema(),
			"time_range": discoveryTimeRangeSchema(),
			"limit": limitSchema(fmt.Sprintf("Maximum number of metrics returned (default %d, max %d; with include_metadata default %d, max %d).",
				defaultMetricsLimit, maxListLimit, defaultMetadataMetricsLimit, maxMetadataMetricsLimit), maxListLimit),
			"include_metadata": {
				Type:        schemaTypeBoolean,
				Description: "Add the type and help (shortened) of each returned metric. Defaults to false.",
			},
		}),
	}, listMetricNames)
}

func listLabelNamesTool() toolset.Tool {
	return toolset.NewTool(&mcp.Tool{
		Name: ListLabelNamesToolName,
		Description: "List the label names of a Prometheus datasource, e.g. to know how to group or filter a metric. Pass " +
			"`match` to get the labels of specific series, e.g. \"process_cpu_seconds_total\".",
		Annotations: toolset.ReadOnlyAnnotations("Lists Prometheus label names"),
		InputSchema: objectSchema(map[string]*jsonschema.Schema{
			"match":      matchSchema(),
			"time_range": discoveryTimeRangeSchema(),
			"limit":      limitSchema(fmt.Sprintf("Maximum number of labels returned (default %d, max %d).", defaultLabelsLimit, maxListLimit), maxListLimit),
		}),
	}, listLabelNames)
}

func listLabelValuesTool() toolset.Tool {
	return toolset.NewTool(&mcp.Tool{
		Name: ListLabelValuesToolName,
		Description: "List the values of a label of a Prometheus datasource, e.g. the jobs (`label: \"job\"`) or the instances " +
			"of a job (`label: \"instance\", match: \"{job=\\\"node\\\"}\"`). Use it to write exact label matchers.",
		Annotations: toolset.ReadOnlyAnnotations("Lists Prometheus label values"),
		InputSchema: objectSchema(map[string]*jsonschema.Schema{
			"label": {
				Type: schemaTypeString, MinLength: new(1),
				Description: "Label name, e.g. \"job\", or a UTF-8 label name of Prometheus 3, e.g. \"http.method\".",
			},
			"match":      matchSchema(),
			"search":     searchSchema(),
			"time_range": discoveryTimeRangeSchema(),
			"limit":      limitSchema(fmt.Sprintf("Maximum number of values returned (default %d, max %d).", defaultValuesLimit, maxListLimit), maxListLimit),
		}, "label"),
	}, listLabelValues)
}

func getMetricMetadataTool() toolset.Tool {
	return toolset.NewTool(&mcp.Tool{
		Name: GetMetricMetadataToolName,
		Description: "Get the type (counter, gauge, histogram, summary), help and unit of Prometheus metrics, e.g. " +
			"`metrics: [\"go_memstats_heap_inuse_bytes\"]`. Use it to pick the right PromQL: rate() on counters, " +
			"histogram_quantile() on histogram buckets, units of the values.",
		Annotations: toolset.ReadOnlyAnnotations("Gets Prometheus metric metadata"),
		InputSchema: objectSchema(map[string]*jsonschema.Schema{
			"metrics": {
				Type:     schemaTypeArray,
				Items:    &jsonschema.Schema{Type: schemaTypeString, MinLength: new(1)},
				MinItems: new(1), MaxItems: new(maxMetadataMetrics),
				Description: fmt.Sprintf("Metric names (1 to %d). The series of histograms, summaries, counters and info "+
					"metrics (_bucket, _count, _sum, _gcount, _gsum, _total, _info) are also looked up under their family "+
					"name.", maxMetadataMetrics),
			},
		}, "metrics"),
	}, getMetricMetadata)
}

func queryTool() toolset.Tool {
	return toolset.NewTool(&mcp.Tool{
		Name: QueryToolName,
		Description: "Run a PromQL query and get a compact result. " +
			"type \"instant\" (default) returns the value of each series at `time` (default now), sorted by value, e.g. " +
			"`query: \"topk(5, sum by (handler) (rate(prometheus_http_requests_total[5m])))\"`. type \"range\" returns " +
			"per-series statistics over `time_range` (min, max, avg, last and when min/max happened), never raw points. " +
			"Aggregate (sum by, topk) to keep results small; labels shared by all series are returned once in " +
			"commonLabels. Values keep 4 significant digits, and all the digits of their integer part. " +
			"Errors of Prometheus (e.g. bad_data: parse error) are returned unchanged.",
		Annotations: toolset.ReadOnlyAnnotations("Queries a Prometheus datasource"),
		InputSchema: objectSchema(map[string]*jsonschema.Schema{
			"query": {Type: schemaTypeString, MinLength: new(1), Description: "PromQL expression. Use rate() on counters."},
			"type": {
				Type: schemaTypeString, Enum: []any{instantQuery, rangeQuery},
				Description: "instant (default): values at `time`. range: statistics over `time_range`.",
			},
			"time":       {Type: schemaTypeString, Description: "Instant queries only: evaluation time (RFC 3339). Defaults to now."},
			"time_range": TimeRangeSchema("Range queries only: time range of the statistics. Defaults to the past hour."),
			"step": {
				Type: schemaTypeString,
				Description: "Range queries only: resolution, e.g. \"1m\". Defaults to about 500 points, at least the scrape " +
					"interval of the datasource (1m when not set). Raised if needed to stay under 11000 points.",
			},
			"limit": limitSchema(fmt.Sprintf("Maximum number of series returned, highest values first (default %d, max %d).",
				defaultSeriesLimit, maxSeriesLimit), maxSeriesLimit),
			"time_zone": {Type: schemaTypeString, Description: "IANA time zone of minAt/maxAt (RFC 3339 with the offset of the zone), e.g. \"Europe/Berlin\". Defaults to UTC."},
		}, "query"),
	}, query)
}

// objectSchema returns the input schema of a tool. The runtime adds the datasource property.
func objectSchema(properties map[string]*jsonschema.Schema, required ...string) *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:                 schemaTypeObject,
		Properties:           properties,
		Required:             required,
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

func matchSchema() *jsonschema.Schema {
	selector := func() *jsonschema.Schema { return &jsonschema.Schema{Type: schemaTypeString, MinLength: new(1)} }
	return &jsonschema.Schema{
		Description: "Series selector, or list of series selectors OR-ed together, restricting the result to the " +
			"matching series, e.g. \"{job=\\\"prometheus\\\"}\" or [\"up\", \"process_cpu_seconds_total\"].",
		AnyOf: []*jsonschema.Schema{
			selector(),
			{Type: schemaTypeArray, Items: selector(), MaxItems: new(10)},
		},
	}
}

func searchSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: schemaTypeString, Description: "Case-insensitive substring filter, e.g. \"memory\"."}
}

// limitSchema returns the schema of an integer limit, from 1 to maxLimit.
func limitSchema(description string, maxLimit int) *jsonschema.Schema {
	return &jsonschema.Schema{Type: "integer", Minimum: new(1.0), Maximum: new(float64(maxLimit)), Description: description}
}

// TimeRangeSchema returns the schema of a TimeRangeInput.
func TimeRangeSchema(description string) *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:        schemaTypeObject,
		Description: description,
		Properties: map[string]*jsonschema.Schema{
			"past_duration": {
				Type:        schemaTypeString,
				Description: "Relative range ending now: \"15m\", \"1h\" (default), \"6h\", \"24h\", \"7d\"...",
			},
			"start": {Type: schemaTypeString, Description: "Absolute range start (RFC 3339). Do not combine with past_duration."},
			"end":   {Type: schemaTypeString, Description: "Absolute range end (RFC 3339), defaults to now. Requires start."},
		},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

func discoveryTimeRangeSchema() *jsonschema.Schema {
	return TimeRangeSchema("Time range of the series to consider. Defaults to the past hour. Prometheus applies it " +
		"approximately (by storage block): the list may include series without samples in it, e.g. series that stopped " +
		"a few hours ago.")
}
