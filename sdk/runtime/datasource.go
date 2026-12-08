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

package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/perses/pkg/client/perseshttp"
)

// These mirror perses/internal/api/utils constants which are not importable.
const (
	pathProxy             = "proxy"
	pathProjects          = "projects"
	pathDatasources       = "datasources"
	pathGlobalDatasources = "globaldatasources"
)

// proxyPath returns the escaped path of the Perses proxy of a datasource, without trailing slash.
func proxyPath(ref toolset.Ref) string {
	if ref.Project == "" {
		return fmt.Sprintf("/%s/%s/%s", pathProxy, pathGlobalDatasources, url.PathEscape(ref.Name))
	}
	return fmt.Sprintf("/%s/%s/%s/%s/%s", pathProxy, pathProjects, url.PathEscape(ref.Project), pathDatasources,
		url.PathEscape(ref.Name))
}

// normalizePath returns path with a leading slash.
func normalizePath(path string) string {
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "/") {
		return "/" + path
	}
	return path
}

// proxyDatasource is a datasource queried through the Perses proxy.
type proxyDatasource struct {
	ref      toolset.Ref
	settings any
	// base is the URL of the proxy of the datasource, without trailing slash.
	base      *url.URL
	client    *http.Client
	headers   map[string]string
	transport http.RoundTripper
}

func newProxyDatasource(restClient *perseshttp.RESTClient, ref toolset.Ref, settings any) (*proxyDatasource, error) {
	if restClient == nil || restClient.Client == nil || restClient.BaseURL == nil {
		return nil, errors.New("perses REST client is not configured")
	}
	base, err := url.Parse(restClient.BaseURL.String())
	if err != nil {
		return nil, fmt.Errorf("invalid Perses base URL: %w", err)
	}
	escaped := strings.TrimRight(base.EscapedPath(), "/") + proxyPath(ref)
	if err = setEscapedPath(base, escaped); err != nil {
		return nil, fmt.Errorf("invalid Perses base URL: %w", err)
	}
	d := &proxyDatasource{ref: ref, settings: settings, base: base, client: noRedirectClient(restClient.Client), headers: restClient.Headers}
	d.transport = &proxyTransport{datasource: d}
	return d, nil
}

func (d *proxyDatasource) Ref() toolset.Ref { return d.ref }

// Format keeps Perses credentials out of formatted datasource values.
func (d *proxyDatasource) Format(state fmt.State, _ rune) {
	_, _ = fmt.Fprint(state, d.ref.String())
}

func (d *proxyDatasource) Settings() any { return d.settings }

func (d *proxyDatasource) HTTPClient() *http.Client {
	return &http.Client{Transport: d.transport}
}

func (d *proxyDatasource) URL(path string) *url.URL {
	// The credentials and query parameters of the Perses URL stay in the runtime: target adds them back to the requests.
	u := publicURL(d.base)
	// The path is not escaped: escape it, e.g. a space.
	sub := (&url.URL{Path: normalizePath(path)}).EscapedPath()
	// The escaped path of the proxy is valid: the error can't happen.
	_ = setEscapedPath(u, d.base.EscapedPath()+sub)
	return u
}

// publicURL returns a copy of u without credentials, query parameters or fragment.
func publicURL(u *url.URL) *url.URL {
	clean := *u
	clean.User = nil
	clean.RawQuery = ""
	clean.ForceQuery = false
	clean.Fragment = ""
	clean.RawFragment = ""
	return &clean
}

// mergeQuery combines the query of the Perses base URL with the query of a tool request.
// The base parameters take precedence over any parameter with the same key in the request.
func mergeQuery(baseRaw, reqRaw string) string {
	if reqRaw == "" {
		return baseRaw
	}
	baseValues, _ := url.ParseQuery(baseRaw)
	if len(baseValues) > 0 {
		reqValues, reqErr := url.ParseQuery(reqRaw)
		overlaps := false
		for key := range baseValues {
			if reqValues.Has(key) {
				reqValues.Del(key)
				overlaps = true
			}
		}
		if overlaps || reqErr != nil {
			if rest := reqValues.Encode(); rest != "" {
				return baseRaw + "&" + rest
			}
			return baseRaw
		}
	}
	return baseRaw + "&" + reqRaw
}

// sanitizeURL removes userinfo, query parameters and fragment from rawURL.
func sanitizeURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return publicURL(parsed).String()
}

// sanitizeURLErrors removes userinfo, query parameters and fragments from any *url.Error in err so that
// Perses credentials embedded in the base URL are never leaked to plugin handlers.
func sanitizeURLErrors(err error) {
	if err == nil {
		return
	}
	if urlErr, ok := err.(*url.Error); ok {
		urlErr.URL = sanitizeURL(urlErr.URL)
		sanitizeURLErrors(urlErr.Err)
		return
	}
	switch wrapped := err.(type) {
	case interface{ Unwrap() error }:
		sanitizeURLErrors(wrapped.Unwrap())
	case interface{ Unwrap() []error }:
		for _, child := range wrapped.Unwrap() {
			sanitizeURLErrors(child)
		}
	}
}

// setEscapedPath sets the path of u from its escaped form.
func setEscapedPath(u *url.URL, escaped string) error {
	path, err := url.PathUnescape(escaped)
	if err != nil {
		return err
	}
	u.Path, u.RawPath = path, escaped
	return nil
}

