// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package middleware

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolCallTimeout(t *testing.T) {
	request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "list_runs"}}

	// waitForCancel acts like a tool stuck on a slow API call
	waitForCancel := func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	t.Run("a call that runs too long gets a timeout error", func(t *testing.T) {
		start := time.Now()
		result, err := ToolCallTimeout(50*time.Millisecond)(waitForCancel)(t.Context(), "tools/call", request)
		require.NoError(t, err)
		assert.Less(t, time.Since(start), time.Second)

		toolResult, ok := result.(*mcp.CallToolResult)
		require.True(t, ok)
		assert.True(t, toolResult.IsError)
		require.Len(t, toolResult.Content, 1)
		assert.Equal(t, `tool call "list_runs" timed out after 50ms`, toolResult.Content[0].(*mcp.TextContent).Text)
	})

	t.Run("a call that finishes in time is untouched", func(t *testing.T) {
		want := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}
		next := func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
			_, hasDeadline := ctx.Deadline()
			assert.True(t, hasDeadline, "the tool should see the deadline")
			return want, nil
		}
		result, err := ToolCallTimeout(time.Minute)(next)(t.Context(), "tools/call", request)
		require.NoError(t, err)
		assert.Same(t, want, result)
	})

	t.Run("a client that cancels keeps the original error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := ToolCallTimeout(time.Minute)(waitForCancel)(ctx, "tools/call", request)
		assert.True(t, errors.Is(err, context.Canceled))
	})

	t.Run("other methods and 0 skip the timeout", func(t *testing.T) {
		next := func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
			_, hasDeadline := ctx.Deadline()
			assert.False(t, hasDeadline)
			return &mcp.ListToolsResult{}, nil
		}
		_, err := ToolCallTimeout(time.Minute)(next)(t.Context(), "tools/list", &mcp.ListToolsRequest{})
		require.NoError(t, err)
		_, err = ToolCallTimeout(0)(next)(t.Context(), "tools/call", request)
		require.NoError(t, err)
	})
}
