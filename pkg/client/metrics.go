// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/hashicorp/terraform-mcp-server/version"
	"github.com/mark3labs/mcp-go/mcp"
	log "github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

type MetricsConfig struct {
	Enabled               bool
	Endpoint              string                   // URL of your OTel Collector or backend
	ExportInterval        time.Duration            // Controls the frequency of metric flushes
	ServiceName           string                   // ServiceName identifies the source of the metrics (e.g., "terraform-mcp-server")
	ServiceVersion        string                   // ServiceVersion helps track metrics across different deployments
	MeterProvider         *sdkmetric.MeterProvider // MeterProvider is the OTel provider used to create instruments
	Attributes            []attribute.KeyValue     // Attributes are global labels applied to every metric emitted
	EnableRuntimeMetrics  bool                     // EnableRuntimeMetrics toggles the collection of Go runtime stats (GC, Memory)
	ToolCounter           metric.Int64Counter      // ToolCounter tracks the total number of tool calls initiated
	ErrorCounter          metric.Int64Counter      // Error count
	ToolCallLatencyBucket metric.Float64Histogram  // Latency distribution
	ClientTypeCounter     metric.Int64Counter      // Client type count (e.g. cli, cpi, vscode, web etc.)
	OrgToolCallCounter    metric.Int64Counter      // Successful tool calls per Terraform organization (used to count distinct organizations)
}

type ClientInfo struct {
	Name        string
	Version     string
	Title       string
	Description string
}

func DefaultMetricsConfig() MetricsConfig {
	return MetricsConfig{
		Enabled:              false,
		Endpoint:             "localhost:4318",
		ExportInterval:       2 * time.Second,
		ServiceName:          "terraform-mcp-server",
		ServiceVersion:       version.GetHumanVersion(),
		MeterProvider:        nil,
		Attributes:           []attribute.KeyValue{},
		EnableRuntimeMetrics: true,
	}
}

func LoadMetricsConfigFromEnv(logger *log.Logger) MetricsConfig {
	config := DefaultMetricsConfig()
	if endpoint := os.Getenv("OTEL_METRICS_ENDPOINT"); endpoint != "" {
		config.Endpoint = endpoint
		logger.Infof("Using env value for OTEL_METRICS_ENDPOINT: %s", endpoint)
	} else {
		logger.Infof("OTEL_METRICS_ENDPOINT not set in env, using default: %s", config.Endpoint)
	}
	if interval := os.Getenv("OTEL_METRICS_EXPORT_INTERVAL"); interval != "" {
		if dur, err := time.ParseDuration(interval); err == nil {
			config.ExportInterval = dur
			logger.Infof("Using env value for OTEL_METRICS_EXPORT_INTERVAL: %s", interval)
		} else {
			logger.Warnf("Error parsing OTEL_METRICS_EXPORT_INTERVAL: %v", err)
			logger.Infof("Using default export interval: %s", config.ExportInterval)
		}
	} else {
		logger.Infof("OTEL_METRICS_EXPORT_INTERVAL not set in env, using default: %s", config.ExportInterval)
	}
	if serviceName := os.Getenv("OTEL_METRICS_SERVICE_NAME"); serviceName != "" {
		config.ServiceName = serviceName
		logger.Infof("Using env value for OTEL_METRICS_SERVICE_NAME: %s", serviceName)
	} else {
		logger.Infof("OTEL_METRICS_SERVICE_NAME not set in env, using default: %s", config.ServiceName)
	}
	if serviceVersion := os.Getenv("OTEL_METRICS_SERVICE_VERSION"); serviceVersion != "" {
		config.ServiceVersion = serviceVersion
		logger.Infof("Using env value for OTEL_METRICS_SERVICE_VERSION: %s", serviceVersion)
	} else {
		logger.Infof("OTEL_METRICS_SERVICE_VERSION not set in env, using default: %s", config.ServiceVersion)
	}
	if enabled := os.Getenv("OTEL_METRICS_ENABLED"); enabled == "true" {
		config.Enabled = true
		logger.Infof("OTEL_METRICS_ENABLED set to true in env, enabling metrics")
	} else {
		logger.Infof("OTEL_METRICS_ENABLED not set in env, using default: %t", config.Enabled)
	}
	return config
}

// ErrorTypeAttributeKey labels mcp_tool_errors_total with why the call failed,
// so expired tokens and hcpt being down don't look the same
const ErrorTypeAttributeKey = "error.type"

// error.type values on top of the api error codes (unauthorized, not_found,
// conflict, rate_limited, unavailable)
const (
	ErrorTypeTimeout  = "timeout"
	ErrorTypeCanceled = "canceled"
	ErrorTypeOther    = "other"
)

