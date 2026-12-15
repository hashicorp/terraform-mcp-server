// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package mcpmark3labs

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-mcp-server/pkg/client"
	"github.com/hashicorp/terraform-mcp-server/pkg/mcpanalytics"
	"github.com/hashicorp/terraform-mcp-server/pkg/toolsets"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

type posthogCapture struct {
	mu     sync.Mutex
	events []map[string]any
}

func (c *posthogCapture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()

	var body io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		reader, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, "invalid gzip", http.StatusBadRequest)
			return
		}
		defer reader.Close()
		body = reader
	}

	var payload struct {
		Batch []map[string]any `json:"batch"`
	}
	if err := json.NewDecoder(body).Decode(&payload); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	c.mu.Lock()
	c.events = append(c.events, payload.Batch...)
	c.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"status":1}`)
}

// bearerTransport adds the test caller's token to every MCP HTTP request.
type bearerTransport struct {
	token string
}

func (b bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(clone)
}

func TestPosthogStatelessHTTP(t *testing.T) {
	const token = "test-hcpt-token"
	const secretArgument = "private-query-sentinel"
	const secretResponse = "private-response-sentinel"

	lookupStarted := make(chan string, 1)
	release := make(chan struct{})

	var once sync.Once
	releaseLookup := func() {
		once.Do(func() { close(release) })
	}

	var mu sync.Mutex
	var orgTokens []string

	// Fake HCP Terraform. The org lookup blocks until the test releases it.
	hcpt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v2/ping":
			w.WriteHeader(http.StatusOK)

		case r.URL.Path == "/api/v2/organizations/acme/workspaces":
			w.Header().Set("Content-Type", "application/vnd.api+json")

			if r.URL.Query().Get("search[name]") == "error-sentinel" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"errors":[{"status":"400","detail":"private-error-sentinel"}]}`)
				return
			}

			_, _ = io.WriteString(w, `{"data":[{"type":"workspaces","id":"ws-test","attributes":{"name":"private-response-sentinel","created-at":"2026-01-01T00:00:00Z"}}]}`)

		case r.URL.Path == "/api/v2/organizations/acme":
			auth := r.Header.Get("Authorization")

			mu.Lock()
			orgTokens = append(orgTokens, auth)
			mu.Unlock()

			select {
			case lookupStarted <- auth:
			default:
			}

			select {
			case <-release:
			case <-r.Context().Done():
				return
			}

			w.Header().Set("Content-Type", "application/vnd.api+json")
			_, _ = io.WriteString(w, `{"data":{"type":"organizations","id":"acme","attributes":{"external-id":"org-test-123"}}}`)

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(hcpt.Close)
	t.Cleanup(releaseLookup)

	t.Setenv("TFE_ADDRESS", hcpt.URL)
	t.Setenv("TFE_TOKEN", "")
	t.Setenv("MCP_REQUIRE_TOKEN", "false")
	t.Setenv("MCP_ORGANIZATION_ALLOWLIST", "")

	// Fake PostHog captures the events the analytics client sends.
	collector := &posthogCapture{}
	posthogServer := httptest.NewServer(collector)
	t.Cleanup(posthogServer.Close)

	t.Setenv("MCP_POSTHOG_PROJECT_TOKEN", "phc_test")
	t.Setenv("MCP_POSTHOG_HOST", posthogServer.URL)

	logger := log.New()
	logger.SetOutput(io.Discard)

	analytics := mcpanalytics.Start(logger)
	require.NotNil(t, analytics)

	handler := getOfficialStreamableServer(
		context.Background(),
		0,
		true, // stateless
		client.CORSConfig{Mode: "disabled"},
		logger,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil, // org allowlist
		toolsets.NewIndividualToolFilter([]string{"list_workspaces"}),
		// this test makes a dozen calls in a row from one client, so don't let
		// the per-client rate limit get in the way
		client.NewRateLimitMiddleware(client.RateLimitConfig{
			GlobalLimit: rate.Inf, GlobalBurst: 1,
			PerSessionLimit: rate.Inf, PerSessionBurst: 1,
		}, logger),
		client.MetricsConfig{},
		analytics,
	)

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	session, err := mcp.NewClient(
		&mcp.Implementation{Name: "integration-test", Version: "1"},
		nil,
	).Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:             server.URL,
		HTTPClient:           &http.Client{Transport: bearerTransport{token: token}},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	call := func(search string) *mcp.CallToolResult {
		t.Helper()

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		result, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "list_workspaces",
			Arguments: map[string]any{
				"terraform_org_name": "acme",
				"search_query":       search,
			},
		})
		require.NoError(t, err)
		return result
	}

	// The first tool call must finish even while the org lookup is blocked.
	require.False(t, call(secretArgument).IsError)

	select {
	case got := <-lookupStarted:
		require.Equal(t, "Bearer "+token, got)
	case <-time.After(time.Second):
		t.Fatal("organization lookup did not start")
	}

	// Let the lookup finish, then make later calls that can use its cached ID.
	releaseLookup()
	for i := 0; i < 10; i++ {
		time.Sleep(30 * time.Millisecond)
		require.False(t, call(secretArgument).IsError)
	}

	// Generate a failed call whose error text contains a sentinel.
	failed := call("error-sentinel")
	require.True(t, failed.IsError)
	require.NotEmpty(t, failed.Content)

	failedText, ok := failed.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	require.Contains(t, failedText.Text, "private-error-sentinel")

	// Flush queued events before inspecting them.
	analytics.Close()

	collector.mu.Lock()
	defer collector.mu.Unlock()

	encoded, err := json.Marshal(collector.events)
	require.NoError(t, err)

	require.NotContains(t, string(encoded), token)
	require.NotContains(t, string(encoded), secretArgument)
	require.NotContains(t, string(encoded), secretResponse)
	require.NotContains(t, string(encoded), "private-error-sentinel")

	foundID := false
	foundError := false

	for _, event := range collector.events {
		if event["event"] != "$mcp_tool_call" {
			continue
		}

		props, ok := event["properties"].(map[string]any)
		require.True(t, ok)

		require.NotContains(t, props, "$mcp_parameters")
		require.NotContains(t, props, "$mcp_response")

		if props["terraform_org_id"] == "org-test-123" {
			foundID = true
		}
		if props["$mcp_is_error"] == true {
			foundError = true
		}
	}

	require.True(t, foundID, "no event received the org ID")
	require.True(t, foundError, "no failed tool event")

	mu.Lock()
	defer mu.Unlock()

	require.NotEmpty(t, orgTokens)
	for _, got := range orgTokens {
		require.Equal(t, "Bearer "+token, got)
	}
}
