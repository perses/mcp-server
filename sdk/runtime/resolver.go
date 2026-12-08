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

package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/perses/mcp-server/sdk/toolset"
	apiClient "github.com/perses/perses/pkg/client/api/v1"
	"github.com/perses/perses/pkg/client/perseshttp"
	"github.com/perses/spec/go/common"
	"github.com/perses/spec/go/datasource"
)

// cacheTTL is how long a resolved datasource is reused.
const cacheTTL = 30 * time.Second

// label returns the reference as listed in errors, e.g. "prom (global)".
func label(ref toolset.Ref) string {
	if ref.Project == "" {
		return ref.Name + " (global)"
	}
	return fmt.Sprintf("%s (project %s)", ref.Name, ref.Project)
}

type cacheEntry struct {
	datasource *proxyDatasource
	expires    time.Time
}

// resolver resolves a (possibly partial) datasource reference for the plugin kind of a toolset.
//
// The resolved datasources are cached for cacheTTL and shared by all the tool calls. This is right as long as the
// MCP server queries Perses with a single identity (the credentials of its configuration): with per-user
// credentials, the cache must be keyed by user, as users may see different datasources.
type resolver struct {
	client apiClient.ClientInterface
	kind   string
	// name is the name of the datasources in errors, e.g. "Prometheus".
	name  string
	parse func(toolset.Ref, json.RawMessage) (any, error)
	now   func() time.Time
	mutex sync.Mutex
	cache map[toolset.Ref]cacheEntry
}

func newResolver(client apiClient.ClientInterface, ts *toolset.Toolset, now func() time.Time) *resolver {
	return &resolver{client: client, kind: ts.Kind, name: ts.DisplayName, parse: ts.Parse, now: now, cache: map[toolset.Ref]cacheEntry{}}
}

// Resolve returns the datasource to query:
//   - name given: that datasource (project datasource when project is set, global otherwise), which must be a
//     datasource of the requested kind;
//   - name omitted, project given: the default datasource of the requested kind of the project, else the global one;
//   - name and project omitted: the default global datasource of the requested kind.
//
// When no datasource of the requested kind is marked as default but there is exactly one that the Perses proxy can query
// (project and global), it is used. The datasource must have a proxy: a directUrl is only reachable by the browser.
func (r *resolver) Resolve(ctx context.Context, input *toolset.Ref) (*proxyDatasource, error) {
	var key toolset.Ref
	if input != nil {
		key = *input
	}
	r.mutex.Lock()
	entry, ok := r.cache[key]
	r.mutex.Unlock()
	if ok && r.now().Before(entry.expires) {
		return entry.datasource, nil
	}
	resolved, err := r.resolveUncached(withContext(ctx, r.client), key)
	if err != nil {
		sanitizeURLErrors(err)
		return nil, err
	}
	r.mutex.Lock()
	now := r.now()
	// Remove the expired entries, e.g. of deleted datasources, so that the cache only keeps the recent keys.
	for k, e := range r.cache {
		if !now.Before(e.expires) {
			delete(r.cache, k)
		}
	}
	r.cache[key] = cacheEntry{datasource: resolved, expires: now.Add(cacheTTL)}
	r.mutex.Unlock()
	return resolved, nil
}

// cacheSize returns the number of cached datasources.
func (r *resolver) cacheSize() int {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return len(r.cache)
}

// candidate is a datasource of the requested kind that may be the default one.
type candidate struct {
	ref  toolset.Ref
	spec datasource.Spec
}

// load parses the plugin spec of a datasource of the requested kind.
func (r *resolver) load(ref toolset.Ref, spec datasource.Spec) (*proxyDatasource, error) {
	pluginSpec, err := json.Marshal(spec.Plugin.Spec)
	if err != nil {
		return nil, fmt.Errorf("error reading the plugin spec of %s: %w", ref, err)
	}
	settings, err := r.parse(ref, pluginSpec)
	if err != nil {
		return nil, err
	}
	return newProxyDatasource(r.client.RESTClient(), ref, settings)
}

func (r *resolver) resolveUncached(client apiClient.ClientInterface, key toolset.Ref) (*proxyDatasource, error) {
	if key.Name != "" {
		return r.resolveNamed(client, key)
	}
	// The default of the project wins over the global one: the global datasources are only listed without it.
	var candidates []candidate
	if key.Project != "" {
		datasources, err := client.Datasource(key.Project).List("")
		if err != nil {
			return nil, fmt.Errorf("error listing the datasources of project '%s': %w", key.Project, err)
		}
		specs := map[string]datasource.Spec{}
		for _, ds := range datasources {
			specs[ds.Metadata.Name] = ds.Spec
		}
		projectCandidates := r.candidates(specs, key.Project)
		if resolved, found, err := r.resolveDefault(projectCandidates); found {
			return resolved, err
		}
		candidates = projectCandidates
	}
	globals, err := client.GlobalDatasource().List("")
	if err != nil {
		// Without the global read permission, the datasources of the project are the only candidates. Without
		// project candidates, the error is kept: it explains why no datasource is found.
		var reqErr *perseshttp.RequestError
		if len(candidates) == 0 || !errors.As(err, &reqErr) || reqErr.StatusCode != http.StatusForbidden {
			return nil, fmt.Errorf("error listing the global datasources: %w", err)
		}
		globals = nil
	}
	specs := map[string]datasource.Spec{}
	for _, ds := range globals {
		specs[ds.Metadata.Name] = ds.Spec
	}
	globalCandidates := r.candidates(specs, "")
	if resolved, found, err := r.resolveDefault(globalCandidates); found {
		return resolved, err
	}
	candidates = append(candidates, globalCandidates...)

	// No default: the only datasource that can be queried, if any.
	var usable []*proxyDatasource
	var available, unusable []string
	for _, c := range candidates {
		resolved, resolveErr := r.load(c.ref, c.spec)
		if resolveErr != nil {
			unusable = append(unusable, resolveErr.Error())
			continue
		}
		usable = append(usable, resolved)
		available = append(available, label(c.ref))
	}
	switch len(usable) {
	case 0:
		if len(unusable) > 0 {
			return nil, fmt.Errorf("no %s datasource can be used: %s", r.name, strings.Join(unusable, "; "))
		}
		return nil, fmt.Errorf("no %s datasource found: create one in Perses or pass datasource.name", r.name)
	case 1:
		// No default but a single datasource of the requested kind that can be queried: no ambiguity.
		return usable[0], nil
	}
	return nil, fmt.Errorf("no default %s datasource found: pass datasource.name (and datasource.project for a project datasource), available %s datasources: %s", r.name, r.name,
		strings.Join(available, ", "))
}

