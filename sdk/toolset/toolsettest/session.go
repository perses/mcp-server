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
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
	apiClient "github.com/perses/perses/pkg/client/api/v1"
)

// Option configures Connect.
type Option func(*connectOptions)

type connectOptions struct {
	runtime    []toolruntime.Option
	client     *mcp.ClientOptions
	middleware []mcp.Middleware
}

// WithRuntime configures the runtime that binds the tools, e.g. WithRuntime(toolruntime.WithClock(now)).
func WithRuntime(opts ...toolruntime.Option) Option {
	return func(o *connectOptions) { o.runtime = append(o.runtime, opts...) }
}

// WithClientOptions sets the options of the MCP client, e.g. its capabilities.
func WithClientOptions(opts *mcp.ClientOptions) Option {
	return func(o *connectOptions) { o.client = opts }
}

// WithReceivingMiddleware adds middleware to the MCP server, as the MCP server does (mcp.Server.AddReceivingMiddleware).
func WithReceivingMiddleware(middleware ...mcp.Middleware) Option {
	return func(o *connectOptions) { o.middleware = append(o.middleware, middleware...) }
}

// Connect binds the tools of the toolset with the runtime of the MCP server, registers them on an in-memory MCP
// server backed by client (see NewClient) and returns the session of a client connected to it. opts configure the
// runtime, the client and the server.
func Connect(t testing.TB, ts *toolset.Toolset, client apiClient.ClientInterface, opts ...Option) *mcp.ClientSession {
	t.Helper()
	var options connectOptions
	for _, opt := range opts {
		opt(&options)
	}
	bindings, err := toolruntime.New(client, options.runtime...).Bind(ts)
	if err != nil {
		t.Fatalf("binding the toolset: %v", err)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "test-server"}, nil)
	server.AddReceivingMiddleware(options.middleware...)
	for _, binding := range bindings {
		binding.Register(server)
	}
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	if err != nil {
		t.Fatalf("connecting the server: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client"}, options.client).Connect(context.Background(), clientTransport, nil)
	if err != nil {
		t.Fatalf("connecting the client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// CallTool calls a tool and returns its result and its text contents joined by newlines. Nil arguments are sent as
// an empty object. A protocol error fails the test, as tool errors are reported in the result.
func CallTool(t testing.TB, session *mcp.ClientSession, name string, arguments map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	if arguments == nil {
		arguments = map[string]any{}
	}
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatalf("calling %s: %v", name, err)
	}
	var texts []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			texts = append(texts, text.Text)
		}
	}
	return result, strings.Join(texts, "\n")
}
