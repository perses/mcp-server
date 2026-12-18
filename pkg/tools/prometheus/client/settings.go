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

package client

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/perses/mcp-server/sdk/toolset"
	promDatasource "github.com/perses/plugins/prometheus/sdk/go/datasource"
)

// DefaultScrapeInterval is the scrape interval of a datasource that doesn't set one, as in the Perses UI.
const DefaultScrapeInterval = time.Minute

// Settings are the settings of the plugin spec of a Prometheus datasource that the Perses UI applies to its requests
// (the Perses proxy doesn't).
type Settings struct {
	// QueryParams are added to every request, unless the request sets the same parameter.
	QueryParams map[string]string
	// ScrapeInterval is the minimum step of range queries.
	ScrapeInterval time.Duration
}

// Warnings returns the warnings about the settings of the datasource ref that the MCP server can't apply as the UI
// does.
func (s Settings) Warnings(ref toolset.Ref) []string {
	var warnings []string
	for _, key := range slices.Sorted(maps.Keys(s.QueryParams)) {
		if strings.Contains(s.QueryParams[key], "$") {
			warnings = append(warnings, fmt.Sprintf("the query parameter '%s' of %s may contain a dashboard variable, "+
				"which is sent unresolved: %s", key, ref, s.QueryParams[key]))
		}
	}
	return warnings
}

// Parse reads the plugin spec of a proxied Prometheus datasource and returns its Settings. It is the Parse function
// of the Prometheus toolset.
func Parse(ref toolset.Ref, pluginSpec json.RawMessage) (any, error) {
	var fields map[string]any
	if json.Unmarshal(pluginSpec, &fields) == nil && fields["scrapeInterval"] == "" {
		// Perses accepts an empty scrape interval (the UI saves it when the field is cleared), which means the
		// default one, but the SDK rejects it.
		delete(fields, "scrapeInterval")
		data, err := json.Marshal(fields)
		if err != nil {
			return nil, fmt.Errorf("error reading the plugin spec of %s: %w", ref, err)
		}
		pluginSpec = data
	}
	var plugin promDatasource.PluginSpec
	if err := json.Unmarshal(pluginSpec, &plugin); err != nil {
		return nil, fmt.Errorf("invalid plugin spec of %s: %w", ref, err)
	}
	if plugin.Proxy == nil {
		return nil, toolset.DirectURLError(ref)
	}
	scrapeInterval := time.Duration(plugin.ScrapeInterval)
	if scrapeInterval <= 0 {
		scrapeInterval = DefaultScrapeInterval
	}
	return Settings{QueryParams: plugin.QueryParams, ScrapeInterval: scrapeInterval}, nil
}

// SettingsOf returns the Settings of a datasource resolved with Parse (a Settings or a non-nil *Settings). Other
// settings are an error: falling back to the default settings would drop the query parameters of the datasource,
// e.g. its tenant.
func SettingsOf(ds toolset.Datasource) (Settings, error) {
	switch settings := ds.Settings().(type) {
	case Settings:
		return settings, nil
	case *Settings:
		if settings != nil {
			return *settings, nil
		}
	}
	return Settings{}, fmt.Errorf("the settings of %s are a %T, not Prometheus settings: resolve it with the Parse "+
		"function of the Prometheus toolset", ds.Ref(), ds.Settings())
}
