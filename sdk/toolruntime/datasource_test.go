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

package toolruntime_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
	apiClient "github.com/perses/perses/pkg/client/api/v1"
	"github.com/perses/perses/pkg/client/perseshttp"
	"github.com/perses/spec/go/common"
)

// resolve resolves a datasource of the test toolset on perses.
func resolve(t *testing.T, client apiClient.ClientInterface, ref toolset.Ref) toolset.Datasource {
	t.Helper()
	datasource, err := toolruntime.New(client).Resolve(t.Context(), newToolset(), &ref)
	if err != nil {
		t.Fatal(err)
	}
	return datasource
}

// get sends a GET request to address with the client of the datasource and reads the body.
func get(t *testing.T, datasource toolset.Datasource, address string) (*http.Response, string, error) {
	t.Helper()
	return fetch(t.Context(), datasource, address)
}

func fetch(ctx context.Context, datasource toolset.Datasource, address string) (*http.Response, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := datasource.HTTPClient().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp, string(body), err
}

func TestDatasourceSendsPersesCredentialsUnderASubPath(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: "metrics", Project: "demo", Kind: testKind, PluginSpec: proxied}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/proxy/projects/demo/datasources/metrics/api/v1/query" {
				t.Errorf("unexpected path %s", r.URL.Path)
			}
			if got := r.Header.Get("Authorization"); got != toolsettest.Authorization {
				t.Errorf("Authorization = %q", got)
			}
			if r.URL.RawQuery != "query=up" {
				t.Errorf("unexpected URL parameters: %s", r.URL.RawQuery)
			}
			w.WriteHeader(http.StatusNoContent)
		}),
	}
	server := httptest.NewServer(http.StripPrefix("/perses", perses))
	t.Cleanup(server.Close)
	client := apiClient.NewWithClient(&perseshttp.RESTClient{
		BaseURL: common.MustParseURL(server.URL + "/perses/"),
		Client:  server.Client(),
		Headers: map[string]string{"Authorization": toolsettest.Authorization},
	})
	datasource := resolve(t, client, toolset.Ref{Name: "metrics", Project: "demo"})
	if got, want := datasource.URL("").String(), server.URL+"/perses/proxy/projects/demo/datasources/metrics/"; got != want {
		t.Errorf("URL(\"\") = %s, want %s", got, want)
	}
	address := datasource.URL("api/v1/query")
	if datasource.URL("/api/v1/query").String() != address.String() {
		t.Errorf("URL(/api/v1/query) = %s, want %s", datasource.URL("/api/v1/query"), address)
	}
	address.RawQuery = "query=up"
	resp, _, err := get(t, datasource, address.String())
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("status = %s, want 204", resp.Status)
	}
	if first, second := datasource.HTTPClient(), datasource.HTTPClient(); first == second {
		t.Error("HTTPClient() returns the same client")
	}
}

// TestDatasourceReplacesTheAuthorizationOfTheRequests checks that the requests are sent with the Perses credentials
// only, as the raw proxy tools do.
func TestDatasourceReplacesTheAuthorizationOfTheRequests(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: "metrics", Kind: testKind, PluginSpec: proxied}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if values := r.Header.Values("Authorization"); len(values) != 1 || values[0] != toolsettest.Authorization {
				t.Errorf("Authorization values = %q, want [%q]", values, toolsettest.Authorization)
			}
			w.WriteHeader(http.StatusNoContent)
		}),
	}
	client := toolsettest.NewClient(t, perses)
	datasource := resolve(t, client, toolset.Ref{Name: "metrics"})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, datasource.URL("api/v1/query").String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tool")
	resp, err := datasource.HTTPClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	for _, request := range perses.Received() {
		if request.Authorization != toolsettest.Authorization {
			t.Errorf("%s: Authorization = %q, want the Perses credentials", request.Path, request.Authorization)
		}
	}
}

func TestDatasourceHeaderDefaults(t *testing.T) {
	for _, tt := range []struct {
		name, contentType, custom string
		explicit                  bool
	}{
		{"defaults", "application/json", "configured", false},
		{"explicit", "application/x-www-form-urlencoded", "tool", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			perses := &toolsettest.Perses{
				Datasources: []toolsettest.Datasource{{Name: "metrics", Kind: testKind, PluginSpec: proxied}},
				Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if len(r.Header.Values("Authorization")) != 0 {
						t.Error("unexpected tool authorization")
					}
					if got := r.Header.Get("Content-Type"); got != tt.contentType {
						t.Errorf("Content-Type = %q, want %q", got, tt.contentType)
					}
					if got := r.Header.Get("X-Custom"); got != tt.custom {
						t.Errorf("X-Custom = %q, want %q", got, tt.custom)
					}
					w.WriteHeader(http.StatusNoContent)
				}),
			}
			rest := toolsettest.NewRESTClient(t, perses)
			rest.Headers = map[string]string{"Content-Type": "application/json", "X-Custom": "configured"}
			ds := resolve(t, apiClient.NewWithClient(rest), toolset.Ref{Name: "metrics"})
			req := newRequest(t, ds.URL("api/v1/query").String())
			req.Header.Set("Authorization", "Bearer tool")
			if tt.explicit {
				req.Header.Set("Content-Type", tt.contentType)
				req.Header.Set("X-Custom", tt.custom)
			}
			resp, err := ds.HTTPClient().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
		})
	}
}

