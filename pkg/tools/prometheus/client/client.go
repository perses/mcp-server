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

// Package client is the Go client of the Prometheus HTTP API of a Perses datasource, queried through the Perses
// proxy of the datasource.
package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/prometheus/client_golang/api"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
)

// ErrTooMuchData is returned by APIError when a response exceeds toolset.MaxBodyBytes.
var ErrTooMuchData = errors.New("the query returns too much data (over 1 MiB): aggregate it (sum by, topk) or narrow the label matchers")

// NewAPI returns the Prometheus HTTP API client of a datasource, which applies its Settings. It returns an error when
// the datasource has no Settings (see SettingsOf).
func NewAPI(ds toolset.Datasource) (v1.API, error) {
	settings, err := SettingsOf(ds)
	if err != nil {
		return nil, err
	}
	httpClient := ds.HTTPClient()
	proxy, err := toolset.QueryParamsTransport(httpClient.Transport, settings.QueryParams)
	if err != nil {
		return nil, fmt.Errorf("error creating the Prometheus transport of %s: %w", ds.Ref(), err)
	}
	httpClient.Transport = &prometheusTransport{proxy: proxy}
	client, err := api.NewClient(api.Config{Address: ds.URL("").String(), Client: httpClient})
	if err != nil {
		return nil, fmt.Errorf("error creating the Prometheus client of %s: %w", ds.Ref(), err)
	}
	return v1.NewAPI(client), nil
}

// prometheusTransport preserves Prometheus API errors and the status codes that
// cause the Prometheus client to retry a POST with GET.
type prometheusTransport struct {
	proxy http.RoundTripper
}

func (t *prometheusTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.proxy.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 == 2 || (req.Method == http.MethodPost && isGetFallbackStatus(resp.StatusCode)) {
		return resp, nil
	}
	// The error bodies are only read up to the cap: the error message keeps their beginning.
	body, err := io.ReadAll(io.LimitReader(resp.Body, toolset.MaxBodyBytes))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if _, isPrometheusError := prometheusErrorMessage(body); isPrometheusError {
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return resp, nil
	}
	return nil, &toolset.HTTPError{Status: resp.Status, Message: toolset.ErrorMessage(body)}
}

// isGetFallbackStatus reports whether the Prometheus client retries a POST request with GET after this status.
func isGetFallbackStatus(status int) bool {
	return status == http.StatusForbidden || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented
}

// prometheusErrorMessage returns "<errorType>: <error>" when body is an error of the Prometheus HTTP API.
func prometheusErrorMessage(body []byte) (string, bool) {
	var response struct {
		Status    string `json:"status"`
		ErrorType string `json:"errorType"`
		Error     string `json:"error"`
	}
	if json.Unmarshal(body, &response) != nil || response.Status != "error" {
		return "", false
	}
	return fmt.Sprintf("%s: %s", response.ErrorType, response.Error), true
}

// APIError makes the errors of the Prometheus client readable. Prometheus errors are returned unchanged
// ("bad_data: parse error..."), the other HTTP errors with their status and message.
func APIError(datasource toolset.Ref, err error) error {
	if errors.Is(err, toolset.ErrResponseTooLarge) {
		return ErrTooMuchData
	}
	var promErr *v1.Error
	if errors.As(err, &promErr) {
		if promErr.Detail == "" {
			return promErr
		}
		// The Prometheus client keeps the body of the errors it doesn't decode, e.g. a 503 Prometheus error.
		if message, isPrometheusError := prometheusErrorMessage([]byte(promErr.Detail)); isPrometheusError {
			return errors.New(message)
		}
		return fmt.Errorf("error querying %s: %s: %s", datasource, promErr.Msg, toolset.ErrorMessage([]byte(promErr.Detail)))
	}
	// The HTTP client wraps the errors of the transport with the request URL: keep the status and message only.
	var statusErr *toolset.HTTPError
	if errors.As(err, &statusErr) {
		return fmt.Errorf("error querying %s: %w", datasource, statusErr)
	}
	return fmt.Errorf("error querying %s: %w", datasource, err)
}
