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

package prometheus

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/perses/mcp-server/pkg/tools/internal/dsproxy"
	promDatasource "github.com/perses/plugins/prometheus/sdk/go/datasource"
	"github.com/perses/spec/go/datasource"
)

// prometheusDatasourceKind is the plugin kind of Prometheus datasources.
const prometheusDatasourceKind = promDatasource.PluginKind

// defaultScrapeInterval is the scrape interval of a datasource that doesn't set one, as in the Perses UI.
const defaultScrapeInterval = time.Minute

// DatasourceRef identifies a Prometheus datasource. An omitted name selects the default.
type DatasourceRef = dsproxy.Ref

// resolvedDatasource is a Prometheus datasource to query, with the settings of its plugin spec that the Perses UI
// applies to its requests (the Perses proxy doesn't).
type resolvedDatasource struct {
	ref DatasourceRef
	// queryParams are added to every request, unless the request sets the same parameter.
	queryParams map[string]string
	// scrapeInterval is the minimum step of range queries.
	scrapeInterval time.Duration
}

// warnings returns the warnings about the settings of the datasource that the MCP server can't apply as the UI does.
func (d resolvedDatasource) warnings() []string {
	var warnings []string
	for _, key := range slices.Sorted(maps.Keys(d.queryParams)) {
		if strings.Contains(d.queryParams[key], "$") {
			warnings = append(warnings, fmt.Sprintf("the query parameter '%s' of %s may contain a dashboard variable, "+
				"which is sent unresolved: %s", key, d.ref, d.queryParams[key]))
		}
	}
	return warnings
}

// newResolvedDatasource reads the plugin spec of a proxied Prometheus datasource.
func newResolvedDatasource(ref DatasourceRef, spec datasource.Spec) (resolvedDatasource, error) {
	pluginSpec := spec.Plugin.Spec
	if fields, isMap := pluginSpec.(map[string]any); isMap && fields["scrapeInterval"] == "" {
		// Perses accepts an empty scrape interval (the UI saves it when the field is cleared), which means the
		// default one, but the SDK rejects it.
		withoutInterval := maps.Clone(fields)
		delete(withoutInterval, "scrapeInterval")
		pluginSpec = withoutInterval
	}
	data, err := json.Marshal(pluginSpec)
	if err != nil {
		return resolvedDatasource{}, fmt.Errorf("error reading the plugin spec of %s: %w", ref, err)
	}
	var plugin promDatasource.PluginSpec
	if err = json.Unmarshal(data, &plugin); err != nil {
		return resolvedDatasource{}, fmt.Errorf("invalid plugin spec of %s: %w", ref, err)
	}
	if plugin.Proxy == nil {
		return resolvedDatasource{}, dsproxy.DirectURLError(ref)
	}
	scrapeInterval := time.Duration(plugin.ScrapeInterval)
	if scrapeInterval <= 0 {
		scrapeInterval = defaultScrapeInterval
	}
	return resolvedDatasource{ref: ref, queryParams: plugin.QueryParams, scrapeInterval: scrapeInterval}, nil
}
