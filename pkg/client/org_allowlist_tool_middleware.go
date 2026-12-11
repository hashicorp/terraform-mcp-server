// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	log "github.com/sirupsen/logrus"
)

// OrgNameArgument is the tool argument holding the organization name for a tool call
const OrgNameArgument = "terraform_org_name"

func OrganizationAllowlistToolMiddleware(allowlist []string, logger *log.Logger) server.ToolHandlerMiddleware {
	allowedOrganizations := BuildAllowedOrganizationsMap(allowlist)

	return func(nextToolHandler server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			// Skip allowlist enforcement for tools without an organization argument.
			organizationName := strings.ToLower(strings.TrimSpace(request.GetString(OrgNameArgument, "")))
			if organizationName == "" {
				return nextToolHandler(ctx, request)
			}

			if _, allowed := allowedOrganizations[organizationName]; !allowed {
				LogSecurityEvent(ctx, logger, SecurityEvent{
					Event:        SecurityEventOrganizationNotAllowed,
					Tool:         request.Params.Name,
					Organization: organizationName,
					Reason:       "organization is not in the allowlist",
				})
				return mcp.NewToolResultError(fmt.Sprintf(
					"Terraform organization %q is not allowed by this server", organizationName)), nil
			}

			return nextToolHandler(ctx, request)
		}
	}
}

// BuildAllowedOrganizationsMap builds a lookup set from allowlist
func BuildAllowedOrganizationsMap(allowlist []string) map[string]struct{} {
	allowedOrganizations := make(map[string]struct{}, len(allowlist))
	for _, organizationName := range allowlist {
		if organizationName != "" {
			allowedOrganizations[organizationName] = struct{}{}
		}
	}
	return allowedOrganizations
}
