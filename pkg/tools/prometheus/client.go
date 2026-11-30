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

package prometheus

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/perses/mcp-server/pkg/tools/internal/dsproxy"
	"github.com/prometheus/client_golang/api"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
)

const maxBodyBytes = dsproxy.MaxBodyBytes
const maxErrorLength = dsproxy.MaxErrorLength

var errTooMuchData = errors.New("the query returns too much data (over 1 MiB): aggregate it (sum by, topk) or narrow the label matchers")

// newAPI returns the Prometheus HTTP API client for the Perses datasource proxy.
func (p *prometheus) newAPI(datasource resolvedDatasource) (v1.API, error) {
	address, httpClient, err := dsproxy.NewClient(p.client.RESTClient(), datasource.ref, datasource.queryParams)
	if err != nil {
		return nil, err
	}
	httpClient.Transport = &prometheusTransport{proxy: httpClient.Transport}
	client, err := api.NewClient(api.Config{Address: address.String(), Client: httpClient})
	if err != nil {
		return nil, fmt.Errorf("error creating the Prometheus client of %s: %w", datasource.ref, err)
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
	// The error bodies are only read up to the cap: errorMessage keeps their beginning.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if _, isPrometheusError := prometheusErrorMessage(body); isPrometheusError {
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return resp, nil
	}
	return nil, &dsproxy.HTTPError{Status: resp.Status, Message: dsproxy.ErrorMessage(body)}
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

// apiError makes the errors of the Prometheus client readable. Prometheus errors are returned unchanged
// ("bad_data: parse error..."), the other HTTP errors with their status and message.
func apiError(datasource DatasourceRef, err error) error {
	if errors.Is(err, dsproxy.ErrResponseTooLarge) {
		return errTooMuchData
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
		return fmt.Errorf("error querying %s: %s: %s", datasource, promErr.Msg, dsproxy.ErrorMessage([]byte(promErr.Detail)))
	}
	// The HTTP client wraps the errors of the transport with the request URL: keep the status and message only.
	var statusErr *dsproxy.HTTPError
	if errors.As(err, &statusErr) {
		return fmt.Errorf("error querying %s: %w", datasource, statusErr)
	}
	return fmt.Errorf("error querying %s: %w", datasource, err)
}
