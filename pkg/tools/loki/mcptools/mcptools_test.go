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

package mcptools_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/pkg/tools/loki/mcptools"
	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
)

const (
	globalProxy  = "/proxy/globaldatasources/logs/loki/api/v1/"
	projectProxy = "/proxy/projects/demo/datasources/logs/loki/api/v1/"
)

var proxySpec = map[string]any{"proxy": map[string]any{"kind": "HTTPProxy", "spec": map[string]any{"url": "http://loki.invalid"}}}

func connect(t *testing.T, handler http.HandlerFunc) (*mcp.ClientSession, *toolsettest.Perses) {
	t.Helper()
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{
			{Name: "logs", Kind: "LokiDatasource", Default: true, PluginSpec: proxySpec},
			{Name: "logs", Project: "demo", Kind: "LokiDatasource", Default: true, PluginSpec: proxySpec},
		},
		Handler: handler,
	}
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	session := toolsettest.Connect(t, mcptools.Toolset(), toolsettest.NewClient(t, perses),
		toolsettest.WithRuntime(toolruntime.WithClock(func() time.Time { return now })))
	return session, perses
}

func TestToolset(t *testing.T) {
	toolsettest.Check(t, mcptools.Toolset())
}

func TestLokiDiscovery(t *testing.T) {
	session, perses := connect(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != toolsettest.Authorization {
			t.Errorf("expected authenticated GET, got %s %s", r.Method, r.URL.Path)
		}
		params := r.URL.Query()
		switch r.URL.Path {
		case globalProxy + "labels":
			if params.Get("start") != "2026-01-02T11:00:00Z" || params.Get("end") != "2026-01-02T12:00:00Z" || params.Has("query") {
				t.Errorf("labels parameters = %s", params.Encode())
			}
			_, _ = io.WriteString(w, `{"status":"success","data":["zone","app","app","env"]}`)
		case projectProxy + "label/app/values":
			if params.Get("start") != "2026-01-02T09:45:00Z" || params.Get("end") != "2026-01-02T10:00:00Z" ||
				params.Get("query") != `{env="prod"}` {
				t.Errorf("label values parameters = %s", params.Encode())
			}
			_, _ = io.WriteString(w, `{"status":"success","data":["frontend","web-api","API","API"]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	res, got := toolsettest.CallTool(t, session, mcptools.ListLabelNamesToolName, map[string]any{"limit": 2})
	want := `{"datasource":{"name":"logs"},"labels":["app","env"],"total":3,"returned":2,"truncated":true}`
	if res.IsError || got != want {
		t.Fatalf("label names = %s, want %s", got, want)
	}
	res, got = toolsettest.CallTool(t, session, mcptools.ListLabelValuesToolName, map[string]any{
		"datasource": map[string]any{"project": "demo"}, "label": "app",
		"match": ` {env="prod"} `, "search": "api", "since": "15m", "end": "2026-01-02T11:00:00+01:00",
	})
	want = `{"datasource":{"name":"logs","project":"demo"},"label":"app","values":["API","web-api"],"total":2,"returned":2,"truncated":false}`
	if res.IsError || got != want {
		t.Fatalf("label values = %s, want %s", got, want)
	}
	if count := perses.Count(http.MethodGet, "/api/v1/globaldatasources"); count != 1 {
		t.Errorf("global list calls = %d, want 1", count)
	}
}

func TestTopStreams(t *testing.T) {
	match := "{app=\x60worker{2}\x60,env=\"prod\"}"
	session, _ := connect(t, func(w http.ResponseWriter, r *http.Request) {
		params := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != projectProxy+"query" ||
			params.Get("query") != "topk(2, count_over_time("+match+"[15m]))" ||
			params.Get("time") != "2026-01-02T12:00:00Z" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[
			{"metric":{"pod":"c"},"value":[1767355200,"1"]},
			{"metric":{"pod":"a"},"value":[1767355200,"2.1e+2"]},
			{"metric":{"pod":"b"},"value":[1767355200,"30"]}
		],"stats":{"ignored":true}},"warnings":["some shards failed"]}`)
	})
	res, got := toolsettest.CallTool(t, session, mcptools.TopStreamsToolName, map[string]any{
		"datasource": map[string]any{"name": "logs", "project": "demo"},
		"match":      match, "limit": 2, "since": "15m",
	})
	want := `{"datasource":{"name":"logs","project":"demo"},"timeRange":{"start":"2026-01-02T11:45:00Z","end":"2026-01-02T12:00:00Z"},"streams":[{"labels":{"pod":"a"},"count":210},{"labels":{"pod":"b"},"count":30}],"returned":2,"warnings":["some shards failed"]}`
	if res.IsError || got != want {
		t.Fatalf("top streams = %s, want %s", got, want)
	}
}

