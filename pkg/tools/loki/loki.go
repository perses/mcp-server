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

// Package loki provides discovery and stream summaries through the Perses datasource proxy.
package loki

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/pkg/tools"
	"github.com/perses/mcp-server/pkg/tools/internal/dsproxy"
	"github.com/perses/mcp-server/pkg/tools/resource"
	apiClient "github.com/perses/perses/pkg/client/api/v1"
	"github.com/prometheus/common/model"
)

const (
	ListLabelNamesToolName  = "perses_list_loki_label_names"
	ListLabelValuesToolName = "perses_list_loki_label_values"
	TopStreamsToolName      = "perses_top_loki_streams"

	apiPath             = "loki/api/v1/"
	defaultSince        = "1h"
	defaultListLimit    = 100
	maxListLimit        = 500
	defaultStreamsLimit = 10
	maxStreamsLimit     = 50
	labelPattern        = "^[a-zA-Z_][a-zA-Z0-9_]*$"
)

var (
	labelName = regexp.MustCompile(labelPattern)
	// Check that a selector is a single {...} block before putting it inside
	// count_over_time. Loki validates the matchers inside the block.
	streamSelector = regexp.MustCompile(`^\{(?:[^{}"\x60]|"(?:[^"\\]|\\.)*"|\x60[^\x60]*\x60)+\}$`)
)

type loki struct {
	client   apiClient.ClientInterface
	resolver *dsproxy.Resolver[dsproxy.Ref]
	now      func() time.Time
}

func New(client apiClient.ClientInterface) resource.Resource {
	return &loki{client: client, resolver: dsproxy.NewResolver(client, "LokiDatasource", "Loki", resolveDatasource), now: time.Now}
}

func (*loki) Create() *tools.Tool { return nil }
func (*loki) Update() *tools.Tool { return nil }
func (*loki) Delete() *tools.Tool { return nil }
func (*loki) List() *tools.Tool   { return nil }
func (*loki) Get() *tools.Tool    { return nil }

func (l *loki) GetTools() []*tools.Tool {
	labels := inputProperties(defaultListLimit, maxListLimit)
	labels["search"] = stringSchema("Case-insensitive substring filter.")
	values := inputProperties(defaultListLimit, maxListLimit)
	values["search"] = stringSchema("Case-insensitive substring filter.")
	values["label"] = &jsonschema.Schema{Type: tools.SchemaTypeString, Pattern: labelPattern, Description: "Label name, e.g. app."}

	return []*tools.Tool{
		readOnlyTool(ListLabelNamesToolName, "List the label names of a Loki datasource. Use this to discover labels for LogQL stream selectors.",
			labels, nil, l.listLabelNames),
		readOnlyTool(ListLabelValuesToolName, "List the values of a Loki label. Use match to restrict the values to specific streams.",
			values, []string{"label"}, l.listLabelValues),
		readOnlyTool(TopStreamsToolName, "Rank Loki streams by log entry count over a time window. Returns stream labels and counts. Discover a stream selector with the Loki label tools first.",
			inputProperties(defaultStreamsLimit, maxStreamsLimit), []string{"match"}, l.topStreams),
	}
}

func readOnlyTool[I, O any](name, description string, properties map[string]*jsonschema.Schema, required []string, run func(context.Context, I) (O, error)) *tools.Tool {
	tool := &mcp.Tool{
		Name:        name,
		Description: description,
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
		InputSchema: &jsonschema.Schema{
			Type:                 tools.SchemaTypeObject,
			Properties:           properties,
			Required:             required,
			AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
		},
	}
	return &tools.Tool{
		MCPTool:      tool,
		ResourceType: tools.LokiResource,
		RegisterWith: func(server *mcp.Server) {
			mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input I) (*mcp.CallToolResult, any, error) { //nolint:unparam
				output, err := run(ctx, input)
				if err != nil {
					return nil, nil, err
				}
				result, err := tools.JSONResult(output)
				return result, nil, err
			})
		},
	}
}