func TestDatasourceURLEscapesThePath(t *testing.T) {
	perses := &toolsettest.Perses{Datasources: []toolsettest.Datasource{{Name: "logs", Kind: testKind, PluginSpec: proxied}}}
	datasource := resolve(t, toolsettest.NewClient(t, perses), toolset.Ref{Name: "logs"})
	for path, escaped := range map[string]string{
		"api/v1/label/a b/values": "api/v1/label/a%20b/values",
		"api/items/name ":         "api/items/name%20",
		" name":                   "%20name",
	} {
		const prefix = "/proxy/globaldatasources/logs/"
		address := datasource.URL(path)
		if address.Path != prefix+path || address.EscapedPath() != prefix+escaped {
			t.Errorf("URL(%q) = %s (path %q), want escaped path %q", path, address, address.Path, prefix+escaped)
		}
	}
}

func TestDatasourceRejectsRedirectsAndOversizedResponses(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: "logs", Kind: testKind, PluginSpec: proxied}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/proxy/globaldatasources/logs/redirect":
				w.Header().Set("Location", "http://alice:topsecret@"+r.Host+"/never?access_token=hidden#fragment-value")
				w.WriteHeader(http.StatusFound)
			case "/proxy/globaldatasources/logs/large":
				_, _ = io.WriteString(w, strings.Repeat("x", toolset.MaxBodyBytes+1))
			default:
				t.Errorf("unexpected request to %s", r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			}
		}),
	}
	client := toolsettest.NewClient(t, perses)
	datasource := resolve(t, client, toolset.Ref{Name: "logs"})

	_, _, err := get(t, datasource, datasource.URL("redirect").String())
	var redirect *toolset.HTTPError
	if !errors.As(err, &redirect) {
		t.Fatalf("error = %v, want HTTP 302", err)
	}
	if redirect.Status != "302 Found" ||
		!strings.Contains(redirect.Message, "the redirect to "+client.RESTClient().BaseURL.String()+"/never is not followed") {
		t.Errorf("error = %v, want HTTP 302", err)
	}
	for _, secret := range []string{"alice", "topsecret", "access_token", "hidden", "fragment-value"} {
		if strings.Contains(redirect.Message, secret) {
			t.Errorf("redirect error exposes %q: %s", secret, redirect.Message)
		}
	}
	if _, _, err = get(t, datasource, datasource.URL("large").String()); !errors.Is(err, toolset.ErrResponseTooLarge) {
		t.Errorf("error = %v, want %v", err, toolset.ErrResponseTooLarge)
	}
	if perses.Count(http.MethodGet, "/never") != 0 {
		t.Error("the redirect was followed")
	}
}

// countingBody is an endless body that counts the bytes and the calls read from it.
type countingBody struct {
	bytes, reads int
}

func (b *countingBody) Read(p []byte) (int, error) {
	b.reads++
	b.bytes += len(p)
	return len(p), nil
}

func (*countingBody) Close() error { return nil }

func TestLimitedBodyStopsReadingOverTheLimit(t *testing.T) {
	underlying := &countingBody{}
	body := toolruntime.NewLimitedBody(underlying)
	data, err := io.ReadAll(body)
	if !errors.Is(err, toolset.ErrResponseTooLarge) {
		t.Fatalf("error = %v, want %v", err, toolset.ErrResponseTooLarge)
	}
	if underlying.bytes > toolset.MaxBodyBytes+1 || len(data) > toolset.MaxBodyBytes+1 {
		t.Errorf("read %d bytes (%d returned), want at most %d", underlying.bytes, len(data), toolset.MaxBodyBytes+1)
	}
	reads := underlying.reads
	for range 3 {
		if n, err := body.Read(make([]byte, 512)); n != 0 || !errors.Is(err, toolset.ErrResponseTooLarge) {
			t.Errorf("Read() = %d, %v, want 0, %v", n, err, toolset.ErrResponseTooLarge)
		}
	}
	if underlying.reads != reads {
		t.Errorf("%d reads after the limit was exceeded, want 0", underlying.reads-reads)
	}
}

func TestLimitedBodyReadsABodyOfTheLimit(t *testing.T) {
	data, err := io.ReadAll(toolruntime.NewLimitedBody(io.NopCloser(strings.NewReader(strings.Repeat("x", toolset.MaxBodyBytes)))))
	if err != nil || len(data) != toolset.MaxBodyBytes {
		t.Errorf("ReadAll() = %d bytes, %v, want %d bytes", len(data), err, toolset.MaxBodyBytes)
	}
}

