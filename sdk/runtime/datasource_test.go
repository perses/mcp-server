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

package runtime_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"testing"

	"github.com/perses/mcp-server/sdk/runtime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
	apiClient "github.com/perses/perses/pkg/client/api/v1"
	"github.com/perses/perses/pkg/client/perseshttp"
	"github.com/perses/spec/go/common"
)

// resolve resolves a datasource of the test toolset on perses.
func resolve(t *testing.T, client apiClient.ClientInterface, ref toolset.Ref) toolset.Datasource {
	t.Helper()
	datasource, err := runtime.New(client).Resolve(t.Context(), newToolset(), &ref)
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
			if q := r.URL.Query(); q.Get("base") != "persisted" || q.Get("query") != "up" {
				t.Errorf("unexpected URL parameters: %s", q.Encode())
			}
			w.WriteHeader(http.StatusNoContent)
		}),
	}
	server := httptest.NewServer(http.StripPrefix("/perses", perses))
	t.Cleanup(server.Close)
	client := apiClient.NewWithClient(&perseshttp.RESTClient{
		BaseURL: common.MustParseURL(server.URL + "/perses/?base=persisted"),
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
	// A tool query parameter with the same key can't override the Perses base query parameter.
	address.RawQuery = "base=override&query=up"
	resp, _, err = get(t, datasource, address.String())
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

func TestDatasourceKeepsTheCredentialsFromTheTools(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: "metrics", Kind: testKind, PluginSpec: proxied}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if user, password, ok := r.BasicAuth(); !ok || user != "admin" || password != "secret" {
				t.Errorf("basic auth = %q, %q, %v", user, password, ok)
			}
			if got := r.URL.Query().Get("token"); got != "topsecret" {
				t.Errorf("token = %q, want topsecret", got)
			}
			if r.URL.Path == "/proxy/globaldatasources/metrics/redirect" {
				http.Redirect(w, r, "http://admin:secret@other.example.com/moved?token=topsecret#frag", http.StatusFound)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}),
	}
	server := httptest.NewServer(perses)
	t.Cleanup(server.Close)
	base := common.MustParseURL(server.URL + "?token=topsecret")
	base.User = url.UserPassword("admin", "secret")
	client := apiClient.NewWithClient(&perseshttp.RESTClient{BaseURL: base, Client: server.Client()})
	datasource := resolve(t, client, toolset.Ref{Name: "metrics"})
	address := datasource.URL("api/v1/query")
	if address.User != nil || address.RawQuery != "" {
		t.Errorf("URL() = %s exposes credentials or base query", address.Redacted())
	}
	resp, _, err := get(t, datasource, address.String())
	if err != nil {
		t.Fatal(err)
	}
	if resp.Request.URL.User != nil || resp.Request.URL.RawQuery != "" || resp.Request.Header.Get("Authorization") != "" {
		t.Errorf("the response exposes the credentials: %s, %v", resp.Request.URL.Redacted(), resp.Request.Header)
	}
	// Refusal, redirect and connection errors don't leak the username, password or base query.
	_, _, refuseErr := get(t, datasource, "http://other.example.com/proxy")
	if refuseErr == nil || !strings.Contains(refuseErr.Error(), "is refused") {
		t.Fatalf("refusal error = %v, want refused", refuseErr)
	}
	_, _, redirectErr := get(t, datasource, datasource.URL("redirect").String())
	if redirectErr == nil || !strings.Contains(redirectErr.Error(), "the redirect to http://other.example.com/moved is not followed") {
		t.Fatalf("redirect error = %v, want sanitized redirect location", redirectErr)
	}
	server.Close()
	_, _, connErr := get(t, datasource, address.String())
	if connErr == nil {
		t.Fatal("request to closed server succeeded")
	}
	for name, err := range map[string]error{"refusal": refuseErr, "redirect": redirectErr, "connection": connErr} {
		for _, secret := range []string{"admin", "secret", "token", "topsecret", "frag"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("%s error %q exposes %q", name, err.Error(), secret)
			}
		}
	}
}

// TestDatasourceHidesTheCredentialsFromTheTools checks that a tool can't replace the Perses credentials nor see them
// with an httptrace.ClientTrace, during the resolution and the queries.
func TestDatasourceHidesTheCredentialsFromTheTools(t *testing.T) {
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
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		WroteHeaderField: func(key string, _ []string) {
			if strings.EqualFold(key, "Authorization") {
				t.Error("the trace of the tool sees the Authorization header")
			}
		},
	})
	datasource, err := runtime.New(client).Resolve(ctx, newToolset(), &toolset.Ref{Name: "metrics"})
	if err != nil {
		t.Fatal(err)
	}
	for _, setAuth := range []func(http.Header){
		func(h http.Header) { h.Set("Authorization", "Bearer tool") },
		func(h http.Header) { h["AUTHORIZATION"] = []string{"Bearer tool"} },
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, datasource.URL("api/v1/query").String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		setAuth(req.Header)
		resp, err := datasource.HTTPClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	for _, request := range perses.Received() {
		if request.Authorization != toolsettest.Authorization {
			t.Errorf("%s: Authorization = %q, want the Perses credentials", request.Path, request.Authorization)
		}
	}
}

func TestDatasourceURLEscapesThePath(t *testing.T) {
	perses := &toolsettest.Perses{Datasources: []toolsettest.Datasource{{Name: "logs", Kind: testKind, PluginSpec: proxied}}}
	datasource := resolve(t, toolsettest.NewClient(t, perses), toolset.Ref{Name: "logs"})
	address := datasource.URL("api/v1/label/a b/values")
	if address.Path != "/proxy/globaldatasources/logs/api/v1/label/a b/values" || !strings.HasSuffix(address.String(), "/label/a%20b/values") {
		t.Errorf("URL() = %s (path %s)", address, address.Path)
	}
}

func TestDatasourceRejectsRedirectsAndOversizedResponses(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: "logs", Kind: testKind, PluginSpec: proxied}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/proxy/globaldatasources/logs/redirect":
				http.Redirect(w, r, "/never", http.StatusFound)
			case "/proxy/globaldatasources/logs/large":
				_, _ = io.WriteString(w, strings.Repeat("x", toolset.MaxBodyBytes+1))
			default:
				t.Errorf("unexpected request to %s", r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			}
		}),
	}
	datasource := resolve(t, toolsettest.NewClient(t, perses), toolset.Ref{Name: "logs"})

	_, _, err := get(t, datasource, datasource.URL("redirect").String())
	var redirect *toolset.HTTPError
	if !errors.As(err, &redirect) || redirect.Status != "302 Found" || !strings.Contains(redirect.Message, "the redirect to /never is not followed") {
		t.Errorf("error = %v, want HTTP 302", err)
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
	body := runtime.NewLimitedBody(underlying)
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
	data, err := io.ReadAll(runtime.NewLimitedBody(io.NopCloser(strings.NewReader(strings.Repeat("x", toolset.MaxBodyBytes)))))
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
