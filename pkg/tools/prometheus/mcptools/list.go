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

package mcptools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/perses/mcp-server/pkg/tools/prometheus/client"
	"github.com/perses/mcp-server/sdk/toolset"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"
)

const (
	defaultMetricsLimit = 200
	// defaultMetadataMetricsLimit is the default limit of metric names listed with their metadata, which are larger.
	defaultMetadataMetricsLimit = 50
	// maxMetadataMetricsLimit caps the metric names listed with their metadata, which may be looked up one by one
	// (up to 2 requests each).
	maxMetadataMetricsLimit = 50
	defaultLabelsLimit      = 200
	defaultValuesLimit      = 100
	maxListLimit            = 1000
	maxMetadataMetrics      = 20
	// metadataConcurrency is the number of metadata requests sent at the same time.
	metadataConcurrency = 8
	// maxHelpLength caps the help of metrics listed with their metadata.
	maxHelpLength = 80
)

// selectors are series selectors (match[]), given as a list or as a single selector.
type selectors []string

func (s *selectors) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*s = nil
		if single != "" {
			*s = selectors{single}
		}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*s = list
	return nil
}

type listMetricNamesInput struct {
	Match           selectors       `json:"match,omitempty"`
	Search          string          `json:"search,omitempty"`
	TimeRange       *TimeRangeInput `json:"time_range,omitempty"`
	Limit           int             `json:"limit,omitempty"`
	IncludeMetadata bool            `json:"include_metadata,omitempty"`
}

type listLabelNamesInput struct {
	Match     selectors       `json:"match,omitempty"`
	TimeRange *TimeRangeInput `json:"time_range,omitempty"`
	Limit     int             `json:"limit,omitempty"`
}

type listLabelValuesInput struct {
	Label     string          `json:"label"`
	Match     selectors       `json:"match,omitempty"`
	Search    string          `json:"search,omitempty"`
	TimeRange *TimeRangeInput `json:"time_range,omitempty"`
	Limit     int             `json:"limit,omitempty"`
}

type getMetricMetadataInput struct {
	Metrics []string `json:"metrics"`
}

// page tells which part of a list is returned.
type page struct {
	Total     int  `json:"total"`
	Returned  int  `json:"returned"`
	Truncated bool `json:"truncated"`
}

type metricInfo struct {
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
	Help string `json:"help,omitempty"`
}

type metricNamesOutput struct {
	Datasource toolset.Ref `json:"datasource"`
	page
	// Metrics holds names, or metricInfo with include_metadata.
	Metrics  any      `json:"metrics"`
	Warnings []string `json:"warnings,omitempty"`
}

type labelNamesOutput struct {
	Datasource toolset.Ref `json:"datasource"`
	page
	Labels   []string `json:"labels"`
	Warnings []string `json:"warnings,omitempty"`
}

type labelValuesOutput struct {
	Datasource toolset.Ref `json:"datasource"`
	Label      string      `json:"label"`
	page
	Values   []string `json:"values"`
	Warnings []string `json:"warnings,omitempty"`
}

type metricMetadataOutput struct {
	Datasource toolset.Ref              `json:"datasource"`
	Metadata   map[string][]v1.Metadata `json:"metadata"`
	Missing    []string                 `json:"missing"`
	Warnings   []string                 `json:"warnings,omitempty"`
}

// listing is the result of a label names or label values request.
type listing struct {
	datasource toolset.Datasource
	values     []string
	warnings   []string
}

// listRequest is a request for label names or label values.
type listRequest struct {
	// label is the label whose values are listed: the label names are listed when it is empty.
	label     string
	match     selectors
	timeRange *TimeRangeInput
	// search keeps the values that contain it (ignoring case) when it is set.
	search string
}

