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

package permcp

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/perses/common/async"
	"github.com/perses/common/set"
	apiclient "github.com/perses/perses/pkg/client/api"
	"github.com/perses/perses/pkg/client/config"
	"github.com/sirupsen/logrus"

	"github.com/perses/mcp-server/pkg/mcpapp"
	"github.com/perses/mcp-server/pkg/tools"
	"github.com/perses/mcp-server/pkg/tools/dashboard"
	"github.com/perses/mcp-server/pkg/tools/datasource"
	"github.com/perses/mcp-server/pkg/tools/ephemeraldashboard"
	"github.com/perses/mcp-server/pkg/tools/globaldatasource"
	"github.com/perses/mcp-server/pkg/tools/globalrole"
	"github.com/perses/mcp-server/pkg/tools/globalrolebinding"
	"github.com/perses/mcp-server/pkg/tools/globalvariable"
	"github.com/perses/mcp-server/pkg/tools/migrate"
	"github.com/perses/mcp-server/pkg/tools/panels"
	"github.com/perses/mcp-server/pkg/tools/plugin"
	"github.com/perses/mcp-server/pkg/tools/project"
	prommcp "github.com/perses/mcp-server/pkg/tools/prometheus/mcptools"
	"github.com/perses/mcp-server/pkg/tools/resource"
	"github.com/perses/mcp-server/pkg/tools/role"
	"github.com/perses/mcp-server/pkg/tools/rolebinding"
	"github.com/perses/mcp-server/pkg/tools/schema"
	"github.com/perses/mcp-server/pkg/tools/validate"
	"github.com/perses/mcp-server/pkg/tools/variable"
	"github.com/perses/mcp-server/sdk/toolruntime"
	"github.com/perses/mcp-server/sdk/toolset"
	"github.com/perses/mcp-server/ui"
)

func New(cfg Config) (async.SimpleTask, error) {
	persesClient, err := initializePersesClient(cfg)
	if err != nil {
		return nil, err
	}

	logrus.WithField("url", cfg.PersesServer.URL).Info("Perses client initialized")

	// The view is empty when the server is built without it.
	view, _ := loadPanelsView()
	mcpServer, selection, err := newMCPServer(cfg, persesClient, datasourceToolsets(), view)
	if err != nil {
		return nil, err
	}

	return &server{
		cfg:       cfg,
		mcpServer: mcpServer,
		tools:     selection,
	}, nil
}

// newMCPServer builds the MCP server: it selects the tools of the configuration among the tools of the resources, of
// the datasource toolsets and of the panels (left out when panelsView is empty), and registers them.
func newMCPServer(cfg Config, persesClient apiclient.ClientInterface, toolsets []*toolset.Toolset, panelsView string) (*mcp.Server, toolSelection, error) {
	// The tools are selected first: the instructions are built from them, so that they never mention a missing tool.
	allTools, err := buildTools(persesClient, toolsets, panelsView)
	if err != nil {
		return nil, toolSelection{}, err
	}
	selection := selectTools(allTools, cfg)
	// Logged by Execute, only when the panels tools would have been registered.
	selection.withoutPanelsView = panelsView == "" && selection.selects(tools.Resource(prommcp.Name))

	mcpServer := mcp.NewServer(&mcp.Implementation{
		Name:  "perses-mcp-server",
		Title: "Perses MCP Server"},
		&mcp.ServerOptions{
			Instructions: buildInstructions(toolsets, selection.selected),
			Capabilities: &mcp.ServerCapabilities{
				Tools: &mcp.ToolCapabilities{ListChanged: false},
			},
		})
	mcpServer.AddReceivingMiddleware(recoverPanics, mcpapp.HideAppOnlyTools)

	for _, tool := range selection.selected {
		tool.RegisterWith(mcpServer)
	}
	return mcpServer, selection, nil
}

func initializePersesClient(cfg Config) (apiclient.ClientInterface, error) {
	restClient, err := config.NewRESTClient(cfg.PersesServer)
	if err != nil {
		return nil, fmt.Errorf("error creating Perses REST client: %w", err)
	}

	return apiclient.NewWithClient(restClient), nil
}

