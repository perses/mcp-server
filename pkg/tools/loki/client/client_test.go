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
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/perses/mcp-server/pkg/tools/loki/client"
	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
)

func TestParse(t *testing.T) {
	ref := toolset.Ref{Name: "logs", Project: "demo"}
	for _, tt := range []struct {
		spec string
		want string
	}{
		{`{"proxy":{"kind":"HTTPProxy","spec":{"url":"http://loki.invalid"}}}`, ""},
		{`{"directUrl":"http://loki.invalid"}`, "datasource 'logs' of project 'demo' uses a directUrl"},
		{`{}`, "invalid plugin spec of datasource 'logs' of project 'demo'"},
		{`[]`, "invalid plugin spec"},
	} {
		settings, err := client.Parse(ref, json.RawMessage(tt.spec))
		if settings != nil {
			t.Errorf("settings of %s = %v, want nil", tt.spec, settings)
		}
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("parsing %s: %v", tt.spec, err)
		case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
			t.Errorf("parsing %s: error %v, want %s", tt.spec, err, tt.want)
		}
	}
	if _, err := client.Parse(ref, json.RawMessage(`{"directUrl":"http://loki.invalid"}`)); !errors.Is(err, toolset.ErrNoProxy) {
		t.Errorf("direct URL error = %v, want ErrNoProxy", err)
	}
}

func TestClient(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{
			Name: "logs", Kind: client.PluginKind, Default: true,
			PluginSpec: map[string]any{"proxy": map[string]any{"kind": "HTTPProxy", "spec": map[string]any{"url": "http://loki.invalid"}}},
		}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/proxy/globaldatasources/logs/loki/api/v1/label/app/values":
				_, _ = io.WriteString(w, `{"status":"success","data":["web"]}`)
			case "/proxy/globaldatasources/logs/loki/api/v1/query":
				_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"app":"web"},"value":[1,"3"]}]}}`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}),
	}
	ts := &toolset.Toolset{Name: "loki", Kind: client.PluginKind, DisplayName: "Loki", Parse: client.Parse}
	ds, err := toolruntime.New(toolsettest.NewClient(t, perses)).Resolve(t.Context(), ts, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(ds)
	start := time.Date(2026, 1, 2, 11, 0, 0, 0, time.FixedZone("CET", 3600))
	end := start.Add(time.Hour)

	values, err := c.LabelValues(t.Context(), "app", start, end, `{env="prod"}`)
	if err != nil || len(values.Data) != 1 || values.Data[0] != "web" {
		t.Errorf("label values = %+v, %v", values, err)
	}
	vector, err := c.Query(t.Context(), `count_over_time({app="web"}[1h])`, end)
	if err != nil || vector.Data.ResultType != "vector" || len(vector.Data.Result) != 1 || vector.Data.Result[0].Metric["app"] != "web" {
		t.Errorf("query = %+v, %v", vector, err)
	}
	if _, err = c.LabelNames(t.Context(), start, end, ""); err == nil || !strings.Contains(err.Error(), "error querying global datasource 'logs': HTTP 404") {
		t.Errorf("label names error = %v", err)
	}
	received := perses.Received()
	if len(received) != 4 ||
		received[1].RawQuery != "end=2026-01-02T11%3A00%3A00Z&query=%7Benv%3D%22prod%22%7D&start=2026-01-02T10%3A00%3A00Z" ||
		received[2].RawQuery != "query=count_over_time%28%7Bapp%3D%22web%22%7D%5B1h%5D%29&time=2026-01-02T11%3A00%3A00Z" ||
		received[3].RawQuery != "end=2026-01-02T11%3A00%3A00Z&start=2026-01-02T10%3A00%3A00Z" {
		t.Errorf("received = %+v", received)
	}

	before := len(perses.Received())
	if _, err = c.LabelValues(t.Context(), "../query", start, end, ""); err == nil || !strings.Contains(err.Error(), "invalid Loki label name") {
		t.Errorf("invalid label error = %v", err)
	}
	if after := len(perses.Received()); after != before {
		t.Errorf("an invalid label name was sent: %v", perses.Received()[before:])
	}
}

func TestClientRejectsOversizedResponses(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{
			Name: "logs", Kind: client.PluginKind, Default: true,
			PluginSpec: map[string]any{"proxy": map[string]any{"kind": "HTTPProxy", "spec": map[string]any{"url": "http://loki.invalid"}}},
		}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, strings.Repeat(" ", toolset.MaxBodyBytes+1))
		}),
	}
	ts := &toolset.Toolset{Name: "loki", Kind: client.PluginKind, DisplayName: "Loki", Parse: client.Parse}
	ds, err := toolruntime.New(toolsettest.NewClient(t, perses)).Resolve(t.Context(), ts, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.New(ds).LabelNames(t.Context(), time.Unix(0, 0), time.Unix(3600, 0), "")
	want := "error querying global datasource 'logs': " + toolset.ErrResponseTooLarge.Error()
	if !errors.Is(err, toolset.ErrResponseTooLarge) || err.Error() != want {
		t.Errorf("error = %v, want %s", err, want)
	}
}
