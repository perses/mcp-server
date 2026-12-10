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

// Package mcptools provides the MCP tools of the Loki datasources: label discovery and stream summaries.
package mcptools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/pkg/tools/loki/client"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/prometheus/common/model"
)

// Name is the name of the toolset: the resource that enables its tools.
const Name = "loki"

const (
	ListLabelNamesToolName  = "perses_list_loki_label_names"
	ListLabelValuesToolName = "perses_list_loki_label_values"
	TopStreamsToolName      = "perses_top_loki_streams"

	defaultSince        = "1h"
	defaultListLimit    = 100
	maxListLimit        = 500
	defaultStreamsLimit = 10
	maxStreamsLimit     = 50
)

// Check that a selector is a single {...} block before putting it inside count_over_time. Loki validates the matchers
// inside the block.
var streamSelector = regexp.MustCompile(`^\{(?:[^{}"\x60]|"(?:[^"\\]|\\.)*"|\x60[^\x60]*\x60)+\}$`)

// Toolset returns the toolset of the Loki datasources.
func Toolset() *toolset.Toolset {
	labels := inputProperties(defaultListLimit, maxListLimit)
	labels["search"] = stringSchema("Case-insensitive substring filter.")
	values := inputProperties(defaultListLimit, maxListLimit)
	values["search"] = stringSchema("Case-insensitive substring filter.")
	values["label"] = &jsonschema.Schema{Type: "string", Pattern: client.LabelNamePattern, Description: "Label name, e.g. app."}

	return &toolset.Toolset{
		Name:        Name,
		Kind:        client.PluginKind,
		DisplayName: "Loki",
		Parse:       client.Parse,
		Tools: []toolset.Tool{
			toolset.NewTool(readOnlyTool(ListLabelNamesToolName, "List the label names of a Loki datasource. Use this to discover labels for LogQL stream selectors.",
				labels, nil), listLabelNames),
			toolset.NewTool(readOnlyTool(ListLabelValuesToolName, "List the values of a Loki label. Use match to restrict the values to specific streams.",
				values, []string{"label"}), listLabelValues),
			toolset.NewTool(readOnlyTool(TopStreamsToolName, "Rank Loki streams by log entry count over a time window. Returns stream labels and counts. Discover a stream selector with the Loki label tools first.",
				inputProperties(defaultStreamsLimit, maxStreamsLimit), []string{"match"}), topStreams),
		},
	}
}

func readOnlyTool(name, description string, properties map[string]*jsonschema.Schema, required []string) *mcp.Tool {
	return &mcp.Tool{
		Name:        name,
		Description: description,
		Annotations: toolset.ReadOnlyAnnotations(""),
		InputSchema: &jsonschema.Schema{
			Type:                 "object",
			Properties:           properties,
			Required:             required,
			AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
		},
	}
}

func stringSchema(description string) *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Description: description}
}

