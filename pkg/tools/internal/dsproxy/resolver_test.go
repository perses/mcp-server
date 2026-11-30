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

package dsproxy

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/perses/mcp-server/pkg/tools/internal/tooltest"
	"github.com/perses/spec/go/datasource"
)

func TestResolveCachesAndRefreshesByReference(t *testing.T) {
	type resolution struct {
		ref     Ref
		setting string
	}
	var version atomic.Int64
	perses := &tooltest.Perses{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
				"kind": "TestDatasource", "spec": map[string]any{"version": version.Load()},
			}},
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode([]any{document}); err != nil {
			t.Error(err)
		}
	})}
	client := tooltest.NewClient(t, perses).V1()
	resolver := NewResolver(client, "TestDatasource", "Test", func(ref Ref, spec datasource.Spec) (resolution, error) {
		settings, err := json.Marshal(spec.Plugin.Spec)
		return resolution{ref: ref, setting: string(settings)}, err
	})
	now := time.Now()
	resolver.now = func() time.Time { return now }

	project := &Ref{Project: "demo"}
	for _, tt := range []struct {
		ref  *Ref
		want Ref
	}{{nil, Ref{Name: "global"}}, {project, Ref{Name: "local", Project: "demo"}}} {
		got, err := resolver.Resolve(tt.ref)
		if want := (resolution{ref: tt.want, setting: `{"version":0}`}); err != nil || got != want {
			t.Fatalf("Resolve(%v) = %+v, %v, want %+v", tt.ref, got, err, want)
		}
	}
	version.Store(1)
	now = now.Add(cacheTTL - time.Second)
	got, err := resolver.Resolve(nil)
	if err != nil || got.setting != `{"version":0}` || len(perses.Received()) != 2 {
		t.Fatalf("cached resolution = %+v, %v, requests = %v", got, err, perses.Received())
	}
	now = now.Add(time.Second)
	got, err = resolver.Resolve(nil)
	if err != nil || got.setting != `{"version":1}` || len(perses.Received()) != 3 {
		t.Fatalf("refreshed resolution = %+v, %v, requests = %v", got, err, perses.Received())
	}
	if len(resolver.cache) != 1 {
		t.Fatalf("cache has %d entries after expiry, want 1", len(resolver.cache))
	}
}