func stringSchema(description string) *jsonschema.Schema {
	return &jsonschema.Schema{Type: tools.SchemaTypeString, Description: description}
}

func inputProperties(defaultLimit, maxLimit int) map[string]*jsonschema.Schema {
	name := func(description string) *jsonschema.Schema {
		return &jsonschema.Schema{
			Type: tools.SchemaTypeString, Pattern: tools.PatternResourceName, MaxLength: new(75),
			Not: &jsonschema.Schema{Enum: []any{".", ".."}}, Description: description,
		}
	}
	return map[string]*jsonschema.Schema{
		"datasource": {
			Type:        tools.SchemaTypeObject,
			Description: "Loki datasource. Omit its name to use the project default, then the global default.",
			Properties: map[string]*jsonschema.Schema{
				"name":    name("Datasource name."),
				"project": name("Project of a project datasource. Omit for a global datasource."),
			},
			AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
		},
		"match": stringSchema(`Single LogQL stream selector, e.g. {app="nginx"}.`),
		"since": stringSchema("Length of the time window, e.g. 15m or 1d. Defaults to 1h."),
		"end":   stringSchema("End of the time window in RFC 3339. Defaults to now."),
		"limit": {
			Type: "integer", Minimum: new(1.0), Maximum: new(float64(maxLimit)),
			Description: fmt.Sprintf("Maximum number of results (default %d, max %d).", defaultLimit, maxLimit),
		},
	}
}

type queryInput struct {
	Datasource *dsproxy.Ref `json:"datasource,omitempty"`
	Match      string       `json:"match,omitempty"`
	Since      string       `json:"since,omitempty"`
	End        string       `json:"end,omitempty"`
	Limit      int          `json:"limit,omitempty"`
}

type listInput struct {
	queryInput
	Search string `json:"search,omitempty"`
}

type labelValuesInput struct {
	listInput
	Label string `json:"label"`
}

type window struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type page struct {
	Total     int  `json:"total"`
	Returned  int  `json:"returned"`
	Truncated bool `json:"truncated"`
}

type labelsOutput struct {
	Datasource dsproxy.Ref `json:"datasource"`
	Labels     []string    `json:"labels"`
	page
}

type valuesOutput struct {
	Datasource dsproxy.Ref `json:"datasource"`
	Label      string      `json:"label"`
	Values     []string    `json:"values"`
	page
}

type stream struct {
	Labels model.Metric `json:"labels"`
	Count  int64        `json:"count"`
}

type streamsOutput struct {
	Datasource dsproxy.Ref `json:"datasource"`
	TimeRange  window      `json:"timeRange"`
	Streams    []stream    `json:"streams"`
	Returned   int         `json:"returned"`
	Warnings   []string    `json:"warnings,omitempty"`
}

func (input queryInput) timeWindow(now time.Time) (window, model.Duration, error) {
	since := input.Since
	if since == "" {
		since = defaultSince
	}
	duration, err := model.ParseDuration(since)
	if err != nil || duration <= 0 {
		return window{}, 0, fmt.Errorf("invalid since %q: use a positive duration such as 15m, 1h or 1d", since)
	}
	end := now
	if input.End != "" {
		end, err = time.Parse(time.RFC3339, input.End)
		if err != nil {
			return window{}, 0, fmt.Errorf("invalid end %q: use RFC 3339", input.End)
		}
	}
	return window{Start: end.Add(-time.Duration(duration)).UTC().Format(time.RFC3339Nano), End: end.UTC().Format(time.RFC3339Nano)}, duration, nil
}

func (l *loki) listLabelNames(ctx context.Context, input listInput) (*labelsOutput, error) {
	ref, labels, resultPage, err := l.list(ctx, input, apiPath+"labels")
	if err != nil {
		return nil, err
	}
	return &labelsOutput{Datasource: ref, Labels: labels, page: resultPage}, nil
}