func TestLokiEmptyResults(t *testing.T) {
	session, _ := connect(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case globalProxy + "labels", globalProxy + "label/app/values":
			_, _ = io.WriteString(w, `{"status":"success"}`)
		case globalProxy + "query":
			if !strings.HasPrefix(r.URL.Query().Get("query"), "topk(10, ") {
				t.Errorf("query did not use default limit: %s", r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	for _, tt := range []struct {
		name string
		args map[string]any
		want string
	}{
		{mcptools.ListLabelNamesToolName, nil, `"labels":[]`},
		{mcptools.ListLabelValuesToolName, map[string]any{"label": "app"}, `"values":[]`},
		{mcptools.TopStreamsToolName, map[string]any{"match": `{app="worker"}`}, `"streams":[],"returned":0`},
	} {
		res, got := toolsettest.CallTool(t, session, tt.name, tt.args)
		if res.IsError || !strings.Contains(got, tt.want) {
			t.Errorf("%s = %s, want %s", tt.name, got, tt.want)
		}
	}
}

func TestLokiQueryErrors(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"Loki HTTP error", http.StatusBadRequest, "parse error: invalid matcher", "HTTP 400 Bad Request: parse error: invalid matcher"},
		{"Perses error", http.StatusForbidden, `{"message":"endpoint is not allowed"}`, "HTTP 403 Forbidden: endpoint is not allowed"},
		{"oversized response", http.StatusOK, strings.Repeat(" ", toolset.MaxBodyBytes+1),
			"error querying global datasource 'logs': the datasource response exceeds 1 MiB: narrow match or shorten since"},
		{"invalid JSON", http.StatusOK, "{", "invalid Loki response"},
		{"error envelope", http.StatusOK, `{"status":"error","error":"query timed out"}`, "query failed: query timed out"},
		{"missing vector", http.StatusOK, `{"status":"success"}`, "expected a Loki instant query vector"},
		{"unexpected result type", http.StatusOK, `{"status":"success","data":{"resultType":"streams","result":[]}}`, "expected a Loki instant query vector"},
		{"non-finite count", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"pod":"a"},"value":[1,"NaN"]}]}}`, "invalid Loki stream count"},
		{"missing count", http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"pod":"a"},"value":[1,null]}]}}`, "invalid Loki stream count"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			session, _ := connect(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != globalProxy+"query" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			res, got := toolsettest.CallTool(t, session, mcptools.TopStreamsToolName, map[string]any{"match": `{app="worker"}`})
			if !res.IsError || !strings.Contains(got, tt.want) {
				t.Errorf("top streams = %s, want error containing %s", got, tt.want)
			}
		})
	}
}

func TestLokiListsOversizedResponses(t *testing.T) {
	session, _ := connect(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat(" ", toolset.MaxBodyBytes+1))
	})
	want := "error querying global datasource 'logs': the datasource response exceeds 1 MiB: narrow match or shorten since"
	for _, tt := range []struct {
		name string
		args map[string]any
	}{
		{mcptools.ListLabelNamesToolName, nil},
		{mcptools.ListLabelValuesToolName, map[string]any{"label": "app"}},
	} {
		if res, got := toolsettest.CallTool(t, session, tt.name, tt.args); !res.IsError || got != want {
			t.Errorf("%s = %s, want %s", tt.name, got, want)
		}
	}
}

func TestLokiValidatesInputsBeforeQuery(t *testing.T) {
	session, perses := connect(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to %s", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	})
	for _, tt := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{mcptools.ListLabelNamesToolName, map[string]any{"since": "0s"}, "invalid since"},
		{mcptools.ListLabelNamesToolName, map[string]any{"end": "yesterday"}, "invalid end"},
		{mcptools.ListLabelValuesToolName, map[string]any{"label": "app", "match": `{app="a"}{env="b"}`}, "single LogQL stream selector"},
		{mcptools.TopStreamsToolName, map[string]any{"match": `{app="a"} |= "error"`}, "single LogQL stream selector"},
		{mcptools.TopStreamsToolName, map[string]any{"match": `{app="a"}`, "since": "soon"}, "invalid since"},
	} {
		res, got := toolsettest.CallTool(t, session, tt.tool, tt.args)
		if !res.IsError || !strings.Contains(got, tt.want) {
			t.Errorf("%s = %s, want error containing %s", tt.tool, got, tt.want)
		}
	}

	// The label name becomes a path segment. Check MCP schema validation as well as the handler.
	for _, tt := range []struct {
		name string
		args map[string]any
	}{
		{mcptools.ListLabelValuesToolName, map[string]any{"label": "../query"}},
		{mcptools.ListLabelNamesToolName, map[string]any{"datasource": map[string]any{"name": ".."}}},
		{mcptools.TopStreamsToolName, map[string]any{"match": `{app="worker"}`, "limit": 51}},
		{mcptools.ListLabelNamesToolName, map[string]any{"limit": 501}},
	} {
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tt.name, Arguments: tt.args})
		if err == nil && !res.IsError {
			t.Errorf("%s accepted invalid arguments %v", tt.name, tt.args)
		}
	}
	if requests := perses.Received(); len(requests) > 0 {
		t.Errorf("received requests for invalid inputs: %v", requests)
	}
}

func TestLokiRejectsIncompatibleDatasources(t *testing.T) {
	for _, tt := range []struct {
		datasource toolsettest.Datasource
		want       string
	}{
		{toolsettest.Datasource{Name: "logs", Kind: "PrometheusDatasource", PluginSpec: proxySpec}, "not a LokiDatasource"},
		{toolsettest.Datasource{Name: "logs", Kind: "LokiDatasource", PluginSpec: map[string]any{"directUrl": "http://loki.invalid"}}, "configure a proxy"},
	} {
		perses := &toolsettest.Perses{Datasources: []toolsettest.Datasource{tt.datasource}}
		session := toolsettest.Connect(t, mcptools.Toolset(), toolsettest.NewClient(t, perses))
		res, got := toolsettest.CallTool(t, session, mcptools.ListLabelNamesToolName, map[string]any{"datasource": map[string]any{"name": "logs"}})
		if !res.IsError || !strings.Contains(got, tt.want) {
			t.Errorf("label names = %s, want error containing %s", got, tt.want)
		}
		if requests := perses.Received(); len(requests) != 1 || requests[0].Path != "/api/v1/globaldatasources/logs" {
			t.Errorf("requests = %v, want the datasource only", requests)
		}
	}
}
