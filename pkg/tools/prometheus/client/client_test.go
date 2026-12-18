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

package client_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/perses/mcp-server/pkg/tools/prometheus/client"
	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
	apiClient "github.com/perses/perses/pkg/client/api/v1"
	"github.com/perses/perses/pkg/client/perseshttp"
	promDatasource "github.com/perses/plugins/prometheus/sdk/go/datasource"
	"github.com/perses/spec/go/common"
)

const proxySpec = `{"kind":"HTTPProxy","spec":{"url":"http://prometheus.example.com"}}`

var ref = toolset.Ref{Name: "prom"}

// testToolset is a toolset that resolves the Prometheus datasources with client.Parse.
func testToolset() *toolset.Toolset {
	return &toolset.Toolset{Name: "prometheus", Kind: promDatasource.PluginKind, DisplayName: "Prometheus", Parse: client.Parse}
}

func TestParse(t *testing.T) {
	settings, err := client.Parse(ref, json.RawMessage(`{"proxy":`+proxySpec+`,"scrapeInterval":"30s","queryParams":{"dedup":"true","tenant":"$tenant"}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := client.Settings{QueryParams: map[string]string{"dedup": "true", "tenant": "$tenant"}, ScrapeInterval: 30 * time.Second}
	if !reflect.DeepEqual(settings, want) {
		t.Errorf("Parse() = %+v, want %+v", settings, want)
	}
	if warnings := want.Warnings(ref); len(warnings) != 1 || !strings.Contains(warnings[0], "the query parameter 'tenant' of global datasource 'prom'") {
		t.Errorf("warnings = %v, want one about tenant", warnings)
	}

	// Like in the Perses UI, the scrape interval defaults to 1m.
	unset, err := client.Parse(ref, json.RawMessage(`{"proxy":`+proxySpec+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(unset, client.Settings{ScrapeInterval: time.Minute}) {
		t.Errorf("Parse() = %+v", unset)
	}
	if warnings := unset.(client.Settings).Warnings(ref); warnings != nil {
		t.Errorf("warnings = %v", warnings)
	}
}

func TestParseEmptyScrapeInterval(t *testing.T) {
	// Perses accepts an empty scrape interval: the UI saves it when the field is cleared.
	cleared, err := client.Parse(ref, json.RawMessage(`{"proxy":`+proxySpec+`,"scrapeInterval":""}`))
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	if got := cleared.(client.Settings).ScrapeInterval; got != client.DefaultScrapeInterval {
		t.Errorf("scrape interval = %s, want the default %s", got, client.DefaultScrapeInterval)
	}
	_, err = client.Parse(toolset.Ref{Name: "invalid"}, json.RawMessage(`{"proxy":`+proxySpec+`,"scrapeInterval":"fast"}`))
	if err == nil || !strings.Contains(err.Error(), "invalid plugin spec of global datasource 'invalid'") || strings.Contains(err.Error(), "proxy") {
		t.Errorf("error = %v, want the invalid plugin spec", err)
	}
}

func TestParseDirectURL(t *testing.T) {
	_, err := client.Parse(toolset.Ref{Name: "browser", Project: "demo"}, json.RawMessage(`{"directUrl":"http://prometheus.example.com"}`))
	if !errors.Is(err, toolset.ErrNoProxy) || !strings.Contains(err.Error(), "datasource 'browser' of project 'demo' uses a directUrl") {
		t.Errorf("error = %v, want a directUrl error", err)
	}
}

// fakeDatasource is a datasource with the given settings, which Parse may not return.
type fakeDatasource struct {
	toolset.Datasource
	settings any
}

func (fakeDatasource) Ref() toolset.Ref { return ref }

func (d fakeDatasource) Settings() any { return d.settings }

func TestSettingsOf(t *testing.T) {
	settings := client.Settings{QueryParams: map[string]string{"tenant": "demo"}, ScrapeInterval: time.Second}
	for _, value := range []any{settings, &settings} {
		got, err := client.SettingsOf(fakeDatasource{settings: value})
		if err != nil || !reflect.DeepEqual(got, settings) {
			t.Errorf("SettingsOf(%T) = %+v, %v, want %+v", value, got, err, settings)
		}
	}
}

// TestSettingsOfOtherSettings checks that the settings that Parse doesn't return are an error, rather than the
// default settings, which would drop the query parameters of the datasource.
func TestSettingsOfOtherSettings(t *testing.T) {
	for _, value := range []any{"other", nil, (*client.Settings)(nil), map[string]string{"tenant": "demo"}} {
		if got, err := client.SettingsOf(fakeDatasource{settings: value}); err == nil || !strings.Contains(err.Error(), "not Prometheus settings") {
			t.Errorf("SettingsOf(%#v) = %+v, %v, want an error", value, got, err)
		}
		if _, err := client.NewAPI(fakeDatasource{settings: value}); err == nil || !strings.Contains(err.Error(), "not Prometheus settings") {
			t.Errorf("NewAPI() with the settings %#v: error = %v, want an error", value, err)
		}
	}
}

func TestNewAPIAppendsTheProxyPathToTheBasePath(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: "prom", Kind: promDatasource.PluginKind, Default: true, PluginSpec: map[string]any{
			"proxy": map[string]any{"kind": "HTTPProxy", "spec": map[string]any{"url": "http://prometheus.example.com"}},
		}}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":["node"]}`))
		}),
	}
	// The requests outside /perses get a 404 error.
	server := httptest.NewServer(http.StripPrefix("/perses", perses))
	t.Cleanup(server.Close)
	// Perses served under a path.
	persesClient := apiClient.NewWithClient(&perseshttp.RESTClient{
		BaseURL: common.MustParseURL(server.URL + "/perses"),
		Client:  server.Client(),
	})
	ds, err := toolruntime.New(persesClient).Resolve(t.Context(), testToolset(), &ref)
	if err != nil {
		t.Fatal(err)
	}
	promAPI, err := client.NewAPI(ds)
	if err != nil {
		t.Fatal(err)
	}
	values, _, _, err := promAPI.LabelValues(t.Context(), "job", nil, time.Time{}, time.Time{})
	if err != nil || len(values) != 1 || values[0] != "node" {
		t.Fatalf("LabelValues() = %v, %v", values, err)
	}
	received := perses.Received()
	last := received[len(received)-1]
	if last.Path != "/proxy/globaldatasources/prom/api/v1/label/job/values" {
		t.Errorf("request = %+v, want the label values of the proxy under /perses", last)
	}
}

