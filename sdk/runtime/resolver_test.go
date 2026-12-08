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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/perses/mcp-server/sdk/runtime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
	apiClient "github.com/perses/perses/pkg/client/api/v1"
	"github.com/perses/perses/pkg/client/perseshttp"
	"github.com/perses/spec/go/common"
)

const testKind = "TestDatasource"

// proxied is the plugin spec of a datasource with a proxy.
var proxied = map[string]any{"proxy": map[string]any{"kind": "HTTPProxy", "spec": map[string]any{"url": "http://test.invalid"}}}

// direct is the plugin spec of a datasource reachable by the browser only.
var direct = map[string]any{"directUrl": "http://test.invalid"}

// testSettings are the settings of the test datasources: their plugin spec.
type testSettings struct {
	Spec string
}

// parseTest parses the plugin spec of a test datasource: a datasource with a directUrl can't be used.
func parseTest(ref toolset.Ref, pluginSpec json.RawMessage) (any, error) {
	var spec struct {
		DirectURL string `json:"directUrl"`
	}
	if err := json.Unmarshal(pluginSpec, &spec); err != nil {
		return nil, fmt.Errorf("invalid plugin spec of %s: %w", ref, err)
	}
	if spec.DirectURL != "" {
		return nil, toolset.DirectURLError(ref)
	}
	return testSettings{Spec: string(pluginSpec)}, nil
}

func newToolset(tools ...toolset.Tool) *toolset.Toolset {
	return &toolset.Toolset{Name: "test", Kind: testKind, DisplayName: "Test", Parse: parseTest, Tools: tools}
}

func TestResolveCachesAndRefreshesByReference(t *testing.T) {
	var version, requests atomic.Int64
	client := toolsettest.NewClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		name := "global"
		kind := "GlobalDatasource"
		if r.URL.Path == "/api/v1/projects/demo/datasources" {
			name = "local"
			kind = "Datasource"
		}
		document := map[string]any{
			"kind":     kind,
			"metadata": map[string]any{"name": name},
			"spec": map[string]any{"default": true, "plugin": map[string]any{
				"kind": testKind, "spec": map[string]any{"version": version.Load()},
			}},
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode([]any{document}); err != nil {
			t.Error(err)
		}
	}))
	now := time.Now()
	var clock atomic.Pointer[time.Time]
	clock.Store(&now)
	rt := runtime.New(client, runtime.WithClock(func() time.Time { return *clock.Load() }))
	ts := newToolset()

	project := &toolset.Ref{Project: "demo"}
	for _, tt := range []struct {
		ref  *toolset.Ref
		want toolset.Ref
	}{{nil, toolset.Ref{Name: "global"}}, {project, toolset.Ref{Name: "local", Project: "demo"}}} {
		got, err := rt.Resolve(t.Context(), ts, tt.ref)
		if err != nil || got.Ref() != tt.want || got.Settings() != (testSettings{Spec: `{"version":0}`}) {
			t.Fatalf("Resolve(%v) = %+v, %v, want %+v", tt.ref, got, err, tt.want)
		}
	}
	version.Store(1)
	later := now.Add(runtime.CacheTTL - time.Second)
	clock.Store(&later)
	got, err := rt.Resolve(t.Context(), ts, nil)
	if err != nil || got.Settings() != (testSettings{Spec: `{"version":0}`}) || requests.Load() != 2 {
		t.Fatalf("cached resolution = %+v, %v, requests = %d", got, err, requests.Load())
	}
	expired := later.Add(time.Second)
	clock.Store(&expired)
	got, err = rt.Resolve(t.Context(), ts, nil)
	if err != nil || got.Settings() != (testSettings{Spec: `{"version":1}`}) || requests.Load() != 3 {
		t.Fatalf("refreshed resolution = %+v, %v, requests = %d", got, err, requests.Load())
	}
	if size := rt.CacheSize(ts); size != 1 {
		t.Fatalf("cache has %d entries after expiry, want 1", size)
	}
	// The toolsets of the same name and kind share the cache.
	if size := rt.CacheSize(newToolset()); size != 1 {
		t.Fatalf("cache of a copy of the toolset has %d entries, want 1", size)
	}
}

func TestResolveIsInterruptedByTheContext(t *testing.T) {
	started := make(chan struct{})
	client := toolsettest.NewClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("the lookup isn't interrupted by the context")
		}
	}))
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-started
		cancel()
	}()
	if _, err := runtime.New(client).Resolve(ctx, newToolset(), nil); err == nil {
		t.Fatal("Resolve() succeeded with a canceled context")
	}
}

func TestResolveSanitizesConnectionErrors(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	base := common.MustParseURL(server.URL + "?token=topsecret")
	base.User = url.UserPassword("admin", "secret")
	client := apiClient.NewWithClient(&perseshttp.RESTClient{BaseURL: base, Client: server.Client()})
	_, err := runtime.New(client).Resolve(t.Context(), newToolset(), &toolset.Ref{Name: "metrics"})
	if err == nil {
		t.Fatal("Resolve() succeeded against a closed server")
	}
	for _, secret := range []string{"admin", "secret", "token", "topsecret"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("Resolve() error %q exposes %q", err.Error(), secret)
		}
	}
}

