// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package mcpofficial

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/hashicorp/terraform-mcp-server/pkg/client"
	"github.com/hashicorp/terraform-mcp-server/pkg/instana"
	"github.com/hashicorp/terraform-mcp-server/pkg/instructions"
	"github.com/hashicorp/terraform-mcp-server/pkg/logging"
	"github.com/hashicorp/terraform-mcp-server/pkg/mcp-official/tools/middleware"
	"github.com/hashicorp/terraform-mcp-server/pkg/mcpanalytics"
	"github.com/hashicorp/terraform-mcp-server/pkg/toolsets"
	"github.com/hashicorp/terraform-mcp-server/version"
	instanasdk "github.com/instana/go-sensor"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// maxHeaderBytes limits the total size of request headers. MCP clients only send a
// few small headers (a bearer token is around 90 bytes), so 32 KiB is plenty, and
// anything bigger gets rejected before it reaches our handlers.
const maxHeaderBytes = 32 << 10

type healthResponse struct {
	Status    string `json:"status"`
	Service   string `json:"service"`
	Transport string `json:"transport"`
	Endpoint  string `json:"endpoint"`
	Version   string `json:"version"`
}

// RunHTTPServer builds the go-sdk MCP server and serves it over
// StreamableHTTP until the process receives a shutdown signal. rootCmd is
// needed to resolve the go-sdk logger's level/format/file.
func RunHTTPServer(logger *log.Logger, host string, port string, endpointPath string, heartbeatInterval time.Duration, filter toolsets.ToolFilter, metricsConfig client.MetricsConfig, organizationAllowlist []string, rootCmd *cobra.Command) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rateLimiter := client.NewRateLimitMiddleware(client.LoadRateLimitConfigFromEnv(), logger)

	return streamableHTTPServerInit(ctx, logger, host, port, endpointPath, heartbeatInterval, organizationAllowlist, filter, rateLimiter, metricsConfig, rootCmd)
}

func streamableHTTPServerInit(ctx context.Context, logger *log.Logger, host string, port string, endpointPath string, heartbeatInterval time.Duration, organizationAllowlist []string, filter toolsets.ToolFilter, rateLimiter *client.RateLimitMiddleware, metricsConfig client.MetricsConfig, rootCmd *cobra.Command) error {
	// Ensure endpoint path starts with /
	endpointPath = path.Join("/", endpointPath)
	var handler http.Handler

	// Initialize the Instana collector if enabled (nil when disabled).
	instanaCollector := instana.Setup(logger)

	// Load TLS configuration
	tlsConfig, err := client.GetTLSConfigFromEnv()
	if err != nil {
		return fmt.Errorf("TLS configuration error: %w", err)
	}

	// Log the endpoint path being used
	logger.Infof("Using endpoint path: %s", endpointPath)

	// Check if stateless mode is enabled
	isStateless := shouldUseStatelessMode()
	logger.Infof("Running with stateless mode: %v", isStateless)

	if heartbeatInterval > 0 {
		logger.Infof("HTTP heartbeat enabled with interval: %v", heartbeatInterval)
	}

	// Load CORS configuration
	corsConfig := client.LoadCORSConfigFromEnv()

	// Log CORS configuration
	logger.Infof("CORS Mode: %s", corsConfig.Mode)
	if len(corsConfig.AllowedOrigins) > 0 {
		logger.Infof("Allowed Origins: %s", strings.Join(corsConfig.AllowedOrigins, ", "))
	} else if corsConfig.Mode == "strict" {
		logger.Warnf("No allowed origins configured in strict mode. All cross-origin requests will be rejected.")
	} else if corsConfig.Mode == "development" {
		logger.Infof("Development mode: localhost origins are automatically allowed")
	} else if corsConfig.Mode == "disabled" {
		logger.Warnf("CORS validation is disabled. This is not recommended for production.")
	}

	mux := http.NewServeMux()

	logFile, err := rootCmd.PersistentFlags().GetString("log-file")
	if err != nil {
		return fmt.Errorf("failed to get log file: %w", err)
	}
	slogLevel := logging.SlogLevelFromCommand(rootCmd)
	slogFormat := logging.FormatFromCommand(rootCmd)
	sdkLogger, sdkLogFile, err := logging.NewSlogLogger(logFile, slogLevel, slogFormat)
	if err != nil {
		return fmt.Errorf("failed to initialize MCP slog logger: %w", err)
	}
	if sdkLogFile != nil {
		defer func() {
			if err := sdkLogFile.Close(); err != nil {
				logger.Errorf("Failed to close MCP log file at %s: %v", logFile, err)
			}
		}()
	}
	sdkLogger = sdkLogger.With("component", "mcp-official")

	analytics := mcpanalytics.Start(logger)
	defer analytics.Close()

	streamableServer := newStreamableHandler(heartbeatInterval, isStateless, corsConfig, logger, sdkLogger, organizationAllowlist, filter, rateLimiter, metricsConfig, analytics)
	mux.Handle(endpointPath, streamableServer)
	mux.Handle(endpointPath+"/", streamableServer)
	// Keep the old preview path working for clients that were configured for it
	mux.Handle(endpointPath+"/official", streamableServer)
	mux.Handle(endpointPath+"/official/", streamableServer)

	if redirectURL := os.Getenv("MCP_REDIRECT_ROOT_URL"); redirectURL != "" {
		logger.Infof("Requests to `/` will be redirected to %s", redirectURL)
		// handle root direct if it's configured
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, redirectURL, http.StatusSeeOther)
		})
	}

	// Add health check endpoint
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		response, err := json.Marshal(healthResponse{
			Status:    "ok",
			Service:   "terraform-mcp-server",
			Transport: "streamable-http",
			Endpoint:  endpointPath,
			Version:   version.GetHumanVersion(),
		})
		if err != nil {
			logger.Errorf("Failed to marshal health response: %v", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(response)
	})

	addr := fmt.Sprintf("%s:%s", host, port)
	handler = mux
	if enableOtelMetrics := os.Getenv("OTEL_METRICS_ENABLED"); enableOtelMetrics == "true" {
		// Add http server instrumentation for standard server metrics
		handler = otelhttp.NewHandler(handler, "terraform-mcp-server")
	}
	if instanaCollector != nil {
		// Wrapping the handler so incoming HTTP requests will be able to be traced by Instana
		handler = instanasdk.TracingHandlerFunc(instanaCollector, "", handler.ServeHTTP)
	}

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadTimeout:       30 * time.Second,
		ReadHeaderTimeout: 30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    maxHeaderBytes,
	}

	if tlsConfig != nil {
		httpServer.TLSConfig = tlsConfig.Config
		logger.Infof("TLS enabled with certificate: %s", tlsConfig.CertFile)
	} else {
		if !client.IsLocalHost(host) {
			return fmt.Errorf("TLS is required for non-localhost binding (%s). Set MCP_TLS_CERT_FILE and MCP_TLS_KEY_FILE environment variables", host)
		}
		logger.Warnf("TLS is disabled on StreamableHTTP server; this is not recommended for production")
	}

	// Start server in goroutine
	errC := make(chan error, 1)
	go func() {
		logger.Infof("Starting StreamableHTTP server on %s%s", addr, endpointPath)
		if tlsConfig != nil {
			errC <- httpServer.ListenAndServeTLS(tlsConfig.CertFile, tlsConfig.KeyFile)
		} else {
			errC <- httpServer.ListenAndServe()
		}
	}()

	// Wait for shutdown signal
	select {
	case <-ctx.Done():
		logger.Infof("Shutting down StreamableHTTP server...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	case err := <-errC:
		if err != nil && err != http.ErrServerClosed {
			return fmt.Errorf("StreamableHTTP server error: %w", err)
		}
	}

	return nil
}