type server struct {
	async.SimpleTask
	// cfg contains the server configuration settings
	cfg Config
	// mcpServer is the Model Context Protocol server instance
	mcpServer *mcp.Server
	// tools are the registered and the skipped tools, logged when the server starts
	tools toolSelection
}

func (s *server) Execute(ctx context.Context, cancelFunc context.CancelFunc) error {
	logrus.WithFields(logrus.Fields{
		"read_only": s.cfg.ReadOnly,
		"transport": s.cfg.Transport,
	}).Info("Starting Perses MCP Server")

	// The tools are registered by New, before the application configures the logs: they are logged here.
	s.tools.log()
	// start server
	// The channel is buffered, so the go routine is not blocked when the transport stops after the end of this method.
	transportErr := make(chan error, 1)
	go func() {
		if s.cfg.Transport == HTTPTransport {
			transportErr <- s.runHTTPTransport()
		} else {
			transportErr <- s.runStdioTransport(ctx)
		}
	}()

	logrus.WithField("transport", s.cfg.Transport).Info("Perses MCP Server is running")

	// Wait for the end of the task or cancellation
	select {
	case err := <-transportErr:
		// The transport stopped by itself (for example, the HTTP address is already in use, or the stdio client closed the connection).
		// If the MCP server stopped, we want to stop the whole application.
		// That's why we are calling the parent cancelFunc.
		// It cancels ctx, so ctx is checked before: when the application is already stopping, the error is caused by the cancellation.
		stopping := ctx.Err() != nil
		cancelFunc()
		if err != nil && !stopping {
			// The application exits with the status code 1 when the task stopping it returns an error.
			return fmt.Errorf("%s transport stopped unexpectedly: %w", s.cfg.Transport, err)
		}
	case <-ctx.Done():
		// Cancellation requested by the parent context
		logrus.Debug("server cancellation requested")
	}
	return nil
}

// loadPanelsView is replaced by the tests, which don't depend on the views being built.
var loadPanelsView = ui.PanelsHTML

// buildTools returns the tools of all the resources and of the datasource toolsets. panelsView is the view of
// perses_render_panels: its tools are left out when it is empty. An error means that a toolset is invalid, that its
// name is the name of another resource (the resources setting selects the toolsets by name), or that two tools have
// the same name (the server would keep only one of them).
func buildTools(persesClient apiclient.ClientInterface, toolsets []*toolset.Toolset, panelsView string) ([]*tools.Tool, error) {
	if err := checkToolsetNames(toolsets); err != nil {
		return nil, err
	}
	v1Client := persesClient.V1()
	// The runtime is shared by the toolsets and the panels, which resolve the Prometheus datasources as its tools.
	rt := toolruntime.New(v1Client)
	resources := []resource.Resource{
		project.New(v1Client),
		dashboard.New(persesClient),
		ephemeraldashboard.New(v1Client),
		datasource.New(v1Client),
		globaldatasource.New(v1Client),
		role.New(v1Client),
		globalrole.New(v1Client),
		rolebinding.New(v1Client),
		globalrolebinding.New(v1Client),
		variable.New(v1Client),
		globalvariable.New(v1Client),
		plugin.New(v1Client),
		schema.New(v1Client),
		validate.New(persesClient),
		migrate.New(persesClient),
	}

	var allTools []*tools.Tool
	for _, r := range resources {
		allTools = append(allTools, r.GetTools()...)
	}
	for _, ts := range toolsets {
		bindings, err := rt.Bind(ts)
		if err != nil {
			return nil, fmt.Errorf("invalid datasource toolset: %w", err)
		}
		for _, b := range bindings {
			allTools = append(allTools, &tools.Tool{
				MCPTool:      b.Tool,
				IsWriteTool:  !b.ReadOnly,
				ResourceType: tools.Resource(ts.Name),
				RegisterWith: b.Register,
			})
		}
	}
	allTools = append(allTools, panels.New(persesClient, rt, panelsView).GetTools()...)
	if err := checkToolNames(allTools); err != nil {
		return nil, err
	}
	return allTools, nil
}