// list resolves the time range and the datasource, then lists the label names or the values of a label.
func list(ctx context.Context, env toolset.Env, request listRequest) (*listing, error) {
	label, match, search := request.label, request.match, request.search
	start, end, _, err := ResolveTimeRange(request.timeRange, env.Now())
	if err != nil {
		return nil, err
	}
	datasource, err := env.Datasource(ctx)
	if err != nil {
		return nil, err
	}
	promAPI, err := client.NewAPI(datasource)
	if err != nil {
		return nil, err
	}
	var values []string
	var warnings v1.Warnings
	var infos v1.Infos
	if label == "" {
		var names model.LabelNames
		names, warnings, infos, err = promAPI.LabelNames(ctx, match, start, end)
		for _, name := range names {
			values = append(values, string(name))
		}
	} else {
		var labelValues model.LabelValues
		labelValues, warnings, infos, err = promAPI.LabelValues(ctx, escapeLabelName(label), match, start, end)
		for _, value := range labelValues {
			values = append(values, string(value))
		}
	}
	if errors.Is(err, toolset.ErrResponseTooLarge) {
		return nil, errListTooLarge
	}
	if err != nil {
		return nil, client.APIError(datasource.Ref(), err)
	}
	if search != "" {
		search = strings.ToLower(search)
		values = slices.DeleteFunc(values, func(value string) bool { return !strings.Contains(strings.ToLower(value), search) })
	}
	if values == nil {
		values = []string{}
	}
	settings, err := client.SettingsOf(datasource)
	if err != nil {
		return nil, err
	}
	allWarnings := append(settings.Warnings(datasource.Ref()), warnings...)
	return &listing{datasource: datasource, values: values, warnings: append(allWarnings, infos...)}, nil
}

// errListTooLarge asks to narrow a list that Prometheus returns over toolset.MaxBodyBytes: search can't, as it filters the list
// once received.
var errListTooLarge = errors.New("the list is too large (over 1 MiB): narrow it with match, e.g. " +
	"{__name__=~\".*memory.*\"} or {job=\"node\"}, or a shorter time_range")

// escapeLabelName returns the name of a label in the path of the label values endpoint, where the Prometheus client
// puts it as is. A name that is not a legacy label name (e.g. http.method or http:method) is escaped as Prometheus
// documents it (U__http_2e_method), which is required for '/' and matches the allowedEndpoints patterns of the Perses
// proxy ([a-zA-Z0-9_-]+): ':' is escaped too, unlike in model.EscapeName where it is valid in metric names. Prometheus
// unescapes every name starting with U__, so such a name is always escaped to be read back unchanged.
func escapeLabelName(label string) string {
	if model.LegacyValidation.IsValidLabelName(label) && !strings.HasPrefix(label, "U__") {
		return label
	}
	var escaped strings.Builder
	escaped.WriteString("U__")
	for i, r := range label {
		switch {
		case r == '_':
			escaped.WriteString("__")
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9' && i > 0):
			escaped.WriteRune(r)
		case !utf8.ValidRune(r):
			escaped.WriteString("_FFFD_")
		default:
			fmt.Fprintf(&escaped, "_%x_", r)
		}
	}
	return escaped.String()
}

// firstPage returns the first limit values (defaultLimit when limit is not set) and the page they form.
func firstPage(values []string, limit, defaultLimit int) ([]string, page) {
	if limit <= 0 {
		limit = defaultLimit
	}
	returned := values[:min(limit, maxListLimit, len(values))]
	return returned, page{Total: len(values), Returned: len(returned), Truncated: len(returned) < len(values)}
}