// shouldUseStatelessMode returns true if the MCP_SESSION_MODE environment variable is set to "stateless"
func shouldUseStatelessMode() bool {
	mode := strings.ToLower(os.Getenv("MCP_SESSION_MODE"))

	// Explicitly check for "stateless" value
	if mode == "stateless" {
		return true
	}

	// All other values (including empty string, "stateful", or any other value) default to stateful mode
	return false
}

// newStreamableHandler builds the go-sdk StreamableHTTP handler that
// streamableHTTPServerInit mounts on the MCP endpoint. It wires rate limiting,
// session cleanup, metrics, and security wrapping around the go-sdk server.
func newStreamableHandler(heartbeatInterval time.Duration, isStateless bool, corsConfig client.CORSConfig, logger *log.Logger, officialLogger *slog.Logger, organizationAllowlist []string, filter toolsets.ToolFilter, rateLimiter *client.RateLimitMiddleware, metricsConfig client.MetricsConfig, analytics *mcpanalytics.Analytics) http.Handler {
	officialLogger.Info("Creating a go-sdk StreamableHTTP server...")

	// Metrics is added first so it wraps every other middleware, measuring
	// the full round trip and always recording the result
	middlewares := []mcp.Middleware{
		middleware.Metrics(metricsConfig, logger),
		middleware.RateLimit(rateLimiter),
		middleware.ToolLogging(officialLogger),
	}
	if len(organizationAllowlist) > 0 {
		middlewares = append(middlewares, middleware.OrganizationAllowlist(organizationAllowlist, logger))
	}
	serverOpts := []Option{
		WithMiddlewares(middlewares...),
		// Creates each session's clients on start and cleans them up when the
		// client disconnects (shared with the stdio runner)
		WithSessionLifecycle(rateLimiter, logger),
		WithSecurityLogger(logger),
	}
	hcServer := NewServer(version.Version, instructions.Text, heartbeatInterval, officialLogger, filter, serverOpts...)
	analytics.Instrument(hcServer)

	opts := &mcp.StreamableHTTPOptions{
		Stateless:             isStateless,
		Logger:                officialLogger,
		CrossOriginProtection: nil, // disables the SDK's built-in cross-origin protection entirely. CORS already enforced by client.NewSecurityHandler below.
	}

	// Create the base MCP handler
	mcpHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return hcServer
	}, opts)

	// RequireTerraformTokenMiddleware is a no-op unless MCP_REQUIRE_TOKEN is true.
	streamableServer := client.RequireTerraformTokenMiddleware(logger)(mcpHandler)
	streamableServer = client.OrganizationAllowlistMiddleware(organizationAllowlist, logger)(streamableServer)
	streamableServer = client.TerraformContextMiddleware(logger)(streamableServer)
	streamableServer = client.NewSecurityHandler(streamableServer, corsConfig.AllowedOrigins, corsConfig.Mode, logger)
	return streamableServer
}