// RecordToolCallByName is the common core of RecordToolCall,
// shared by the mark3labs before/after-hook path and the go-sdk middleware
// path (pkg/mcp-official/tools/middleware.Metrics). errors get error.type
// other, use RecordToolCallWithErrorType when you know why it failed
func RecordToolCallByName(ctx context.Context, startTime time.Time, toolErr bool, toolName string, config MetricsConfig, logger *log.Logger) {
	RecordToolCallWithErrorType(ctx, startTime, toolErr, "", toolName, config, logger)
}

// RecordToolCallWithErrorType records a tool call like RecordToolCallByName,
// and labels a failed one with errorType. an empty errorType is recorded as other
func RecordToolCallWithErrorType(ctx context.Context, startTime time.Time, toolErr bool, errorType, toolName string, config MetricsConfig, logger *log.Logger) {
	if !config.Enabled || config.ToolCounter == nil {
		logger.Debugf("Either metrics are not enabled or ToolCounter is NIL! Initialization failed.")
		return
	}
	// Calculate latency
	elapsed := time.Since(startTime).Seconds()
	attrs := metric.WithAttributes(
		attribute.String("tool.name", toolName),
		attribute.String("service.name", config.ServiceName),
		attribute.String("service.version", config.ServiceVersion),
	)
	// Record tool call count
	config.ToolCounter.Add(ctx, 1, attrs)
	// Record Latency (Histogram)
	config.ToolCallLatencyBucket.Record(ctx, elapsed, attrs)
	// Record errors if any
	if toolErr {
		if errorType == "" {
			errorType = ErrorTypeOther
		}
		config.ErrorCounter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("tool.name", toolName),
			attribute.String("service.name", config.ServiceName),
			attribute.String("service.version", config.ServiceVersion),
			attribute.String(ErrorTypeAttributeKey, errorType),
		))
		logger.Errorf("Recorded error for tool %s", toolName)
	}
}

func RecordToolCall(ctx context.Context, startTime time.Time, toolErr bool, id any, message *mcp.CallToolRequest, config MetricsConfig, logger *log.Logger) {
	logger.Infof("Recording tool call for tool: %s id: %v", message.Params.Name, id)
	RecordToolCallByName(ctx, startTime, toolErr, message.Params.Name, config, logger)
	if !toolErr {
		RecordOrgToolCall(ctx, message.GetString(OrgNameArgument, ""), config, logger)
	}
}

// OrgAttributeKey is the metric attribute that carries the Terraform organization name
const OrgAttributeKey = "terraform.org.name"

// RecordOrgToolCall counts one successful tool call against the Terraform
// organization it targeted, so dashboards can count distinct organizations
// (distinct values of the terraform.org.name attribute) using the server.
//
// It is shared by the mark3labs path (RecordToolCall) and the go-sdk path
// (pkg/mcp-official/tools/middleware.Metrics). Callers must only invoke it for
// calls that did not fail: failed calls include typos, unknown organizations
// and organizations rejected by the allowlist, none of which are real usage
// and all of which would add junk series. Tools without a terraform_org_name
// argument pass an empty orgName and are skipped
func RecordOrgToolCall(ctx context.Context, orgName string, config MetricsConfig, logger *log.Logger) {
	if !config.Enabled || config.OrgToolCallCounter == nil {
		logger.Debugf("Either metrics are not enabled or OrgToolCallCounter is NIL! Initialization failed.")
		return
	}
	orgName = NormalizeOrgName(orgName)
	if orgName == "" {
		return
	}
	config.OrgToolCallCounter.Add(ctx, 1, metric.WithAttributes(
		attribute.String(OrgAttributeKey, orgName),
		attribute.String("service.name", config.ServiceName),
		attribute.String("service.version", config.ServiceVersion),
	))
}

// NormalizeOrgName trims and lowercases an organization name so the same
// organization is never counted twice
func NormalizeOrgName(orgName string) string {
	return strings.ToLower(strings.TrimSpace(orgName))
}

// RecordClientType records the type and version of the client making the tool call (e.g., CLI, VSCode, Web, etc.)
func RecordClientType(ctx context.Context, ci ClientInfo, config MetricsConfig, logger *log.Logger) {
	logger.Infof("Recording client type for client: %s version: %s title: %s description: %s", ci.Name, ci.Version, ci.Title, ci.Description)
	if !config.Enabled || config.ClientTypeCounter == nil {
		logger.Debugf("Either metrics are not enabled or ClientTypeCounter is NIL! Initialization failed.")
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("client.name", ci.Name),
		attribute.String("client.version", ci.Version),
		attribute.String("client.title", ci.Title),
		attribute.String("client.description", ci.Description),
		attribute.String("service.name", config.ServiceName),
		attribute.String("service.version", config.ServiceVersion),
	)
	config.ClientTypeCounter.Add(ctx, 1, attrs)
}