// resolveDefault resolves the datasource marked as default among candidates, if any (found). The default is the one
// users expect: when it can't be used, the error is returned rather than another datasource picked.
func (r *resolver) resolveDefault(candidates []candidate) (resolved *proxyDatasource, found bool, err error) {
	for _, c := range candidates {
		if c.spec.Default {
			resolved, err = r.load(c.ref, c.spec)
			if err != nil {
				return nil, true, fmt.Errorf("the default %s datasource can't be used: %w", r.name, err)
			}
			return resolved, true, nil
		}
	}
	return nil, false, nil
}

func (r *resolver) resolveNamed(client apiClient.ClientInterface, key toolset.Ref) (*proxyDatasource, error) {
	var spec datasource.Spec
	if key.Project != "" {
		ds, err := client.Datasource(key.Project).Get(key.Name)
		if err != nil {
			return nil, fmt.Errorf("error retrieving %s: %w", key, err)
		}
		spec = ds.Spec
	} else {
		ds, err := client.GlobalDatasource().Get(key.Name)
		if err != nil {
			return nil, fmt.Errorf("error retrieving %s (set datasource.project for a project datasource): %w", key, err)
		}
		spec = ds.Spec
	}
	if spec.Plugin.Kind != r.kind {
		return nil, fmt.Errorf("%s is a %s, not a %s", key, spec.Plugin.Kind, r.kind)
	}
	return r.load(key, spec)
}

// candidates returns the datasources of the requested kind in a scope, sorted by name.
func (r *resolver) candidates(specs map[string]datasource.Spec, project string) []candidate {
	var candidates []candidate
	for name, spec := range specs {
		if spec.Plugin.Kind == r.kind {
			candidates = append(candidates, candidate{ref: toolset.Ref{Name: name, Project: project}, spec: spec})
		}
	}
	slices.SortFunc(candidates, func(a, b candidate) int { return cmp.Compare(a.ref.Name, b.ref.Name) })
	return candidates
}

// withContext returns a copy of client whose requests are bound to ctx, as the Perses client doesn't take a context:
// a canceled tool call then interrupts the requests in flight. Any credentials or query parameters in the Perses base
// URL are stripped from the URL visible to perseshttp (so connection errors don't expose them) and restored on the
// outgoing requests by contextTransport.
func withContext(ctx context.Context, client apiClient.ClientInterface) apiClient.ClientInterface {
	rest := client.RESTClient()
	httpClient := *rest.Client
	var base *url.URL
	baseURL := rest.BaseURL
	if baseURL != nil && baseURL.URL != nil {
		base = baseURL.URL
		baseURL = &common.URL{URL: publicURL(base)}
	}
	httpClient.Transport = &contextTransport{ctx: ctx, base: base, next: rest.Client.Transport}
	return apiClient.NewWithClient(&perseshttp.RESTClient{Headers: rest.Headers, BaseURL: baseURL, Client: &httpClient})
}

type contextTransport struct {
	ctx  context.Context
	base *url.URL
	next http.RoundTripper
}

func (t *contextTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	outgoing := req.Clone(withoutValues(t.ctx))
	if t.base != nil && outgoing.URL != nil &&
		strings.EqualFold(outgoing.URL.Scheme, t.base.Scheme) && strings.EqualFold(outgoing.URL.Host, t.base.Host) {
		if t.base.User != nil {
			user := *t.base.User
			outgoing.URL.User = &user
			// http.Client only converts URL.User to a Basic Authorization header before calling RoundTrip.
			if outgoing.Header.Get("Authorization") == "" {
				password, _ := t.base.User.Password()
				outgoing.SetBasicAuth(t.base.User.Username(), password)
			}
		}
		if t.base.RawQuery != "" {
			outgoing.URL.RawQuery = mergeQuery(t.base.RawQuery, outgoing.URL.RawQuery)
			outgoing.URL.ForceQuery = false
		}
	}
	resp, err := next.RoundTrip(outgoing)
	if err != nil {
		sanitizeURLErrors(err)
		return nil, err
	}
	resp.Request = req
	return resp, nil
}
