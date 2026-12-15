// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package middleware

import (
	"context"
	"encoding/json"
	"time"

	tfeclient "github.com/hashicorp/terraform-mcp-server/pkg/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	log "github.com/sirupsen/logrus"
)

// Metrics is the go-sdk equivalent of main.go's attachMetricsHooks. Unlike
// the mark3labs hooks, it doesn't need a sessionClientInfo cache populated by
// a separate AddAfterInitialize hook — ServerSession.InitializeParams()
// already gives us the client info directly.
func Metrics(metricsConfig tfeclient.MetricsConfig, logger *log.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" || !metricsConfig.Enabled {
				return next(ctx, method, req)
			}
			params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
			if !ok {
				return next(ctx, method, req)
			}

			if session, ok := req.GetSession().(*mcp.ServerSession); ok && session != nil {
				if ip := session.InitializeParams(); ip != nil && ip.ClientInfo != nil {
					tfeclient.RecordClientType(ctx, tfeclient.ClientInfo{
						Name:        ip.ClientInfo.Name,
						Version:     ip.ClientInfo.Version,
						Title:       ip.ClientInfo.Title,
						Description: ip.ClientInfo.Description,
					}, metricsConfig, logger)
				}
			}

			start := time.Now()
			result, err := next(ctx, method, req)

			toolErr := err != nil
			if res, ok := result.(*mcp.CallToolResult); ok && res != nil && res.IsError {
				toolErr = true
			}
			errorType := ""
			if toolErr {
				errorType = toolErrorType(ctx, result)
			}
			tfeclient.RecordToolCallWithErrorType(ctx, start, toolErr, errorType, params.Name, metricsConfig, logger)
			// Only successful calls count as an organization using the server
			if !toolErr {
				tfeclient.RecordOrgToolCall(ctx, orgNameFromArguments(params.Arguments), metricsConfig, logger)
			}

			return result, err
		}
	}
}

// toolErrorType is why a tool call failed, for the error.type label. APIErrors
// runs inside this and puts the api error code in _meta, timeouts and cancels
// show up on ctx, and anything else is other
func toolErrorType(ctx context.Context, result mcp.Result) string {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return tfeclient.ErrorTypeTimeout
	case context.Canceled:
		return tfeclient.ErrorTypeCanceled
	}
	if res, ok := result.(*mcp.CallToolResult); ok && res != nil {
		if code, ok := res.Meta[MetaErrorCode].(string); ok && code != "" {
			return code
		}
	}
	return tfeclient.ErrorTypeOther
}

// orgNameFromArguments returns the terraform_org_name argument of a tool call,
// or "" when it is absent or malformed. Arguments arrive as raw JSON on the
// go-sdk path, so only that one field is decoded
func orgNameFromArguments(arguments json.RawMessage) string {
	if len(arguments) == 0 {
		return ""
	}
	var args struct {
		TerraformOrgName string `json:"terraform_org_name"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return ""
	}
	return args.TerraformOrgName
}
