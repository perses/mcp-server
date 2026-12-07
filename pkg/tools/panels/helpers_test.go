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

package panels

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
	promDatasource "github.com/perses/plugins/prometheus/sdk/go/datasource"
)

var testNow = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

const (
	globalProxy = "/proxy/globaldatasources/prom"
	// prometheusKind is the plugin kind of the Prometheus datasources.
	prometheusKind = promDatasource.PluginKind
)

// testDatasource is a datasource served by fakePerses. Project is empty for a global datasource.
type testDatasource struct {
	Name           string
	Project        string
	Kind           string
	Default        bool
	ScrapeInterval string
}

// toolsettestDatasource returns the datasource as served by toolsettest.Perses.
func (ds testDatasource) toolsettestDatasource() toolsettest.Datasource {
	pluginSpec := map[string]any{}
	if ds.Kind == prometheusKind {
		pluginSpec["proxy"] = map[string]any{"kind": "HTTPProxy", "spec": map[string]any{"url": "http://prometheus.example.com"}}
		if ds.ScrapeInterval != "" {
			pluginSpec["scrapeInterval"] = ds.ScrapeInterval
		}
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
}

// write writes the answer as the response.
func (a answer) write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(a.status)
	_, _ = w.Write([]byte(a.body))
}

func ok(data string) answer {
	return answer{status: http.StatusOK, body: `{"status":"success","data":` + data + `}`}
}

// fakePerses serves the datasource API of Perses for its datasources (toolsettest.Perses, which records the requests),
// its plugins and its dashboard validation, and answers the proxy requests by path.
type fakePerses struct {
	*toolsettest.Perses
	t           *testing.T
	datasources []testDatasource
	answers     map[string]answer
	// answer, when set, answers the proxy requests first: its answer is used unless it returns nil.
	answer func(r *http.Request) *answer
	// panelPlugins are the panel plugins served on /api/v1/plugins: all the bundled ones when nil.
	panelPlugins []string
	// pluginsUnavailable makes /api/v1/plugins fail with 500.
	pluginsUnavailable bool
	// invalidDashboard, when set, is the message of the 400 error of /api/validate/dashboards.
	invalidDashboard string
}

func newFakePerses(t *testing.T, answers map[string]answer) *fakePerses {
	f := &fakePerses{Perses: &toolsettest.Perses{}, t: t, datasources: defaultDatasources, answers: answers}
	f.Handler = http.HandlerFunc(f.serve)
	return f
}

func (f *fakePerses) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/v1/plugins":
		f.servePlugins(w)
		return
	case "/api/validate/dashboards":
		w.Header().Set("Content-Type", "application/json")
		if f.invalidDashboard != "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": f.invalidDashboard})
		}
		return
	}
	if f.answer != nil {
		if a := f.answer(r); a != nil {
			a.write(w)
			return
		}
	}
	a, found := f.answers[r.URL.Path]
	if !found {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	a.write(w)
}

// servePlugins serves the plugin modules of Perses: a module with the panel plugins and the Prometheus datasource.
func (f *fakePerses) servePlugins(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	if f.pluginsUnavailable {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"internal error"}`))
		return
	}
	kinds := f.panelPlugins
	if kinds == nil {
		kinds = panelKindNames()
	}
	plugins := []any{map[string]any{"kind": "Datasource", "spec": map[string]any{"name": prometheusKind}}}
	for _, kind := range kinds {
		plugins = append(plugins, map[string]any{"kind": "Panel", "spec": map[string]any{"name": kind}})
	}
	_ = json.NewEncoder(w).Encode([]any{map[string]any{
		"kind":     "PluginModule",
		"metadata": map[string]any{"name": "plugins", "version": "0.1.0"},
		"spec":     map[string]any{"schemasPath": "schemas", "plugins": plugins},
		"status":   map[string]any{"isLoaded": true},
	}})
}

// serveDatasources sets the datasources served by Perses. They must not change afterwards.
func (f *fakePerses) serveDatasources() {
	f.Datasources = nil
	for _, ds := range f.datasources {
		f.Datasources = append(f.Datasources, ds.toolsettestDatasource())
	}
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

func decode(t *testing.T, text string) map[string]any {
	t.Helper()
	var output map[string]any
	if err := json.Unmarshal([]byte(text), &output); err != nil {
		t.Fatalf("decoding %s: %v", text, err)
	}
	return output
}