// checkToolsetNames checks that the name of every toolset is a resource of its own: neither a core resource nor the
// name of another toolset.
func checkToolsetNames(toolsets []*toolset.Toolset) error {
	resources := set.New(tools.CoreResources...)
	for _, ts := range toolsets {
		if ts == nil {
			continue
		}
		resource := tools.Resource(ts.Name)
		if resources.Contains(resource) {
			return fmt.Errorf("invalid datasource toolset %s (kind %s): %s is already the name of a resource", ts.Name, ts.Kind, ts.Name)
		}
		resources.Add(resource)
	}
	return nil
}

// checkToolNames checks that the tool names are unique.
func checkToolNames(allTools []*tools.Tool) error {
	names := set.New[string]()
	for _, tool := range allTools {
		if names.Contains(tool.MCPTool.Name) {
			return fmt.Errorf("duplicate tool %s (resource %s)", tool.MCPTool.Name, tool.ResourceType)
		}
		names.Add(tool.MCPTool.Name)
	}
	return nil
}

// toolSelection is the result of the read_only and resources filtering of the tools.
type toolSelection struct {
	selected        []*tools.Tool
	skippedResource []*tools.Tool
	skippedReadOnly []*tools.Tool
	// withoutPanelsView is true when the server is built without the view of perses_render_panels, whose tools would
	// have been selected.
	withoutPanelsView bool
}

// selectTools returns the tools to register: the tools of the allowed resources (all when none is configured),
// without the write tools in read-only mode.
func selectTools(allTools []*tools.Tool, cfg Config) toolSelection {
	// Build allowed resources set for filtering
	allowedResources := set.New(cfg.AllowedResources...)
	filterByResource := len(cfg.AllowedResources) > 0

	var selection toolSelection
	for _, tool := range allTools {
		switch {
		// Skip tools not in allowed resources (if filtering is enabled)
		case filterByResource && !allowedResources.Contains(string(tool.ResourceType)):
			selection.skippedResource = append(selection.skippedResource, tool)
		// Skip write tools in read-only mode
		case cfg.ReadOnly && tool.IsWriteTool:
			selection.skippedReadOnly = append(selection.skippedReadOnly, tool)
		default:
			selection.selected = append(selection.selected, tool)
		}
	}
	return selection
}

// selects returns true when a tool of resource is selected.
func (t toolSelection) selects(resource tools.Resource) bool {
	return slices.ContainsFunc(t.selected, func(tool *tools.Tool) bool { return tool.ResourceType == resource })
}

func (t toolSelection) log() {
	if t.withoutPanelsView {
		logrus.Warnf("this server is built without the MCP Apps views: %s is not available (see ui/mcp-apps)",
			panels.RenderPanelsToolName)
	}
	for _, tool := range t.skippedResource {
		logrus.WithFields(logrus.Fields{
			"tool":         tool.MCPTool.Name,
			"resourceType": tool.ResourceType,
		}).Debug("Skipping tool which is not in allowed resources")
	}
	for _, tool := range t.skippedReadOnly {
		logrus.WithField("tool", tool.MCPTool.Name).Debug("Skipping write tool in read-only mode")
	}
	logrus.WithFields(logrus.Fields{
		"registered":       len(t.selected),
		"skipped_readonly": len(t.skippedReadOnly),
		"skipped_resource": len(t.skippedResource),
		"total":            len(t.selected) + len(t.skippedReadOnly) + len(t.skippedResource),
	}).Info("Tools registered successfully")
}

func (s *server) runStdioTransport(ctx context.Context) error {
	logrus.Info("Running MCP server with stdio transport")
	return s.mcpServer.Run(ctx, &mcp.StdioTransport{})
}

func (s *server) runHTTPTransport() error {
	handler := mcp.NewStreamableHTTPHandler(func(req *http.Request) *mcp.Server {
		return s.mcpServer
	}, nil)

	httpServer := &http.Server{
		Addr:              s.cfg.ListenAddress,
		ReadTimeout:       30 * time.Second,
		ReadHeaderTimeout: 10 * time.Second,
		Handler:           handler,
	}
	return httpServer.ListenAndServe()
}

func (s *server) String() string {
	return "MCP server"
}
