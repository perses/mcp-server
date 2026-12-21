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

// Package client queries the Loki HTTP API of a Loki datasource through the Perses proxy.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/perses/mcp-server/sdk/toolset"
	datasourceSpec "github.com/perses/spec/go/datasource"
	"github.com/prometheus/common/model"
)

const (
	// PluginKind is the plugin kind of the Loki datasources.
	PluginKind = "LokiDatasource"
	// LabelNamePattern is the pattern of the Loki label names.
	LabelNamePattern = "^[a-zA-Z_][a-zA-Z0-9_]*$"

	apiPath = "loki/api/v1/"
)

var labelName = regexp.MustCompile(LabelNamePattern)

// IsValidLabelName reports whether name is a valid Loki label name.
func IsValidLabelName(name string) bool {
	return labelName.MatchString(name)
}

// Parse reads the plugin spec of a Loki datasource. The datasource must have a proxy. Loki datasources have no
// settings: it returns nil.
func Parse(ref toolset.Ref, pluginSpec json.RawMessage) (any, error) {
	var plugin datasourceSpec.HTTPDatasourceSpec
	if err := json.Unmarshal(pluginSpec, &plugin); err != nil {
		return nil, fmt.Errorf("invalid plugin spec of %s: %w", ref, err)
	}
	if plugin.Proxy == nil {
		return nil, toolset.DirectURLError(ref)
	}
	return nil, nil
}

// Response is the envelope of the responses of the Loki API.
type Response[T any] struct {
	Status   string   `json:"status"`
	Error    string   `json:"error"`
	Warnings []string `json:"warnings"`
	Data     T        `json:"data"`
}

// QueryData is the data of an instant query response. The samples are decoded for a vector result only.
type QueryData struct {
	ResultType string   `json:"resultType"`
	Result     []Sample `json:"result"`
}

// Sample is a sample of a vector: Value is [timestamp, "value"].
type Sample struct {
	Metric model.Metric      `json:"metric"`
	Value  []json.RawMessage `json:"value"`
}

// Client queries the Loki API of a datasource.
type Client struct {
	datasource toolset.Datasource
	httpClient *http.Client
}

// New returns a client of the Loki API of a resolved datasource.
func New(ds toolset.Datasource) *Client {
	return &Client{datasource: ds, httpClient: ds.HTTPClient()}
}

// LabelNames returns the label names of the streams between start and end, matching the stream selector match when
// it isn't empty.
func (c *Client) LabelNames(ctx context.Context, start, end time.Time, match string) (*Response[[]string], error) {
	return Get[[]string](ctx, c, "labels", rangeParams(start, end, match))
}

// LabelValues returns the values of a label of the streams between start and end, matching the stream selector match
// when it isn't empty.
func (c *Client) LabelValues(ctx context.Context, label string, start, end time.Time, match string) (*Response[[]string], error) {
	if !IsValidLabelName(label) {
		return nil, fmt.Errorf("invalid Loki label name %q", label)
	}
	return Get[[]string](ctx, c, "label/"+label+"/values", rangeParams(start, end, match))
}

// Query runs an instant LogQL query at time at.
func (c *Client) Query(ctx context.Context, query string, at time.Time) (*Response[QueryData], error) {
	return Get[QueryData](ctx, c, "query", url.Values{"query": {query}, "time": {formatTime(at)}})
}

// Get sends a GET request to a path of the Loki API, relative to loki/api/v1/, and decodes its response. It fails
// on an error response or envelope.
func Get[T any](ctx context.Context, c *Client, path string, params url.Values) (*Response[T], error) {
	address := c.datasource.URL(apiPath + path)
	query := address.Query()
	for key, values := range params {
		query[key] = values
	}
	address.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil, err
	}
	var result Response[T]
	if err := read(c.httpClient, req, &result); err != nil {
		return nil, fmt.Errorf("error querying %s: %w", c.datasource.Ref(), err)
	}
	return &result, nil
}

func read[T any](client *http.Client, req *http.Request, result *Response[T]) error {
	// #nosec G704 -- the client of the datasource only sends the requests to its Perses proxy.
	resp, err := client.Do(req)
	if err != nil {
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			return requestErr.Err
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		body, err := io.ReadAll(io.LimitReader(resp.Body, toolset.MaxBodyBytes))
		if err != nil {
			return err
		}
		return &toolset.HTTPError{Status: resp.Status, Message: toolset.ErrorMessage(body)}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, result); err != nil {
		return fmt.Errorf("invalid Loki response: %w", err)
	}
	if result.Status != "success" {
		return fmt.Errorf("query failed: %s", toolset.ErrorMessage([]byte(result.Error)))
	}
	return nil
}

func rangeParams(start, end time.Time, match string) url.Values {
	params := url.Values{"start": {formatTime(start)}, "end": {formatTime(end)}}
	if match != "" {
		params.Set("query", match)
	}
	return params
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}