func TestResolvePreservesBaseURLBasicAuthAndQuery(t *testing.T) {
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{Name: "metrics", Kind: testKind, PluginSpec: proxied}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "admin" || password != "secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("token") != "topsecret" {
			http.Error(w, "missing token", http.StatusUnauthorized)
			return
		}
		perses.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	base := common.MustParseURL(server.URL + "?token=topsecret")
	base.User = url.UserPassword("admin", "secret")
	client := apiClient.NewWithClient(&perseshttp.RESTClient{BaseURL: base, Client: server.Client()})
	got, err := runtime.New(client).Resolve(t.Context(), newToolset(), &toolset.Ref{Name: "metrics"})
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if got.Ref() != (toolset.Ref{Name: "metrics"}) {
		t.Errorf("Ref() = %+v, want metrics", got.Ref())
	}
}

func TestResolveRules(t *testing.T) {
	for _, tt := range []struct {
		name        string
		datasources []toolsettest.Datasource
		forbidden   bool
		ref         *toolset.Ref
		want        toolset.Ref
		wantErr     string
	}{
		{
			name: "named global",
			datasources: []toolsettest.Datasource{
				{Name: "a", Kind: testKind, Default: true, PluginSpec: proxied},
				{Name: "b", Kind: testKind, PluginSpec: proxied},
			},
			ref:  &toolset.Ref{Name: "b"},
			want: toolset.Ref{Name: "b"},
		},
		{
			name:        "named project",
			datasources: []toolsettest.Datasource{{Name: "a", Project: "demo", Kind: testKind, PluginSpec: proxied}},
			ref:         &toolset.Ref{Name: "a", Project: "demo"},
			want:        toolset.Ref{Name: "a", Project: "demo"},
		},
		{
			name:    "named missing",
			ref:     &toolset.Ref{Name: "a"},
			wantErr: "error retrieving global datasource 'a' (set datasource.project for a project datasource)",
		},
		{
			name:        "named of another kind",
			datasources: []toolsettest.Datasource{{Name: "a", Kind: "OtherDatasource"}},
			ref:         &toolset.Ref{Name: "a"},
			wantErr:     "global datasource 'a' is a OtherDatasource, not a TestDatasource",
		},
		{
			name:        "named with directUrl",
			datasources: []toolsettest.Datasource{{Name: "a", Kind: testKind, PluginSpec: direct}},
			ref:         &toolset.Ref{Name: "a"},
			wantErr:     "global datasource 'a' uses a directUrl, reachable by the browser only: the MCP server queries datasources through the Perses proxy: configure a proxy on it",
		},
		{
			name: "project default wins",
			datasources: []toolsettest.Datasource{
				{Name: "global", Kind: testKind, Default: true, PluginSpec: proxied},
				{Name: "local", Project: "demo", Kind: testKind, Default: true, PluginSpec: proxied},
			},
			ref:  &toolset.Ref{Project: "demo"},
			want: toolset.Ref{Name: "local", Project: "demo"},
		},
		{
			name: "global default without project default",
			datasources: []toolsettest.Datasource{
				{Name: "global", Kind: testKind, Default: true, PluginSpec: proxied},
				{Name: "local", Project: "demo", Kind: testKind, PluginSpec: proxied},
			},
			ref:  &toolset.Ref{Project: "demo"},
			want: toolset.Ref{Name: "global"},
		},
		{
			name: "default of another kind ignored",
			datasources: []toolsettest.Datasource{
				{Name: "other", Kind: "OtherDatasource", Default: true},
				{Name: "single", Kind: testKind, PluginSpec: proxied},
			},
			want: toolset.Ref{Name: "single"},
		},
		{
			name: "single usable",
			datasources: []toolsettest.Datasource{
				{Name: "browser", Kind: testKind, PluginSpec: direct},
				{Name: "local", Project: "demo", Kind: testKind, PluginSpec: proxied},
			},
			ref:  &toolset.Ref{Project: "demo"},
			want: toolset.Ref{Name: "local", Project: "demo"},
		},
		{
			name: "ambiguous",
			datasources: []toolsettest.Datasource{
				{Name: "b", Kind: testKind, PluginSpec: proxied},
				{Name: "a", Project: "demo", Kind: testKind, PluginSpec: proxied},
			},
			ref:     &toolset.Ref{Project: "demo"},
			wantErr: "no default Test datasource found: pass datasource.name (and datasource.project for a project datasource), available Test datasources: a (project demo), b (global)",
		},
		{
			name:        "default unusable",
			datasources: []toolsettest.Datasource{{Name: "a", Kind: testKind, Default: true, PluginSpec: direct}, {Name: "b", Kind: testKind, PluginSpec: proxied}},
			wantErr:     "the default Test datasource can't be used: global datasource 'a' uses a directUrl",
		},
		{
			name:        "none usable",
			datasources: []toolsettest.Datasource{{Name: "a", Kind: testKind, PluginSpec: direct}},
			wantErr:     "no Test datasource can be used: global datasource 'a' uses a directUrl",
		},
		{
			name:    "none",
			wantErr: "no Test datasource found: create one in Perses or pass datasource.name",
		},
		{
			name:        "global list forbidden with project candidates",
			datasources: []toolsettest.Datasource{{Name: "a", Project: "demo", Kind: testKind, PluginSpec: proxied}},
			forbidden:   true,
			ref:         &toolset.Ref{Project: "demo"},
			want:        toolset.Ref{Name: "a", Project: "demo"},
		},
		{
			name: "global list forbidden with ambiguous project candidates",
			datasources: []toolsettest.Datasource{
				{Name: "b", Project: "demo", Kind: testKind, PluginSpec: proxied},
				{Name: "a", Project: "demo", Kind: testKind, PluginSpec: proxied},
				{Name: "global", Kind: testKind, PluginSpec: proxied},
			},
			forbidden: true,
			ref:       &toolset.Ref{Project: "demo"},
			wantErr:   "no default Test datasource found: pass datasource.name (and datasource.project for a project datasource), available Test datasources: a (project demo), b (project demo)",
		},
		{
			name:      "global list forbidden without project candidates",
			forbidden: true,
			ref:       &toolset.Ref{Project: "demo"},
			wantErr:   "error listing the global datasources",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			perses := &toolsettest.Perses{Datasources: tt.datasources, ForbidGlobalList: tt.forbidden}
			got, err := runtime.New(toolsettest.NewClient(t, perses)).Resolve(t.Context(), newToolset(), tt.ref)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Resolve() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got.Ref() != tt.want {
				t.Fatalf("Resolve() = %v, %v, want %v", got, err, tt.want)
			}
		})
	}
}