func listMetricNames(ctx context.Context, env toolset.Env, input listMetricNamesInput) (any, error) {
	names, err := list(ctx, env, listRequest{
		label: model.MetricNameLabel, match: input.Match, timeRange: input.TimeRange, search: input.Search,
	})
	if err != nil {
		return nil, err
	}
	limit, defaultLimit := input.Limit, defaultMetricsLimit
	if input.IncludeMetadata {
		defaultLimit = defaultMetadataMetricsLimit
		if limit > maxMetadataMetricsLimit {
			limit = maxMetadataMetricsLimit
		}
	}
	returned, namesPage := firstPage(names.values, limit, defaultLimit)
	output := &metricNamesOutput{Datasource: names.datasource.Ref(), page: namesPage, Metrics: returned, Warnings: names.warnings}
	if input.IncludeMetadata {
		var metadata map[string][]v1.Metadata
		var metadataErr error
		if len(returned) > 0 {
			metadata, metadataErr = fetchMetadata(ctx, names.datasource, "")
			if errors.Is(metadataErr, client.ErrTooMuchData) {
				// The metadata of all the metrics is too large: only the returned metrics are looked up.
				metadata, metadataErr = lookupMetadata(ctx, names.datasource, returned)
			}
		}
		if metadataErr != nil {
			output.Warnings = append(output.Warnings, fmt.Sprintf("metadata unavailable (%s): use %s for specific metrics",
				metadataErr, GetMetricMetadataToolName))
		}
		infos := make([]metricInfo, 0, len(returned))
		for _, name := range returned {
			info := metricInfo{Name: name}
			if entries := findMetadata(metadata, name); len(entries) > 0 {
				info.Type = string(entries[0].Type)
				info.Help = shortenHelp(entries[0].Help)
			}
			infos = append(infos, info)
		}
		output.Metrics = infos
	}
	return output, nil
}

func listLabelNames(ctx context.Context, env toolset.Env, input listLabelNamesInput) (any, error) {
	labels, err := list(ctx, env, listRequest{match: input.Match, timeRange: input.TimeRange})
	if err != nil {
		return nil, err
	}
	returned, labelsPage := firstPage(labels.values, input.Limit, defaultLabelsLimit)
	return &labelNamesOutput{Datasource: labels.datasource.Ref(), page: labelsPage, Labels: returned, Warnings: labels.warnings}, nil
}

func listLabelValues(ctx context.Context, env toolset.Env, input listLabelValuesInput) (any, error) {
	values, err := list(ctx, env, listRequest{
		label: input.Label, match: input.Match, timeRange: input.TimeRange, search: input.Search,
	})
	if err != nil {
		return nil, err
	}
	returned, valuesPage := firstPage(values.values, input.Limit, defaultValuesLimit)
	return &labelValuesOutput{Datasource: values.datasource.Ref(), Label: input.Label, page: valuesPage, Values: returned, Warnings: values.warnings}, nil
}

// suffixTypes are the suffixes of the series of a metric family, with the types of the families that have them, as
// Prometheus matches metadata (metadataForMetric of its search API). A _created series isn't matched: it holds a
// timestamp, not a value of the family type.
var suffixTypes = map[string][]v1.MetricType{
	"_total":  {v1.MetricTypeCounter},
	"_bucket": {v1.MetricTypeHistogram, v1.MetricTypeGaugeHistogram},
	"_count":  {v1.MetricTypeHistogram, v1.MetricTypeGaugeHistogram, v1.MetricTypeSummary},
	"_sum":    {v1.MetricTypeHistogram, v1.MetricTypeGaugeHistogram, v1.MetricTypeSummary},
	"_gcount": {v1.MetricTypeGaugeHistogram},
	"_gsum":   {v1.MetricTypeGaugeHistogram},
	"_info":   {v1.MetricTypeInfo},
}

// familyName returns the metric family that a series may belong to, e.g. http_requests for http_requests_total, and
// the types of the families with series of this suffix. As in Prometheus, a family name that already ends with _total
// or _info has a series of the same name (text format): x_total_total isn't a series of the family x_total.
func familyName(name string) (string, []v1.MetricType, bool) {
	i := strings.LastIndexByte(name, '_')
	if i <= 0 {
		return "", nil, false
	}
	family, suffix := name[:i], name[i:]
	types, found := suffixTypes[suffix]
	if !found || ((suffix == "_total" || suffix == "_info") && strings.HasSuffix(family, suffix)) {
		return "", nil, false
	}
	return family, types, true
}

