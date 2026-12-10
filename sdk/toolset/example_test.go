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

package toolset_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/sdk/toolset/toolsettest"
)

// The code of the toolset is the example of sdk/README.md: keep them in sync.

// Toolset returns the toolset of a fictional AcmeDatasource plugin.
func Toolset() *toolset.Toolset {
	return &toolset.Toolset{
		Name:        "acme",
		Kind:        "AcmeDatasource",
		DisplayName: "Acme",
		Parse:       parseAcme,
		Tools: []toolset.Tool{
			toolset.NewTool(&mcp.Tool{
				Name:        "perses_list_acme_services",
				Description: "Lists the services of an Acme datasource, optionally filtered by a search string.",
				Annotations: toolset.ReadOnlyAnnotations("List Acme services"),
				InputSchema: &jsonschema.Schema{
					Type: "object",
					Properties: map[string]*jsonschema.Schema{
						"search": {Type: "string", Description: "Case-insensitive substring of the service names."},
					},
					// Closed schema: unknown properties are rejected. The server adds the datasource property.
					AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
				},
			}, listServices),
		},
	}
}

// parseAcme checks the plugin spec of a datasource: the tools only query datasources with a Perses proxy.
func parseAcme(ref toolset.Ref, pluginSpec json.RawMessage) (any, error) {
	var spec struct {
		Proxy *json.RawMessage `json:"proxy"`
	}
	if err := json.Unmarshal(pluginSpec, &spec); err != nil {
		return nil, fmt.Errorf("invalid plugin spec of %s: %w", ref, err)
	}
	if spec.Proxy == nil {
		return nil, toolset.DirectURLError(ref)
	}
	return nil, nil
}

type listServicesInput struct {
	Search string `json:"search,omitempty"`
}

type listServicesOutput struct {
	Datasource toolset.Ref `json:"datasource"`
	Services   []string    `json:"services"`
}

func listServices(ctx context.Context, env toolset.Env, input listServicesInput) (any, error) {
	// Check the input before resolving the datasource, which may query Perses.
	if len(input.Search) > 100 {
		return nil, errors.New("search must have at most 100 characters")
	}
	ds, err := env.Datasource(ctx)
	if err != nil {
		return nil, err
	}
	address := ds.URL("api/v1/services")
	query := address.Query()
	query.Set("search", input.Search)
	address.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := ds.HTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("error querying %s: %w", ds.Ref(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("error querying %s: %w", ds.Ref(), err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &toolset.HTTPError{Status: resp.Status, Message: toolset.ErrorMessage(body)}
	}
	output := listServicesOutput{Datasource: ds.Ref()}
	if err := json.Unmarshal(body, &output.Services); err != nil {
		return nil, fmt.Errorf("invalid Acme response from %s: %w", ds.Ref(), err)
	}
	return &output, nil
}

func Example() {
	for _, tool := range Toolset().Tools {
		fmt.Println(tool.Definition.Name)
	}
	// Output: perses_list_acme_services
}

func TestAcmeToolset(t *testing.T) {
	toolsettest.Check(t, Toolset())
	perses := &toolsettest.Perses{
		Datasources: []toolsettest.Datasource{{
			Name: "acme", Kind: "AcmeDatasource", Default: true,
			PluginSpec: map[string]any{"proxy": map[string]any{"kind": "HTTPProxy", "spec": map[string]any{"url": "http://acme.invalid"}}},
		}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/proxy/globaldatasources/acme/api/v1/services" || r.URL.Query().Get("search") != "pay" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, `["payments"]`)
		}),
	}
	session := toolsettest.Connect(t, Toolset(), toolsettest.NewClient(t, perses))
	res, got := toolsettest.CallTool(t, session, "perses_list_acme_services", map[string]any{"search": "pay"})
	if want := `{"datasource":{"name":"acme"},"services":["payments"]}`; res.IsError || got != want {
		t.Errorf("perses_list_acme_services = %s, want %s", got, want)
	}
	for _, raw := range []string{`{}`, `{"proxy":null}`} {
		if _, err := parseAcme(toolset.Ref{Name: "acme"}, json.RawMessage(raw)); !errors.Is(err, toolset.ErrNoProxy) {
			t.Errorf("parseAcme(%s) error = %v, want %v", raw, err, toolset.ErrNoProxy)
		}
	}
}