// target returns the URL to send a request to: the URL of the proxy of the datasource, with the path and the query of
// the request. The request must target the proxy of the datasource: the same scheme and host as Perses, no user info, a
// path under the proxy path, without .. segment. The URL is rebuilt from the Perses URL, rather than taken from the
// request, so that the credentials are only sent to the checked URL: e.g. an opaque URL is sent as is as the
// request-URI, whatever its host and path, and a Host differing from the host of the URL is sent in the Host header.
func (d *proxyDatasource) target(req *http.Request) (*url.URL, bool) {
	u := req.URL
	if u == nil || u.Opaque != "" || u.OmitHost {
		return nil, false
	}
	if !strings.EqualFold(u.Scheme, d.base.Scheme) || !strings.EqualFold(u.Host, d.base.Host) {
		return nil, false
	}
	if req.Host != "" && !strings.EqualFold(req.Host, d.base.Host) {
		return nil, false
	}
	// URL() has no user info: the runtime adds the Perses credentials.
	if u.User != nil {
		return nil, false
	}
	for _, paths := range [][2]string{{u.Path, d.base.Path}, {u.EscapedPath(), d.base.EscapedPath()}} {
		path, prefix := paths[0], paths[1]
		if path != prefix && !strings.HasPrefix(path, prefix+"/") {
			return nil, false
		}
		if slices.Contains(strings.Split(path, "/"), "..") {
			return nil, false
		}
	}
	target := *d.base
	if d.base.User != nil {
		user := *d.base.User
		target.User = &user
	}
	// The path is checked in its decoded and escaped forms: its escaping (RawPath) is kept, e.g. %2F in a label value.
	target.Path, target.RawPath = u.Path, u.RawPath
	if d.base.RawQuery == "" {
		target.RawQuery, target.ForceQuery = u.RawQuery, u.ForceQuery
	} else {
		target.RawQuery, target.ForceQuery = mergeQuery(d.base.RawQuery, u.RawQuery), false
	}
	target.Fragment, target.RawFragment = "", ""
	return &target, true
}

// noRedirectClient returns a copy of client that doesn't follow redirects: the datasource APIs don't redirect, and the
// requests carry the Perses credentials, which must not be sent to another URL. A redirect is returned as the response.
func noRedirectClient(client *http.Client) *http.Client {
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &noRedirect
}

// proxyTransport sends the requests of the tools to the proxy of their datasource with the Perses credentials.
type proxyTransport struct {
	datasource *proxyDatasource
}

func (t *proxyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	d := t.datasource
	target, allowed := d.target(req)
	if !allowed {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		address := "<nil>"
		if req.URL != nil {
			address = req.URL.Redacted()
		}
		if req.Host != "" && (req.URL == nil || !strings.EqualFold(req.Host, req.URL.Host)) {
			address += " (Host " + req.Host + ")"
		}
		return nil, fmt.Errorf("the request to %s is refused: the tools only query the Perses proxy of %s (%s)",
			address, d.ref, publicURL(d.base))
	}
	outgoing := req.Clone(withoutValues(req.Context()))
	outgoing.URL = target
	// The Host header is the host of the URL.
	outgoing.Host = ""
	// The requests are sent with the Perses credentials only, as the raw proxy tools do.
	for key := range outgoing.Header {
		if strings.EqualFold(key, "Authorization") {
			delete(outgoing.Header, key)
		}
	}
	for key, value := range d.headers {
		for incoming := range outgoing.Header {
			if strings.EqualFold(incoming, key) {
				delete(outgoing.Header, incoming)
			}
		}
		outgoing.Header.Set(key, value)
	}
	// #nosec G704 -- the URL is built above from the URL of the proxy of the datasource on the configured Perses.
	resp, err := d.client.Do(outgoing)
	if err != nil {
		// Unwrap the *url.Error added by d.client.Do so the outer client wraps the error once with req.URL
		// rather than exposing outgoing.URL (which carries the Perses credentials).
		if urlErr, ok := err.(*url.Error); ok {
			err = urlErr.Err
		}
		sanitizeURLErrors(err)
		return nil, err
	}
	// The response refers to the request of the tool, not to the outgoing one carrying the Perses credentials.
	resp.Request = req
	// The client doesn't follow redirects: a redirect is an error, even with a datasource error body, as a client
	// of the datasource API would follow it with the Perses credentials.
	if resp.StatusCode/100 == 3 {
		_ = resp.Body.Close()
		return nil, &toolset.HTTPError{Status: resp.Status, Message: fmt.Sprintf(
			"the redirect to %s is not followed: if Perses has moved, configure its new URL", sanitizeURL(resp.Header.Get("Location")))}
	}
	resp.Body = &limitedBody{ReadCloser: resp.Body, remaining: toolset.MaxBodyBytes}
	return resp, nil
}

// withoutValues returns a context with the cancellation and the deadline of ctx, but not its values: e.g. an
// httptrace.ClientTrace of a tool would see the Perses credentials of the requests.
func withoutValues(ctx context.Context) context.Context {
	return valuelessContext{ctx}
}

type valuelessContext struct{ context.Context }

func (valuelessContext) Value(any) any { return nil }

// limitedBody fails with ErrResponseTooLarge when the body is larger than its limit. It reads at most one byte over
// the limit from the underlying body, to detect that it is exceeded.
type limitedBody struct {
	io.ReadCloser
	remaining int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.remaining < 0 {
		return 0, toolset.ErrResponseTooLarge
	}
	if int64(len(p)) > b.remaining+1 {
		p = p[:b.remaining+1]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)
	if b.remaining < 0 {
		return n, toolset.ErrResponseTooLarge
	}
	return n, err
}
