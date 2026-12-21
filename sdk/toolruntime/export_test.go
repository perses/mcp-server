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

package toolruntime

import (
	"io"

	"github.com/perses/mcp-server/sdk/toolset"
)

const CacheTTL = cacheTTL

// NewLimitedBody returns body limited to toolset.MaxBodyBytes, as the datasource responses.
func NewLimitedBody(body io.ReadCloser) io.ReadCloser {
	return &limitedBody{ReadCloser: body, remaining: toolset.MaxBodyBytes}
}

// CacheSize returns the number of datasources cached for the toolset.
func (r *Runtime) CacheSize(ts *toolset.Toolset) int {
	res := r.resolverOf(ts)
	res.mutex.Lock()
	defer res.mutex.Unlock()
	return len(res.cache)
}