func TestQueryPreservesFormContentType(t *testing.T) {
	rest := toolsettest.NewRESTClient(t, &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: ref.Name, Kind: promDatasource.PluginKind, PluginSpec: map[string]any{"proxy": json.RawMessage(proxySpec)}}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Errorf("expected a form POST, got %s %q", r.Method, r.Header.Get("Content-Type"))
			}
			if err := r.ParseForm(); err != nil || r.PostForm.Get("query") != "up" {
				t.Errorf("unexpected query form: %v, %v", r.PostForm, err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		}),
	})
	rest.Headers["content-type"] = "application/json"
	ds, err := toolruntime.New(apiClient.NewWithClient(rest)).Resolve(t.Context(), testToolset(), &ref)
	if err != nil {
		t.Fatal(err)
	}
	promAPI, err := client.NewAPI(ds)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := promAPI.Query(t.Context(), "up", time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func TestAPIError(t *testing.T) {
	if err := client.APIError(ref, toolset.ErrResponseTooLarge); !errors.Is(err, client.ErrTooMuchData) {
		t.Errorf("APIError(too large) = %v", err)
	}
	httpErr := &toolset.HTTPError{Status: "502 Bad Gateway", Message: "upstream down"}
	if err := client.APIError(ref, errors.Join(errors.New("Post \"http://x\""), httpErr)); err.Error() != "error querying global datasource 'prom': HTTP 502 Bad Gateway: upstream down" {
		t.Errorf("APIError(HTTP error) = %v", err)
	}
}
