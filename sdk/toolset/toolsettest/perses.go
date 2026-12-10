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

// Package toolsettest helps testing the toolsets of the datasource plugins end to end: it serves a fake Perses API
// with datasources and their proxy, connects an MCP client to the tools of a toolset bound by the runtime of the MCP
// server, and checks that a toolset follows the conventions of the server.
package toolsettest

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	apiClient "github.com/perses/perses/pkg/client/api/v1"
	"github.com/perses/perses/pkg/client/perseshttp"
	"github.com/perses/spec/go/common"
)

// Authorization is the Authorization header sent by the clients of NewClient.
const Authorization = "Bearer test-token"

// Request is a request received by Perses.
type Request struct {
	Method        string
	Path          string
	RawQuery      string
	Body          string
	ContentType   string
	Authorization string
}

// Datasource is a datasource served by Perses. Project is empty for a global datasource.
type Datasource struct {
	Name    string
	Project string
	Kind    string
	Default bool
	// PluginSpec is the plugin spec, served as is. Nil is served as an empty object.
	PluginSpec map[string]any
}

// Perses is a fake Perses API. It serves the get and list requests of the global and project datasources of
// Datasources, as used by the runtime to resolve them, lets Handler answer the other requests, e.g. the requests to
// the datasource proxy (/proxy/...), and records all the requests. The fields must not change while it serves.
type Perses struct {
	Datasources []Datasource
	// Handler answers the requests other than the datasource API. Without it, they get a 404 error.
	Handler http.Handler
	// ForbidGlobalList makes the list of the global datasources fail with 403, as for a user without the global
	// read permission.
	ForbidGlobalList bool

	mutex    sync.Mutex
	requests []Request
}

func (p *Perses) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	p.mutex.Lock()
	p.requests = append(p.requests, Request{
		Method:        r.Method,
		Path:          r.URL.Path,
		RawQuery:      r.URL.RawQuery,
		Body:          string(body),
		ContentType:   r.Header.Get("Content-Type"),
		Authorization: r.Header.Get("Authorization"),
	})
	p.mutex.Unlock()
	if r.Method == http.MethodGet && p.serveDatasources(w, r) {
		return
	}
	if p.Handler == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "unexpected request " + r.Method + " " + r.URL.Path})
		return
	}
	p.Handler.ServeHTTP(w, r)
}

// Received returns the requests received so far.
func (p *Perses) Received() []Request {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	return append([]Request(nil), p.requests...)
}

// Count returns the number of requests received for the method and path.
func (p *Perses) Count(method, path string) int {
	count := 0
	for _, request := range p.Received() {
		if request.Method == method && request.Path == path {
			count++
		}
	}
	return count
}

// serveDatasources serves a request of the datasource API, and reports whether it did.
func (p *Perses) serveDatasources(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 3 || parts[0] != "api" || parts[1] != "v1" {
		return false
	}
	var project, name string
	switch {
	case parts[2] == "globaldatasources" && len(parts) <= 4:
		if len(parts) == 4 {
			name = parts[3]
		} else if p.ForbidGlobalList {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "forbidden"})
			return true
		}
	case parts[2] == "projects" && len(parts) >= 5 && len(parts) <= 6 && parts[4] == "datasources":
		project = parts[3]
		if len(parts) == 6 {
			name = parts[5]
		}
	default:
		return false
	}
	found := []any{}
	for _, ds := range p.Datasources {
		if ds.Project == project && (name == "" || ds.Name == name) {
			found = append(found, encodeDatasource(ds))
		}
	}
	switch {
	case name == "":
		writeJSON(w, http.StatusOK, found)
	case len(found) == 0:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "document not found"})
	default:
		writeJSON(w, http.StatusOK, found[0])
	}
	return true
}

func encodeDatasource(ds Datasource) map[string]any {
	pluginSpec := ds.PluginSpec
	if pluginSpec == nil {
		pluginSpec = map[string]any{}
	}
	kind := "GlobalDatasource"
	metadata := map[string]any{"name": ds.Name}
	if ds.Project != "" {
		kind = "Datasource"
		metadata["project"] = ds.Project
	}
	return map[string]any{
		"kind":     kind,
		"metadata": metadata,
		"spec": map[string]any{
			"default": ds.Default,
			"plugin":  map[string]any{"kind": ds.Kind, "spec": pluginSpec},
		},
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// NewClient serves handler, e.g. a Perses, on a test HTTP server and returns a Perses client sending Authorization
// to it.
func NewClient(t testing.TB, handler http.Handler) apiClient.ClientInterface {
	t.Helper()
	return apiClient.NewWithClient(NewRESTClient(t, handler))
}

// NewRESTClient serves handler, e.g. a Perses, on a test HTTP server and returns a REST client sending Authorization
// to it. It makes the other Perses clients, e.g. the full API client of the server:
// api.NewWithClient(NewRESTClient(t, perses)).
func NewRESTClient(t testing.TB, handler http.Handler) *perseshttp.RESTClient {
	t.Helper()
	httpServer := httptest.NewServer(handler)
	t.Cleanup(httpServer.Close)
	return &perseshttp.RESTClient{
		BaseURL: common.MustParseURL(httpServer.URL),
		Client:  httpServer.Client(),
		Headers: map[string]string{"Authorization": Authorization},
	}
}
