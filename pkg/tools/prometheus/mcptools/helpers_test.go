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

package mcptools

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
	promDatasource "github.com/perses/plugins/prometheus/sdk/go/datasource"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
)

var testNow = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

const (
	globalProxy  = "/proxy/globaldatasources/prom"
	projectProxy = "/proxy/projects/demo/datasources/prom"
	// prometheusKind is the plugin kind of the Prometheus datasources.
	prometheusKind = promDatasource.PluginKind
)

// testDatasource is a datasource served by fakePerses. Project is empty for a global datasource.
type testDatasource struct {
	Name    string
	Project string
	Kind    string
	Default bool
	// DirectURL makes a datasource reachable by the browser only, without proxy.
	DirectURL      bool
	ScrapeInterval string
	QueryParams    map[string]string
	// PluginSpec, when set, is the plugin spec served as is, e.g. with an empty scrape interval.
	PluginSpec map[string]any
}

// toolsettestDatasource returns the datasource as served by toolsettest.Perses.
func (ds testDatasource) toolsettestDatasource() toolsettest.Datasource {
	pluginSpec := map[string]any{}
	if ds.Kind == prometheusKind {
		if ds.DirectURL {
			pluginSpec["directUrl"] = "http://prometheus.example.com"
		} else {
			pluginSpec["proxy"] = map[string]any{"kind": "HTTPProxy", "spec": map[string]any{"url": "http://prometheus.example.com"}}
		}
		if ds.ScrapeInterval != "" {
			pluginSpec["scrapeInterval"] = ds.ScrapeInterval
		}
		if ds.QueryParams != nil {
			pluginSpec["queryParams"] = ds.QueryParams
		}
	}
	if ds.PluginSpec != nil {
		pluginSpec = ds.PluginSpec
	}
	return toolsettest.Datasource{Name: ds.Name, Project: ds.Project, Kind: ds.Kind, Default: ds.Default, PluginSpec: pluginSpec}
}

// defaultDatasources are a global default Prometheus datasource "prom", a project Prometheus datasource "prom" in
// project "demo" and a global default Loki datasource "logs".
var defaultDatasources = []testDatasource{
	{Name: "prom", Kind: prometheusKind, Default: true},
	{Name: "prom", Project: "demo", Kind: prometheusKind},
	{Name: "logs", Kind: "LokiDatasource", Default: true},
}

type answer struct {
	status int
	body   string
	// location is the Location header of a redirect.
	location string
}

// write writes the answer as the response.
func (a answer) write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	if a.location != "" {
		w.Header().Set("Location", a.location)
	}
	w.WriteHeader(a.status)
	_, _ = w.Write([]byte(a.body))
}

func ok(data string) answer {
	return answer{status: http.StatusOK, body: `{"status":"success","data":` + data + `}`}
}

// fakePerses serves the datasource API of Perses for its datasources (toolsettest.Perses, which records the requests)
// and answers the proxy requests by path, or by "METHOD path" first.
type fakePerses struct {
	*toolsettest.Perses
	t           *testing.T
	datasources []testDatasource
	answers     map[string]answer
	// metadata, when set, is the metadata catalog served on /api/v1/metadata, filtered by the parameter metric.
	metadata map[string][]v1.Metadata
	// bulkMetadataTooLarge makes the metadata of all the metrics (no parameter metric) larger than MaxBodyBytes.
	bulkMetadataTooLarge bool
	// answer, when set, answers the proxy requests first: its answer is used unless it returns nil.
	answer func(r *http.Request) *answer
}

func newFakePerses(t *testing.T, answers map[string]answer) *fakePerses {
	f := &fakePerses{Perses: &toolsettest.Perses{}, t: t, datasources: defaultDatasources, answers: answers}
	f.Handler = http.HandlerFunc(f.serve)
	return f
}

func (f *fakePerses) serve(w http.ResponseWriter, r *http.Request) {
	if f.answer != nil {
		if a := f.answer(r); a != nil {
			a.write(w)
			return
		}
	}
	if f.metadata != nil && strings.HasSuffix(r.URL.Path, "/api/v1/metadata") {
		f.serveMetadata(w, r.URL.Query().Get("metric"))
		return
	}
	a, found := f.answers[r.Method+" "+r.URL.Path]
	if !found {
		a, found = f.answers[r.URL.Path]
	}
	if !found {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	a.write(w)
}

func (f *fakePerses) serveMetadata(w http.ResponseWriter, metric string) {
	if metric == "" && f.bulkMetadataTooLarge {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(tooLarge("{}")))
		return
	}
	metadata := f.metadata
	if metric != "" {
		metadata = map[string][]v1.Metadata{}
		if entries, found := f.metadata[metric]; found {
			metadata[metric] = entries
		}
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		// The handler runs in the goroutine of the HTTP server, where t.Fatal must not be called.
		f.t.Errorf("encoding the metadata: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"success","data":` + string(data) + `}`))
}

// paramsOf returns the parameters (query string and form) of the last request of path.
func (f *fakePerses) paramsOf(path string) url.Values {
	f.t.Helper()
	received := f.Received()
	for i := len(received) - 1; i >= 0; i-- {
		request := received[i]
		if request.Path != path {
			continue
		}
		params, err := url.ParseQuery(request.RawQuery)
		if err != nil {
			f.t.Fatalf("parsing the query of %s: %v", path, err)
		}
		if request.ContentType == "application/x-www-form-urlencoded" {
			form, formErr := url.ParseQuery(request.Body)
			if formErr != nil {
				f.t.Fatalf("parsing the form of %s: %v", path, formErr)
			}
			for key, values := range form {
				params[key] = append(params[key], values...)
			}
		}
		return params
	}
	f.t.Fatalf("no request received for %s", path)
	return nil
}

// tooLarge returns a successful Prometheus response with data, padded over MaxBodyBytes.
func tooLarge(data string) string {
	return `{"status":"success","data":` + data + strings.Repeat(" ", toolset.MaxBodyBytes) + `}`
}

// connect binds the Prometheus toolset on an in-memory MCP server backed by perses, with the clock at testNow. The
// datasources of perses must not change afterwards.
func connect(t *testing.T, perses *fakePerses) *mcp.ClientSession {
	t.Helper()
	perses.Datasources = nil
	for _, ds := range perses.datasources {
		perses.Datasources = append(perses.Datasources, ds.toolsettestDatasource())
	}
	return toolsettest.Connect(t, Toolset(), toolsettest.NewClient(t, perses), toolsettest.WithRuntime(toolruntime.WithClock(func() time.Time { return testNow })))
}

// call calls a tool and returns its text, failing when isError is not wantError.
func call(t *testing.T, session *mcp.ClientSession, name string, arguments map[string]any, wantError bool) string {
	t.Helper()
	result, text := toolsettest.CallTool(t, session, name, arguments)
	if result.IsError != wantError {
		t.Fatalf("isError = %v, want %v: %s", result.IsError, wantError, text)
	}
	return text
}

func decode(t *testing.T, text string) map[string]any {
	t.Helper()
	var output map[string]any
	if err := json.Unmarshal([]byte(text), &output); err != nil {
		t.Fatalf("decoding %s: %v", text, err)
	}
	return output
}
