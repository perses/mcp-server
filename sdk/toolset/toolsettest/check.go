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

package toolsettest

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
)

// MaxDescriptionLength is the maximum length of a tool description: the descriptions of all the tools are sent to
// the model.
const MaxDescriptionLength = 1500

var toolNamePattern = regexp.MustCompile(`perses_[a-z0-9_-]+`)

// Check checks that the toolset follows the conventions of the MCP server: the runtime binds it (e.g. the input schemas
// reject the unknown properties), the tool names start with "perses_" and contain the toolset name, the tools are
// read-only and not destructive, their descriptions are set and short, and the instructions only mention the
// registered tools of the toolset.
func Check(t testing.TB, ts *toolset.Toolset) {
	t.Helper()
	for _, problem := range check(ts) {
		t.Error(problem)
	}
}

func check(ts *toolset.Toolset) []string {
	if _, err := toolruntime.New(nil).Bind(ts); err != nil {
		return []string{fmt.Sprintf("binding the toolset: %v", err)}
	}
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	var names []string
	for _, tool := range ts.Tools {
		name := tool.Definition.Name
		names = append(names, name)
		if !strings.HasPrefix(name, "perses_") || !strings.Contains(name, ts.Name) {
			report("tool %s: the name must start with perses_ and contain %s", name, ts.Name)
		}
		if a := tool.Definition.Annotations; a == nil || !a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
			report("tool %s: the annotations must be read-only and not destructive (see toolset.ReadOnlyAnnotations)", name)
		}
		if description := tool.Definition.Description; description == "" || len(description) > MaxDescriptionLength {
			report("tool %s: the description has %d characters, want 1 to %d", name, len(description), MaxDescriptionLength)
		}
	}
	if ts.Instructions == nil {
		return problems
	}
	// The tools of the toolset that the instructions mention, when all of them or none of them are registered.
	for _, all := range []bool{true, false} {
		for _, instruction := range ts.Instructions(func(string) bool { return all }) {
			for _, mentioned := range toolNamePattern.FindAllString(instruction, -1) {
				if !strings.Contains(mentioned, ts.Name) {
					// A tool of the server, e.g. perses_list_global_datasources.
					continue
				}
				if !all {
					report("the instructions mention %s when no tool is registered: %s", mentioned, instruction)
				} else if !slices.Contains(names, mentioned) {
					report("the instructions mention %s, which is not a tool of the toolset: %s", mentioned, instruction)
				}
			}
		}
	}
	return problems
}
