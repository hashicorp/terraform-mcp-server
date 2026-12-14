// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package middleware

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolCallTimeout cancels a tool call if it runs longer than timeout, so a slow
// or down HCPT can't hold a call open for minutes. the tool gets canceled
// through its context and the client gets a timeout error instead of whatever
// the tool returned after being canceled. 0 turns it off
func ToolCallTimeout(timeout time.Duration) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" || timeout <= 0 {
				return next(ctx, method, req)
			}

			callCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			result, err := next(callCtx, method, req)

			// only return our timeout error if the call failed because of our
			// deadline. if it finished right at the deadline we keep its result,
			// and if the client went away we keep the original error
			timedOut := errors.Is(callCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
			if !timedOut || (err == nil && !isErrorResult(result)) {
				return result, err
			}

			name := ""
			if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
				name = params.Name
			}
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{
					Text: fmt.Sprintf("tool call %q timed out after %s", name, timeout),
				}},
			}, nil
		}
	}
}

func isErrorResult(result mcp.Result) bool {
	toolResult, ok := result.(*mcp.CallToolResult)
	return ok && toolResult.IsError
}
