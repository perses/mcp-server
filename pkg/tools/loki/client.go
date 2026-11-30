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

package loki

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/perses/mcp-server/pkg/tools/internal/dsproxy"
	"github.com/perses/spec/go/datasource"
	"github.com/prometheus/common/model"
)

func resolveDatasource(ref dsproxy.Ref, spec datasource.Spec) (dsproxy.Ref, error) {
	body, err := json.Marshal(spec.Plugin.Spec)
	if err != nil {
		return dsproxy.Ref{}, fmt.Errorf("error reading the plugin spec of %s: %w", ref, err)
	}
	var plugin datasource.HTTPDatasourceSpec
	if err := json.Unmarshal(body, &plugin); err != nil {
		return dsproxy.Ref{}, fmt.Errorf("invalid plugin spec of %s: %w", ref, err)
	}
	if plugin.Proxy == nil {
		return dsproxy.Ref{}, dsproxy.DirectURLError(ref)
	}
	return ref, nil
}

type vectorData struct {
	ResultType string `json:"resultType"`
	Result     []struct {
		Metric model.Metric      `json:"metric"`
		Value  []json.RawMessage `json:"value"`
	} `json:"result"`
}

type queryResponse[T any] struct {
	Status   string   `json:"status"`
	Error    string   `json:"error"`
	Warnings []string `json:"warnings"`
	Data     T        `json:"data"`
}

func query[T any](ctx context.Context, l *loki, input *dsproxy.Ref, path string, params url.Values) (dsproxy.Ref, queryResponse[T], error) {
	var result queryResponse[T]
	ref, err := l.resolver.Resolve(input)
	if err != nil {
		return ref, result, err
	}
	address, client, err := dsproxy.NewClient(l.client.RESTClient(), ref, nil)
	if err != nil {
		return ref, result, err
	}
	address.Path += path
	queryParams := address.Query()
	for key, values := range params {
		queryParams[key] = values
	}
	address.RawQuery = queryParams.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return ref, result, err
	}
	if err := readQuery(client, req, &result); err != nil {
		return ref, result, fmt.Errorf("error querying %s: %w", ref, err)
	}
	return ref, result, nil
}

func readQuery[T any](client *http.Client, req *http.Request, result *queryResponse[T]) error {
	// #nosec G704 -- the URL is built from the configured Perses base URL and the datasource proxy path.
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
		body, err := io.ReadAll(io.LimitReader(resp.Body, dsproxy.MaxBodyBytes))
		if err != nil {
			return err
		}
		return &dsproxy.HTTPError{Status: resp.Status, Message: dsproxy.ErrorMessage(body)}
	}
	body, err := io.ReadAll(resp.Body)
	if errors.Is(err, dsproxy.ErrResponseTooLarge) {
		return fmt.Errorf("%w: narrow match or shorten since", err)
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, result); err != nil {
		return fmt.Errorf("invalid Loki response: %w", err)
	}
	if result.Status != "success" {
		return fmt.Errorf("query failed: %s", dsproxy.ErrorMessage([]byte(result.Error)))
	}
	return nil
}
