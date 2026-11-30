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
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	apiClient "github.com/perses/perses/pkg/client/api/v1"
	"github.com/perses/perses/pkg/client/perseshttp"
	"github.com/perses/spec/go/datasource"
)

// cacheTTL is how long a resolved datasource is reused.
const cacheTTL = 30 * time.Second

var errNoProxy = errors.New("the MCP server queries datasources through the Perses proxy: configure a proxy on it")

// DirectURLError is returned when the datasource is only reachable by a browser.
func DirectURLError(ref Ref) error {
	return fmt.Errorf("%s uses a directUrl, reachable by the browser only: %w", ref, errNoProxy)
}

// Ref identifies a datasource. Project is empty for a global datasource.
type Ref struct {
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
}

func (d Ref) String() string {
	if d.Project == "" {
		return fmt.Sprintf("global datasource '%s'", d.Name)
	}
	return fmt.Sprintf("datasource '%s' of project '%s'", d.Name, d.Project)
}

// label returns the reference as listed in errors, e.g. "prom (global)".
func (d Ref) label() string {
	if d.Project == "" {
		return d.Name + " (global)"
	}
	return fmt.Sprintf("%s (project %s)", d.Name, d.Project)
}

type cacheEntry[T any] struct {
	datasource T
	expires    time.Time
}

// Resolver resolves a (possibly partial) datasource reference for one plugin kind.
//
// The resolved datasources are cached for cacheTTL and shared by all the tool calls. This is right as long as the
// MCP server queries Perses with a single identity (the credentials of its configuration): with per-user
// credentials, the cache must be keyed by user, as users may see different datasources.
type Resolver[T any] struct {
	client apiClient.ClientInterface
	kind   string
	name   string
	parse  func(Ref, datasource.Spec) (T, error)
	now    func() time.Time
	mutex  sync.Mutex
	cache  map[Ref]cacheEntry[T]
}

func NewResolver[T any](client apiClient.ClientInterface, kind, name string, parse func(Ref, datasource.Spec) (T, error)) *Resolver[T] {
	return &Resolver[T]{client: client, kind: kind, name: name, parse: parse, now: time.Now, cache: map[Ref]cacheEntry[T]{}}
}

// Resolve returns the datasource to query:
//   - name given: that datasource (project datasource when project is set, global otherwise), which must be a
//     datasource of the requested kind;
//   - name omitted, project given: the default datasource of the requested kind of the project, else the global one;
//   - name and project omitted: the default global datasource of the requested kind.
//
// When no datasource of the requested kind is marked as default but there is exactly one that the Perses proxy can query
// (project and global), it is used. The datasource must have a proxy: a directUrl is only reachable by the browser.
func (r *Resolver[T]) Resolve(input *Ref) (T, error) {
	var zero T
	var key Ref
	if input != nil {
		key = *input
	}
	r.mutex.Lock()
	entry, ok := r.cache[key]
	r.mutex.Unlock()
	if ok && r.now().Before(entry.expires) {
		return entry.datasource, nil
	}
	resolved, err := r.resolveUncached(key)
	if err != nil {
		return zero, err
	}
	r.mutex.Lock()
	now := r.now()
	// Remove the expired entries, e.g. of deleted datasources, so that the cache only keeps the recent keys.
	for k, e := range r.cache {
		if !now.Before(e.expires) {
			delete(r.cache, k)
		}
	}
	r.cache[key] = cacheEntry[T]{datasource: resolved, expires: now.Add(cacheTTL)}
	r.mutex.Unlock()
	return resolved, nil
}

// candidate is a datasource of the requested kind that may be the default one.
type candidate struct {
	ref  Ref
	spec datasource.Spec
}

func (r *Resolver[T]) resolveUncached(key Ref) (T, error) {
	var zero T
	if key.Name != "" {
		return r.resolveNamed(key)
	}
	// The default of the project wins over the global one: the global datasources are only listed without it.
	var candidates []candidate
	if key.Project != "" {
		datasources, err := r.client.Datasource(key.Project).List("")
		if err != nil {
			return zero, fmt.Errorf("error listing the datasources of project '%s': %w", key.Project, err)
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
	globals, err := r.client.GlobalDatasource().List("")
	if err != nil {
		// Without the global read permission, the datasources of the project are the only candidates. Without
		// project candidates, the error is kept: it explains why no datasource is found.
		var reqErr *perseshttp.RequestError
		if len(candidates) == 0 || !errors.As(err, &reqErr) || reqErr.StatusCode != http.StatusForbidden {
			return zero, fmt.Errorf("error listing the global datasources: %w", err)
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
	var usable []T
	var available, unusable []string
	for _, c := range candidates {
		resolved, resolveErr := r.parse(c.ref, c.spec)
		if resolveErr != nil {
			unusable = append(unusable, resolveErr.Error())
			continue
		}
		usable = append(usable, resolved)
		available = append(available, c.ref.label())
	}
	switch len(usable) {
	case 0:
		if len(unusable) > 0 {
			return zero, fmt.Errorf("no %s datasource can be used: %s", r.name, strings.Join(unusable, "; "))
		}
		return zero, fmt.Errorf("no %s datasource found: create one in Perses or pass datasource.name", r.name)
	case 1:
		// No default but a single datasource of the requested kind that can be queried: no ambiguity.
		return usable[0], nil
	}
	return zero, fmt.Errorf("no default %s datasource found: pass datasource.name (and datasource.project for a project datasource), available %s datasources: %s", r.name, r.name,
		strings.Join(available, ", "))
}

// resolveDefault resolves the datasource marked as default among candidates, if any (found). The default is the one
// users expect: when it can't be used, the error is returned rather than another datasource picked.
func (r *Resolver[T]) resolveDefault(candidates []candidate) (resolved T, found bool, err error) {
	for _, c := range candidates {
		if c.spec.Default {
			resolved, err = r.parse(c.ref, c.spec)
			if err != nil {
				return resolved, true, fmt.Errorf("the default %s datasource can't be used: %w", r.name, err)
			}
			return resolved, true, nil
		}
	}
	return resolved, false, nil
}

func (r *Resolver[T]) resolveNamed(key Ref) (T, error) {
	var zero T
	var spec datasource.Spec
	if key.Project != "" {
		ds, err := r.client.Datasource(key.Project).Get(key.Name)
		if err != nil {
			return zero, fmt.Errorf("error retrieving %s: %w", key, err)
		}
		spec = ds.Spec
	} else {
		ds, err := r.client.GlobalDatasource().Get(key.Name)
		if err != nil {
			return zero, fmt.Errorf("error retrieving %s (set datasource.project for a project datasource): %w", key, err)
		}
		spec = ds.Spec
	}
	if spec.Plugin.Kind != r.kind {
		return zero, fmt.Errorf("%s is a %s, not a %s", key, spec.Plugin.Kind, r.kind)
	}
	return r.parse(key, spec)
}

// candidates returns the datasources of the requested kind in a scope, sorted by name.
func (r *Resolver[T]) candidates(specs map[string]datasource.Spec, project string) []candidate {
	var candidates []candidate
	for name, spec := range specs {
		if spec.Plugin.Kind == r.kind {
			candidates = append(candidates, candidate{ref: Ref{Name: name, Project: project}, spec: spec})
		}
	}
	slices.SortFunc(candidates, func(a, b candidate) int { return cmp.Compare(a.ref.Name, b.ref.Name) })
	return candidates
}
