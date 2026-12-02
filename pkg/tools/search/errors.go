// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package search

import (
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	log "github.com/sirupsen/logrus"
)

func toolErrorf(logger *log.Logger, toolName, format string, args ...any) (*mcp.CallToolResult, error) {
	message := fmt.Sprintf(format, args...)
	if logger != nil {
		logger.Errorf("%s: tool error", toolName)
	}
	return mcp.NewToolResultError(message), nil
}