// TestResolveProjectDefaultDoesNotListTheGlobalDatasources checks that the default datasource of a project is
// resolved without the global datasources: the global list may be forbidden, or slow.
func TestResolveProjectDefaultDoesNotListTheGlobalDatasources(t *testing.T) {
	perses := &toolsettest.Perses{Datasources: []toolsettest.Datasource{
		{Name: "global", Kind: testKind, Default: true, PluginSpec: proxied},
		{Name: "other", Project: "demo", Kind: testKind, PluginSpec: proxied},
		{Name: "local", Project: "demo", Kind: testKind, Default: true, PluginSpec: proxied},
	}}
	got, err := runtime.New(toolsettest.NewClient(t, perses)).Resolve(t.Context(), newToolset(), &toolset.Ref{Project: "demo"})
	if err != nil || got.Ref() != (toolset.Ref{Name: "local", Project: "demo"}) {
		t.Fatalf("Resolve() = %v, %v, want the project default", got, err)
	}
	if count := perses.Count(http.MethodGet, "/api/v1/globaldatasources"); count != 0 {
		t.Errorf("the global datasources are listed %d times, want 0", count)
	}
	if count := perses.Count(http.MethodGet, "/api/v1/projects/demo/datasources"); count != 1 {
		t.Errorf("the datasources of the project are listed %d times, want 1", count)
	}
}

// TestResolveRejectsInvalidReferences checks that Resolve validates the reference as the datasource argument of the
// tools, for the host tools that don't validate it, without sending a request.
func TestResolveRejectsInvalidReferences(t *testing.T) {
	perses := &toolsettest.Perses{Datasources: []toolsettest.Datasource{{Name: "prom", Kind: testKind, Default: true, PluginSpec: proxied}}}
	rt := runtime.New(toolsettest.NewClient(t, perses))
	for _, tt := range []struct {
		ref  toolset.Ref
		want string
	}{
		{toolset.Ref{Name: "."}, `invalid datasource.name ".": the name can't be "." or ".."`},
		{toolset.Ref{Name: ".."}, `invalid datasource.name "..": the name can't be "." or ".."`},
		{toolset.Ref{Name: "prom", Project: ".."}, `invalid datasource.project "..": the name can't be "." or ".."`},
		{toolset.Ref{Name: "a/b"}, `invalid datasource.name "a/b": the name must match ^[a-zA-Z0-9_.-]+$`},
		{toolset.Ref{Project: "a b"}, `invalid datasource.project "a b": the name must match ^[a-zA-Z0-9_.-]+$`},
		{toolset.Ref{Name: strings.Repeat("a", 76)}, "the name has more than 75 characters"},
	} {
		_, err := rt.Resolve(t.Context(), newToolset(), &tt.ref)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("Resolve(%+v) error = %v, want %q", tt.ref, err, tt.want)
		}
	}
	if requests := perses.Received(); len(requests) > 0 {
		t.Errorf("requests sent for invalid references: %v", requests)
	}
	// The empty names are omitted: the default datasource.
	for _, ref := range []*toolset.Ref{nil, {}, {Name: strings.Repeat("a", 75)}, {Name: "prom", Project: "a.b_c-1"}} {
		if _, err := rt.Resolve(t.Context(), newToolset(), ref); err != nil && strings.Contains(err.Error(), "invalid datasource") {
			t.Errorf("Resolve(%+v) error = %v", ref, err)
		}
	}
}