// findMetadata returns the metadata of a metric: its own, else the metadata of its family when the type of the
// family has series with this suffix (e.g. a histogram for _bucket, a counter for _total).
func findMetadata(metadata map[string][]v1.Metadata, name string) []v1.Metadata {
	if entries := metadata[name]; len(entries) > 0 {
		return entries
	}
	family, types, ok := familyName(name)
	if !ok {
		return nil
	}
	var entries []v1.Metadata
	for _, entry := range metadata[family] {
		if slices.Contains(types, entry.Type) {
			entries = append(entries, entry)
		}
	}
	return entries
}

func shortenHelp(help string) string {
	runes := []rune(help)
	if len(runes) <= maxHelpLength {
		return help
	}
	return strings.TrimSpace(string(runes[:maxHelpLength-1])) + "…"
}

// fetchMetadata returns the metadata of a metric, or of all the metrics when metric is empty.
func fetchMetadata(ctx context.Context, datasource toolset.Datasource, metric string) (map[string][]v1.Metadata, error) {
	promAPI, err := client.NewAPI(datasource)
	if err != nil {
		return nil, err
	}
	metadata, err := promAPI.Metadata(ctx, metric, "")
	if err != nil {
		return nil, client.APIError(datasource.Ref(), err)
	}
	return metadata, nil
}

// metricMetadata returns the metadata of a metric, looked up under its own name first, then under its family name.
func metricMetadata(ctx context.Context, datasource toolset.Datasource, metric string) ([]v1.Metadata, error) {
	metadata, err := fetchMetadata(ctx, datasource, metric)
	if err != nil {
		return nil, err
	}
	if entries := metadata[metric]; len(entries) > 0 {
		return entries, nil
	}
	family, _, ok := familyName(metric)
	if !ok {
		return nil, nil
	}
	if metadata, err = fetchMetadata(ctx, datasource, family); err != nil {
		return nil, err
	}
	return findMetadata(metadata, metric), nil
}

// lookupMetadata looks up the metadata of each metric (metricMetadata), metadataConcurrency at a time, and returns
// the metadata found by metric name. The first error cancels the lookups in progress and is returned.
func lookupMetadata(ctx context.Context, datasource toolset.Datasource, metrics []string) (map[string][]v1.Metadata, error) {
	results := make([][]v1.Metadata, len(metrics))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(metadataConcurrency)
	for i, metric := range metrics {
		group.Go(func() error {
			var err error
			results[i], err = metricMetadata(ctx, datasource, metric)
			return err
		})
	}
	// The lookups write results from their goroutines: it can only be read once all of them have returned.
	if err := group.Wait(); err != nil {
		return nil, err
	}
	metadata := make(map[string][]v1.Metadata, len(metrics))
	for i, metric := range metrics {
		if len(results[i]) > 0 {
			metadata[metric] = results[i]
		}
	}
	return metadata, nil
}

func getMetricMetadata(ctx context.Context, env toolset.Env, input getMetricMetadataInput) (any, error) {
	if len(input.Metrics) > maxMetadataMetrics {
		return nil, fmt.Errorf("too many metrics: at most %d per call", maxMetadataMetrics)
	}
	datasource, err := env.Datasource(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := client.SettingsOf(datasource)
	if err != nil {
		return nil, err
	}
	metadata, err := lookupMetadata(ctx, datasource, input.Metrics)
	if err != nil {
		return nil, err
	}
	output := &metricMetadataOutput{Datasource: datasource.Ref(), Metadata: metadata, Missing: []string{}, Warnings: settings.Warnings(datasource.Ref())}
	for _, metric := range input.Metrics {
		if _, found := metadata[metric]; !found {
			output.Missing = append(output.Missing, metric)
		}
	}
	return output, nil
}