func inputProperties(defaultLimit, maxLimit int) map[string]*jsonschema.Schema {
	return map[string]*jsonschema.Schema{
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
	Match string `json:"match,omitempty"`
	Since string `json:"since,omitempty"`
	End   string `json:"end,omitempty"`
	Limit int    `json:"limit,omitempty"`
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
	Datasource toolset.Ref `json:"datasource"`
	Labels     []string    `json:"labels"`
	page
}

type valuesOutput struct {
	Datasource toolset.Ref `json:"datasource"`
	Label      string      `json:"label"`
	Values     []string    `json:"values"`
	page
}

type stream struct {
	Labels model.Metric `json:"labels"`
	Count  int64        `json:"count"`
}

type streamsOutput struct {
	Datasource toolset.Ref `json:"datasource"`
	TimeRange  window      `json:"timeRange"`
	Streams    []stream    `json:"streams"`
	Returned   int         `json:"returned"`
	Warnings   []string    `json:"warnings,omitempty"`
}

// timeWindow returns the start and the end of the time window of the input, and its length.
func (input queryInput) timeWindow(now time.Time) (time.Time, time.Time, model.Duration, error) {
	since := input.Since
	if since == "" {
		since = defaultSince
	}
	duration, err := model.ParseDuration(since)
	if err != nil || duration <= 0 {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("invalid since %q: use a positive duration such as 15m, 1h or 1d", since)
	}
	end := now
	if input.End != "" {
		end, err = time.Parse(time.RFC3339, input.End)
		if err != nil {
			return time.Time{}, time.Time{}, 0, fmt.Errorf("invalid end %q: use RFC 3339", input.End)
		}
	}
	return end.Add(-time.Duration(duration)), end, duration, nil
}

func listLabelNames(ctx context.Context, env toolset.Env, input listInput) (any, error) {
	ref, labels, resultPage, err := list(ctx, env, input, func(c *client.Client, start, end time.Time, match string) (*client.Response[[]string], error) {
		return c.LabelNames(ctx, start, end, match)
	})
	if err != nil {
		return nil, err
	}
	return &labelsOutput{Datasource: ref, Labels: labels, page: resultPage}, nil
}

func listLabelValues(ctx context.Context, env toolset.Env, input labelValuesInput) (any, error) {
	if !client.IsValidLabelName(input.Label) {
		return nil, fmt.Errorf("invalid Loki label name %q", input.Label)
	}
	ref, values, resultPage, err := list(ctx, env, input.listInput, func(c *client.Client, start, end time.Time, match string) (*client.Response[[]string], error) {
		return c.LabelValues(ctx, input.Label, start, end, match)
	})
	if err != nil {
		return nil, err
	}
	return &valuesOutput{Datasource: ref, Label: input.Label, Values: values, page: resultPage}, nil
}

type listFunc func(c *client.Client, start, end time.Time, match string) (*client.Response[[]string], error)

func list(ctx context.Context, env toolset.Env, input listInput, get listFunc) (toolset.Ref, []string, page, error) {
	start, end, _, err := input.timeWindow(env.Now())
	if err != nil {
		return toolset.Ref{}, nil, page{}, err
	}
	match := strings.TrimSpace(input.Match)
	if match != "" && !streamSelector.MatchString(match) {
		return toolset.Ref{}, nil, page{}, fmt.Errorf("match must be a single LogQL stream selector, e.g. {app=\"nginx\"}")
	}
	ds, err := env.Datasource(ctx)
	if err != nil {
		return toolset.Ref{}, nil, page{}, err
	}
	result, err := get(client.New(ds), start, end, match)
	if err != nil {
		return toolset.Ref{}, nil, page{}, clientError(err)
	}
	search := strings.ToLower(input.Search)
	values := slices.DeleteFunc(result.Data, func(value string) bool { return !strings.Contains(strings.ToLower(value), search) })
	slices.Sort(values)
	values = slices.Compact(values)
	if values == nil {
		values = []string{}
	}
	returned := min(resultLimit(input.Limit, defaultListLimit, maxListLimit), len(values))
	return ds.Ref(), values[:returned], page{Total: len(values), Returned: returned, Truncated: returned < len(values)}, nil
}

func topStreams(ctx context.Context, env toolset.Env, input queryInput) (any, error) {
	match := strings.TrimSpace(input.Match)
	if !streamSelector.MatchString(match) {
		return nil, fmt.Errorf("match must be a single LogQL stream selector, e.g. {app=\"nginx\"}")
	}
	start, end, duration, err := input.timeWindow(env.Now())
	if err != nil {
		return nil, err
	}
	ds, err := env.Datasource(ctx)
	if err != nil {
		return nil, err
	}
	ref := ds.Ref()
	limit := resultLimit(input.Limit, defaultStreamsLimit, maxStreamsLimit)
	expression := fmt.Sprintf("topk(%d, count_over_time(%s[%s]))", limit, match, duration)
	result, err := client.New(ds).Query(ctx, expression, end)
	if err != nil {
		return nil, clientError(err)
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
	timeRange := window{Start: formatTime(start), End: formatTime(end)}
	return &streamsOutput{Datasource: ref, TimeRange: timeRange, Streams: streams, Returned: len(streams), Warnings: result.Warnings}, nil
}

// clientError returns an error of the Loki client, with a hint to reduce the response when it is too large.
func clientError(err error) error {
	if errors.Is(err, toolset.ErrResponseTooLarge) {
		return fmt.Errorf("%w: narrow match or shorten since", err)
	}
	return err
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func resultLimit(limit, defaultLimit, maxLimit int) int {
	if limit <= 0 {
		return defaultLimit
	}
	return min(limit, maxLimit)
}