func TestDatasourceOnlySendsRequestsToItsProxy(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: "prom", Kind: testKind, PluginSpec: proxied}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
	}
	client := toolsettest.NewClient(t, perses)
	datasource := resolve(t, client, toolset.Ref{Name: "prom"})
	base := client.RESTClient().BaseURL.String()
	upper := strings.Replace(base, "http://127.0.0.1", "HTTP://127.0.0.1", 1)

	for _, allowed := range []string{
		base + "/proxy/globaldatasources/prom",
		base + "/proxy/globaldatasources/prom/",
		base + "/proxy/globaldatasources/prom/api/v1/query?query=up",
		upper + "/proxy/globaldatasources/prom/api/v1/labels",
	} {
		if _, _, err := get(t, datasource, allowed); err != nil {
			t.Errorf("GET %s: %v", allowed, err)
		}
	}
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("request sent to another host")
	}))
	t.Cleanup(other.Close)
	for _, refused := range []string{
		other.URL + "/proxy/globaldatasources/prom/api/v1/query",
		strings.Replace(base, "http://", "https://", 1) + "/proxy/globaldatasources/prom/api/v1/query",
		base + "/proxy/globaldatasources/prom2/api/v1/query",
		base + "/proxy/globaldatasources/pro",
		base + "/api/v1/globaldatasources",
		base + "/proxy/projects/demo/datasources/prom/api/v1/query",
		base + "/proxy/globaldatasources/prom/../prom2/api/v1/query",
		base + "/proxy/globaldatasources/prom/%2e%2e/prom2/api/v1/query",
		base + "/proxy/globaldatasources/prom/..%2Fprom2/api/v1/query",
		base + "/proxy/globaldatasources/prom%2F..%2Fprom2/api/v1/query",
	} {
		if _, _, err := get(t, datasource, refused); err == nil || !strings.Contains(err.Error(), "is refused") {
			t.Errorf("GET %s: error = %v, want refused", refused, err)
		}
	}
	// Requests whose URL passes the checks, but that Go would send elsewhere: an opaque URL is sent as is as the
	// request-URI, Host is sent in the Host header.
	proxyURL := datasource.URL("api/v1/query")
	opaque := func(opaque string) func(*http.Request) {
		return func(req *http.Request) { req.URL.Opaque = opaque }
	}
	for name, change := range map[string]func(*http.Request){
		"opaque path":     opaque("/api/v1/globaldatasources"),
		"opaque host":     opaque("//" + strings.TrimPrefix(other.URL, "http://") + "/proxy/globaldatasources/prom/api/v1/query"),
		"opaque same URL": opaque(proxyURL.EscapedPath()),
		"other Host":      func(req *http.Request) { req.Host = "other.example.com" },
		"user info":       func(req *http.Request) { req.URL.User = url.UserPassword("user", "password") },
	} {
		req := newRequest(t, proxyURL.String())
		change(req)
		if _, err := datasource.HTTPClient().Do(req); err == nil || !strings.Contains(err.Error(), "is refused") {
			t.Errorf("%s: error = %v, want refused", name, err)
		}
	}
	// The same host in another case is the host of Perses.
	req := newRequest(t, proxyURL.String()+"?query=up")
	req.Host = strings.ToUpper(req.URL.Host)
	if resp, err := datasource.HTTPClient().Do(req); err != nil {
		t.Errorf("Host %s: %v", req.Host, err)
	} else {
		_ = resp.Body.Close()
	}

	for _, request := range perses.Received() {
		if (strings.HasPrefix(request.Path, "/proxy/") && !strings.HasPrefix(request.Path, "/proxy/globaldatasources/prom")) ||
			request.Path == "/api/v1/globaldatasources" {
			t.Errorf("request sent outside the proxy of the datasource: %s", request.Path)
		}
	}
	if got := perses.Count(http.MethodGet, "/proxy/globaldatasources/prom/api/v1/query"); got != 2 {
		t.Errorf("%d queries received, want 2", got)
	}
}

// TestDatasourceSendsTheRequestToTheCheckedURL checks that the request is sent to the URL of the proxy of the
// datasource, with the path and the query of the request and its escaping.
func TestDatasourceSendsTheRequestToTheCheckedURL(t *testing.T) {
	received := make(chan *http.Request, 1)
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: "prom", Kind: testKind, PluginSpec: proxied}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received <- r
			w.WriteHeader(http.StatusNoContent)
		}),
	}
	client := toolsettest.NewClient(t, perses)
	datasource := resolve(t, client, toolset.Ref{Name: "prom"})
	base := client.RESTClient().BaseURL.String()
	address := strings.Replace(base, "http://", "HTTP://", 1) + "/proxy/globaldatasources/prom/api/v1/label/a%2Fb/values?match[]=up#fragment"
	if _, _, err := get(t, datasource, address); err != nil {
		t.Fatal(err)
	}
	r := <-received
	if got, want := r.RequestURI, "/proxy/globaldatasources/prom/api/v1/label/a%2Fb/values?match[]=up"; got != want {
		t.Errorf("request-URI = %s, want %s", got, want)
	}
	if got, want := r.Host, client.RESTClient().BaseURL.Host; got != want {
		t.Errorf("Host = %s, want %s", got, want)
	}
}

func newRequest(t *testing.T, address string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}
