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

package toolset

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

const (
	// MaxBodyBytes is the maximum size of a response body of the datasource proxy.
	MaxBodyBytes = 1 << 20 // 1 MiB
	// MaxErrorLength is the maximum length of the error messages returned by ErrorMessage.
	MaxErrorLength = 400
)

// ErrResponseTooLarge is returned when reading a response body larger than MaxBodyBytes.
var ErrResponseTooLarge = errors.New("the datasource response exceeds 1 MiB")

// ErrNoProxy is wrapped by the errors about datasources without a Perses proxy.
var ErrNoProxy = errors.New("the MCP server queries datasources through the Perses proxy: configure a proxy on it")

// DirectURLError is returned when the datasource is only reachable by a browser.
func DirectURLError(ref Ref) error {
	return fmt.Errorf("%s uses a directUrl, reachable by the browser only: %w", ref, ErrNoProxy)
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

// QueryParamsTransport returns a transport that adds params to the query of the requests, except the parameters that
// a request already sets in its URL query or in its form body (application/x-www-form-urlencoded). It applies the
// query parameters of a datasource, e.g. a tenant, that the Perses UI adds to its requests and the Perses proxy
// doesn't. A client that retries a POST form as a GET with the form in the query doesn't get them twice. A request with
// a form body must be replayable (GetBody set): the transport returns an error otherwise. next must be non-nil.
func QueryParamsTransport(next http.RoundTripper, params map[string]string) (http.RoundTripper, error) {
	if next == nil {
		return nil, errors.New("the next HTTP transport is required")
	}
	return &queryParamsTransport{next: next, params: params}, nil
}

type queryParamsTransport struct {
	next   http.RoundTripper
	params map[string]string
}

func (t *queryParamsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(t.params) == 0 {
		return t.next.RoundTrip(req)
	}
	form, err := formOf(req)
	if err != nil {
		// A RoundTripper must close the request body, even on errors.
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	query := req.URL.Query()
	added := false
	for key, value := range t.params {
		if !query.Has(key) && !form.Has(key) {
			query.Set(key, value)
			added = true
		}
	}
	if added {
		// A RoundTripper must not modify the request.
		req = req.Clone(req.Context())
		req.URL.RawQuery = query.Encode()
	}
	return t.next.RoundTrip(req)
}

// formOf returns the parameters of the form body of a request, read from a copy of the body. It returns an error when
// the request has a form body that can't be copied (no GetBody).
func formOf(req *http.Request) (url.Values, error) {
	mediaType, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" || req.Body == nil || req.Body == http.NoBody {
		return url.Values{}, nil
	}
	if req.GetBody == nil {
		return nil, errors.New("can't read the form body of the request: it has no GetBody, e.g. create the request with a strings.Reader or bytes.Reader body")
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
