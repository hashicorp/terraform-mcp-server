// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package mcpofficial

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/hashicorp/terraform-mcp-server/pkg/logging"
	"github.com/hashicorp/terraform-mcp-server/pkg/mcp-official/resources"
	"github.com/hashicorp/terraform-mcp-server/pkg/mcp-official/tools"
	"github.com/hashicorp/terraform-mcp-server/pkg/mcp-official/tools/middleware"
	"github.com/hashicorp/terraform-mcp-server/pkg/toolsets"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	log "github.com/sirupsen/logrus"
)

// serverConfig holds server settings, set via Options like WithMiddlewares
// and WithOnSession, so NewServer's signature stays stable as we add more.
type serverConfig struct {
	mcpOpts     mcp.ServerOptions
	middlewares []mcp.Middleware
	onSession   []func(context.Context, *mcp.ServerSession)
	// securityLogger logs security events. It's the logrus logger so every
	// event has the same shape, with component mcp-security instead of the
	// official logger's component mcp-official.
	securityLogger *log.Logger
}

type Option func(*serverConfig)

// cacheTTL is how long clients can cache list results, server/discover and
// resource reads. Tool lists are private and the other results are public
const cacheTTL = time.Hour

// ToolCallTimeoutEnv is the max time a tool call can run, as a go duration
// like 90s or 2m. 0 turns it off
const ToolCallTimeoutEnv = "MCP_TOOL_CALL_TIMEOUT"

// defaultToolCallTimeout gives our slowest tool enough time. get_sentinel_mock
// polls a plan export for up to a minute
const defaultToolCallTimeout = 2 * time.Minute

func toolCallTimeout(logger *slog.Logger) time.Duration {
	value := strings.TrimSpace(os.Getenv(ToolCallTimeoutEnv))
	if value == "" {
		return defaultToolCallTimeout
	}
	timeout, err := time.ParseDuration(value)
	if err != nil || timeout < 0 {
		logger.Warn("invalid tool call timeout, using the default", "env", ToolCallTimeoutEnv, "value", value, "default", defaultToolCallTimeout)
		return defaultToolCallTimeout
	}
	return timeout
}

// WithOnSession registers fn to run once per session, right after the client
// finishes MCP initialization ("notifications/initialized"). fn is called
// synchronously, so any long-running cleanup (e.g. waiting for the session
// to end) should be started in its own goroutine.
func WithOnSession(fn func(context.Context, *mcp.ServerSession)) Option {
	return func(cfg *serverConfig) {
		cfg.onSession = append(cfg.onSession, fn)
	}
}

// WithSecurityLogger sets the logger security events from the server's own
// middleware are written to.
func WithSecurityLogger(logger *log.Logger) Option {
	return func(cfg *serverConfig) {
		cfg.securityLogger = logger
	}
}

// WithMiddlewares attaches receiving middleware to the server. Middleware
// runs on every incoming MCP request (tool calls, list calls, etc.) — each
// middleware can inspect/reject a request before it reaches its handler, or
// pass it through with next(ctx, method, req).
func WithMiddlewares(mw ...mcp.Middleware) Option {
	return func(cfg *serverConfig) {
		cfg.middlewares = append(cfg.middlewares, mw...)
	}
}

func NewServer(version, instructions string, heartbeatInterval time.Duration, logger *slog.Logger, filter toolsets.ToolFilter, opts ...Option) *mcp.Server {
	cfg := &serverConfig{mcpOpts: mcp.ServerOptions{Instructions: instructions, Logger: logger}}
	if heartbeatInterval > 0 {
		logger.Info("HTTP heartbeat enabled", "interval", heartbeatInterval)
		cfg.mcpOpts.KeepAlive = heartbeatInterval
	}
	for _, opt := range opts {
		opt(cfg)
	}
	cfg.mcpOpts.SetCacheable = func(_ context.Context, req mcp.Request, c *mcp.Cacheable) {
		c.TTLMs = int(cacheTTL.Milliseconds())
		c.CacheScope = "public"

		if _, ok := req.(*mcp.ListToolsRequest); ok {
			// Tool visibility depends on whether the caller has a Terraform token
			c.CacheScope = "private"
		}
	}

	if len(cfg.onSession) > 0 {
		cfg.mcpOpts.InitializedHandler = func(ctx context.Context, req *mcp.InitializedRequest) {
			session, _ := req.GetSession().(*mcp.ServerSession)
			for _, fn := range cfg.onSession {
				fn(ctx, session)
			}
		}
	}

	// Always hide tools that need a Terraform token from users who dont have it
	// Added last so it is the innermost middleware and sees the final list
	cfg.middlewares = append(cfg.middlewares, middleware.TFEToolVisibility(logging.WrapSlog(logger)))

	svr := mcp.NewServer(&mcp.Implementation{Name: "terraform-mcp-server", Version: version}, &cfg.mcpOpts)

	// TODO - Must attach after construction - AddReceivingMiddleware isn't a ServerOptions field.
	// APIErrors goes last so it's closest to the tools and labels the result
	// before it's passed back out through the other middlewares.
	// The timeout goes first so it covers the whole call, and the logging and
	// metrics middlewares still see the error the tool hit when it was canceled.
	middlewares := append([]mcp.Middleware{middleware.ToolCallTimeout(toolCallTimeout(logger))}, cfg.middlewares...)
	svr.AddReceivingMiddleware(append(middlewares, middleware.APIErrors(cfg.securityLogger))...)

	tools.RegisterTools(svr, logger, filter)
	resources.RegisterResources(svr, logger)
	resources.RegisterResourceTemplates(svr, logger)
	return svr
}
