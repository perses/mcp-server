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

package dsproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/perses/mcp-server/pkg/tools/internal/proxy"
	"github.com/perses/perses/pkg/client/perseshttp"
)

const (
	MaxBodyBytes   = 1 << 20 // 1 MiB
	MaxErrorLength = 400
)

var ErrResponseTooLarge = errors.New("the datasource response exceeds 1 MiB")

// NewClient returns the base URL of a datasource proxy and an HTTP client for that URL.
// The client adds Perses credentials and the datasource's query parameters, refuses redirects,
// and caps response bodies at MaxBodyBytes.
func NewClient(restClient *perseshttp.RESTClient, ref Ref, queryParams map[string]string) (*url.URL, *http.Client, error) {
	if restClient == nil || restClient.Client == nil || restClient.BaseURL == nil {
		return nil, nil, errors.New("perses REST client is not configured")
	}
	path := proxy.GlobalDatasourceProxyPath(ref.Name, "")
	if ref.Project != "" {
		path = proxy.ProjectDatasourceProxyPath(ref.Project, ref.Name, "")
	}
	address, err := url.Parse(restClient.BaseURL.String())
	if err != nil {
		return nil, nil, fmt.Errorf("invalid Perses base URL: %w", err)
	}
	address.Path = strings.TrimRight(address.Path, "/") + path
	client := &http.Client{Transport: &persesTransport{
		client: proxy.NoRedirectClient(restClient.Client), headers: restClient.Headers, queryParams: queryParams,
	}}
	return address, client, nil
}

type persesTransport struct {
	client      *http.Client
	headers     map[string]string
	queryParams map[string]string
}

func (t *persesTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for key, value := range t.headers {
		if req.Header.Get(key) == "" {
			req.Header.Set(key, value)
		}
	}
	if len(t.queryParams) > 0 {
		form, err := formOf(req)
		if err != nil {
			return nil, err
		}
		query := req.URL.Query()
		for key, value := range t.queryParams {
			if !query.Has(key) && !form.Has(key) {
				query.Set(key, value)
			}
		}
		req.URL.RawQuery = query.Encode()
	}
	// #nosec G704 -- the URL is built from the configured Perses base URL and the datasource proxy path.
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	// The client doesn't follow redirects: a redirect is an error, even with a Prometheus error body, as the Prometheus
	// client would follow it with the Perses credentials.
	if resp.StatusCode/100 == 3 {
		_ = resp.Body.Close()
		return nil, &HTTPError{Status: resp.Status, Message: fmt.Sprintf(
			"the redirect to %s is not followed: if Perses has moved, configure its new URL", resp.Header.Get("Location"))}
	}
	resp.Body = &limitedBody{ReadCloser: resp.Body, remaining: MaxBodyBytes}
	return resp, nil
}

// formOf returns the parameters of the form body of a request, read from a copy of the body.
func formOf(req *http.Request) (url.Values, error) {
	if req.GetBody == nil || req.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		return url.Values{}, nil
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, fmt.Errorf("error reading the request body: %w", err)
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("error reading the request body: %w", err)
	}
	return url.ParseQuery(string(data))
}

// limitedBody fails with ErrResponseTooLarge when the body is larger than its limit.
type limitedBody struct {
	io.ReadCloser
	remaining int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)
	if b.remaining < 0 {
		return n, ErrResponseTooLarge
	}
	return n, err
}

// HTTPError is an HTTP error response of Perses or of the datasource.
type HTTPError struct {
	Status  string
	Message string
}

func (e *HTTPError) Error() string {
	if e.Message == "" {
		return "HTTP " + e.Status
	}
	return fmt.Sprintf("HTTP %s: %s", e.Status, e.Message)
}

// ErrorMessage returns the message of an error body: the message of a Perses error, else the body, shortened.
func ErrorMessage(body []byte) string {
	var persesError struct {
		Message string `json:"message"`
	}
	message := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &persesError) == nil && persesError.Message != "" {
		message = persesError.Message
	}
	// The body may not be UTF-8, e.g. a Latin-1 error page, and the cut below may split a character.
	message = strings.ToValidUTF8(message, "")
	if len(message) > MaxErrorLength {
		message = strings.ToValidUTF8(message[:MaxErrorLength], "") + "..."
	}
	return message
}