func (l *loki) listLabelValues(ctx context.Context, input labelValuesInput) (*valuesOutput, error) {
	if !labelName.MatchString(input.Label) {
		return nil, fmt.Errorf("invalid Loki label name %q", input.Label)
	}
	ref, values, resultPage, err := l.list(ctx, input.listInput, apiPath+"label/"+input.Label+"/values")
	if err != nil {
		return nil, err
	}
	return &valuesOutput{Datasource: ref, Label: input.Label, Values: values, page: resultPage}, nil
}

func (l *loki) list(ctx context.Context, input listInput, path string) (dsproxy.Ref, []string, page, error) {
	timeRange, _, err := input.timeWindow(l.now())
	if err != nil {
		return dsproxy.Ref{}, nil, page{}, err
	}
	params := url.Values{"start": {timeRange.Start}, "end": {timeRange.End}}
	if match := strings.TrimSpace(input.Match); match != "" {
		if !streamSelector.MatchString(match) {
			return dsproxy.Ref{}, nil, page{}, fmt.Errorf("match must be a single LogQL stream selector, e.g. {app=\"nginx\"}")
		}
		params.Set("query", match)
	}
	ref, result, err := query[[]string](ctx, l, input.Datasource, path, params)
	if err != nil {
		return dsproxy.Ref{}, nil, page{}, err
	}
	search := strings.ToLower(input.Search)
	values := slices.DeleteFunc(result.Data, func(value string) bool { return !strings.Contains(strings.ToLower(value), search) })
	slices.Sort(values)
	values = slices.Compact(values)
	if values == nil {
		values = []string{}
	}
	returned := min(resultLimit(input.Limit, defaultListLimit, maxListLimit), len(values))
	return ref, values[:returned], page{Total: len(values), Returned: returned, Truncated: returned < len(values)}, nil
}

func (l *loki) topStreams(ctx context.Context, input queryInput) (*streamsOutput, error) {
	match := strings.TrimSpace(input.Match)
	if !streamSelector.MatchString(match) {
		return nil, fmt.Errorf("match must be a single LogQL stream selector, e.g. {app=\"nginx\"}")
	}
	timeRange, duration, err := input.timeWindow(l.now())
	if err != nil {
		return nil, err
	}
	limit := resultLimit(input.Limit, defaultStreamsLimit, maxStreamsLimit)
	expression := fmt.Sprintf("topk(%d, count_over_time(%s[%s]))", limit, match, duration)
	params := url.Values{"query": {expression}, "time": {timeRange.End}}
	ref, result, err := query[vectorData](ctx, l, input.Datasource, apiPath+"query", params)
	if err != nil {
		return nil, err
	}
	data := result.Data
	if data.ResultType != "vector" || data.Result == nil {
		return nil, fmt.Errorf("expected a Loki instant query vector from %s", ref)
	}
	streams := make([]stream, 0, len(data.Result))
	for _, sample := range data.Result {
		var value *model.SampleValue
		if sample.Metric == nil || len(sample.Value) != 2 || json.Unmarshal(sample.Value[1], &value) != nil || value == nil {
			return nil, fmt.Errorf("invalid Loki stream count from %s", ref)
		}
		count := float64(*value)
		if count < 0 || count >= float64(math.MaxInt64) || count != math.Trunc(count) {
			return nil, fmt.Errorf("invalid Loki stream count from %s", ref)
		}
		streams = append(streams, stream{Labels: sample.Metric, Count: int64(count)})
	}
	slices.SortStableFunc(streams, func(a, b stream) int { return cmp.Compare(b.Count, a.Count) })
	streams = streams[:min(limit, len(streams))]
	return &streamsOutput{Datasource: ref, TimeRange: timeRange, Streams: streams, Returned: len(streams), Warnings: result.Warnings}, nil
}

func resultLimit(limit, defaultLimit, maxLimit int) int {
	if limit <= 0 {
		return defaultLimit
	}
	return min(limit, maxLimit)
}
