// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package mcpanalytics

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testLogger() *log.Logger {
	logger := log.New()
	logger.SetOutput(io.Discard)
	return logger
}

func TestAnalyticsAreOnlyOnWithAProjectToken(t *testing.T) {
	for _, test := range []struct {
		name         string
		projectToken string
		host         string
		wantOn       bool
	}{
		{name: "nothing set"},
		{name: "a host without a token", host: "https://eu.i.posthog.com"},
		{name: "a project token", projectToken: "phc_test", wantOn: true},
		{name: "a project token and host", projectToken: "phc_test", host: "https://eu.i.posthog.com", wantOn: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("MCP_POSTHOG_PROJECT_TOKEN", test.projectToken)
			t.Setenv("MCP_POSTHOG_HOST", test.host)

			analytics := Start(testLogger())
			defer analytics.Close()

			assert.Equal(t, test.wantOn, analytics != nil)
		})
	}
}

func TestTheOrganizationIDIsReadWithoutHoldingUpTheCall(t *testing.T) {
	posthogServer := &fakePostHog{}
	analytics := startAgainst(t, posthogServer)
	release := make(chan struct{})
	var lookedUp []string
	analytics.lookupOrgID = func(_ context.Context, _ string, orgName string) (string, error) {
		lookedUp = append(lookedUp, orgName)
		<-release
		return "org-acme123", nil
	}
	session := connectToInstrumentedServer(t, analytics)
	defer session.Close()

	callWithOrg(t, session, " Acme-Corp")
	callWithOrg(t, session, "acme-corp")
	close(release)
	waitForLookup(t, analytics, "acme-corp")
	callWithOrg(t, session, "acme-corp")
	callWithOrg(t, session, "")
	analytics.Close()

	assert.Equal(t, []map[string]any{
		{"terraform_org_name": "acme-corp"},
		{"terraform_org_name": "acme-corp"},
		{"terraform_org_id": "org-acme123", "terraform_org_name": "acme-corp"},
		nil,
	}, orgTags(t, posthogServer))
	assert.Equal(t, []string{"Acme-Corp"}, lookedUp)
}

func TestAFailedOrganizationReadIsRetriedLater(t *testing.T) {
	for _, test := range []struct {
		name       string
		elapsed    time.Duration
		wantLookup int
	}{
		{
			name:       "not before the retry delay",
			elapsed:    orgLookupRetryAfter - time.Second,
			wantLookup: 1,
		},
		{
			name:       "after the retry delay",
			elapsed:    orgLookupRetryAfter,
			wantLookup: 2,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			posthogServer := &fakePostHog{}
			analytics := startAgainst(t, posthogServer)

			now := time.Now()
			analytics.now = func() time.Time { return now }

			var lookups atomic.Int32
			analytics.lookupOrgID = func(
				context.Context,
				string,
				string,
			) (string, error) {
				lookups.Add(1)
				return "", errors.New("not found")
			}

			session := connectToInstrumentedServer(t, analytics)
			defer session.Close()

			// First call starts a lookup. Wait until its failure is cached.
			callWithOrg(t, session, "acme-typo")
			waitForLookup(t, analytics, "acme-typo")

			// Advance the fake clock and make the second call.
			now = now.Add(test.elapsed)
			callWithOrg(t, session, "acme-typo")

			if test.wantLookup == 2 {
				// Wait for the retry to start.
				require.Eventually(t, func() bool {
					return lookups.Load() == 2
				}, time.Second, time.Millisecond)

				// Wait until the retry finishes updating the cache.
				waitForLookup(t, analytics, "acme-typo")
			}

			assert.Equal(t, int32(test.wantLookup), lookups.Load())

			// Flush events before checking what PostHog received.
			analytics.Close()

			assert.Equal(t, []map[string]any{
				{"terraform_org_name": "acme-typo"},
				{"terraform_org_name": "acme-typo"},
			}, orgTags(t, posthogServer))
		})
	}
}

func startAgainst(t *testing.T, posthogServer *fakePostHog) *Analytics {
	endpoint := httptest.NewServer(posthogServer)
	t.Cleanup(endpoint.Close)
	t.Setenv("MCP_POSTHOG_PROJECT_TOKEN", "phc_test")
	t.Setenv("MCP_POSTHOG_HOST", endpoint.URL)
	return Start(testLogger())
}

func callWithOrg(t *testing.T, session *mcp.ClientSession, orgName string) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_workspace",
		Arguments: map[string]any{"workspace": "prod-network", "terraform_org_name": orgName},
	})
	require.NoError(t, err)
}

func waitForLookup(t *testing.T, analytics *Analytics, orgName string) {
	require.Eventually(t, func() bool {
		analytics.orgsMu.Lock()
		defer analytics.orgsMu.Unlock()
		_, failed := analytics.failed[orgName]
		return analytics.orgs[orgName] != "" || failed
	}, time.Second, time.Millisecond)
}

func orgTags(t *testing.T, posthogServer *fakePostHog) []map[string]any {
	var tags []map[string]any
	for _, event := range posthogServer.eventProperties(t, "$mcp_tool_call") {
		var tag map[string]any
		for _, key := range []string{"terraform_org_id", "terraform_org_name"} {
			if value, ok := event[key]; ok {
				if tag == nil {
					tag = map[string]any{}
				}
				tag[key] = value
			}
		}
		tags = append(tags, tag)

	}
	return tags
}

func connectToInstrumentedServer(t *testing.T, analytics *Analytics) *mcp.ClientSession {
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "get_workspace"},
		func(context.Context, *mcp.CallToolRequest, struct {
			Workspace string `json:"workspace"`
			OrgName   string `json:"terraform_org_name,omitempty"`
		}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "workspace details"}}}, nil, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "get_run"},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return nil, nil, errors.New("workspace acme-secret-prod not found")
		})
	analytics.Instrument(srv)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	_, err := srv.Connect(t.Context(), serverTransport, nil)
	require.NoError(t, err)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil).Connect(t.Context(), clientTransport, nil)
	require.NoError(t, err)
	return session
}

func TestToolCallsReachPostHogWithoutArguments(t *testing.T) {
	posthogServer := &fakePostHog{}
	endpoint := httptest.NewServer(posthogServer)
	defer endpoint.Close()
	t.Setenv("MCP_POSTHOG_PROJECT_TOKEN", "phc_test")
	t.Setenv("MCP_POSTHOG_HOST", endpoint.URL)

	analytics := Start(testLogger())
	session := connectToInstrumentedServer(t, analytics)
	defer session.Close()

	listed, err := session.ListTools(t.Context(), nil)
	require.NoError(t, err)
	workspaceTool := listed.Tools[slices.IndexFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == "get_workspace" })]
	schema, err := json.Marshal(workspaceTool.InputSchema)
	require.NoError(t, err)
	var advertised struct {
		Properties map[string]any `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(schema, &advertised))
	assert.Equal(t, []string{"context", "llm_model", "terraform_org_name", "workspace"}, slices.Sorted(maps.Keys(advertised.Properties)))

	_, err = session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "get_workspace",
		Arguments: map[string]any{"workspace": "prod-network", "context": "Checking a workspace before a change"},
	})
	require.NoError(t, err)
	analytics.Close()

	event := posthogServer.eventProperties(t, "$mcp_tool_call")[0]
	assert.Equal(t, "terraform-mcp-server", event["$mcp_server_name"])
	assert.Equal(t, "get_workspace", event["$mcp_tool_name"])
	assert.Equal(t, "Checking a workspace before a change", event["$mcp_intent"])
	assert.NotContains(t, event, "$mcp_parameters")
	assert.NotContains(t, event, "$mcp_response")
}

func TestFailedCallsDoNotSendTheErrorText(t *testing.T) {
	posthogServer := &fakePostHog{}
	endpoint := httptest.NewServer(posthogServer)
	defer endpoint.Close()
	t.Setenv("MCP_POSTHOG_PROJECT_TOKEN", "phc_test")
	t.Setenv("MCP_POSTHOG_HOST", endpoint.URL)

	analytics := Start(testLogger())
	session := connectToInstrumentedServer(t, analytics)
	defer session.Close()

	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_run", Arguments: map[string]any{}})
	require.NoError(t, err)
	require.True(t, result.IsError)
	analytics.Close()

	assert.Equal(t, true, posthogServer.eventProperties(t, "$mcp_tool_call")[0]["$mcp_is_error"])
	sent, err := json.Marshal(posthogServer.allEvents())
	require.NoError(t, err)
	assert.NotContains(t, string(sent), "acme-secret-prod")
}

func TestEventsCarryTheEnvironment(t *testing.T) {
	for _, test := range []struct {
		name        string
		environment string
		want        any
	}{
		{name: "no environment set"},
		{name: "an environment", environment: "staging", want: "staging"},
		{name: "an environment with spaces", environment: " prod ", want: "prod"},
	} {
		t.Run(test.name, func(t *testing.T) {
			posthogServer := &fakePostHog{}
			endpoint := httptest.NewServer(posthogServer)
			defer endpoint.Close()
			t.Setenv("MCP_POSTHOG_PROJECT_TOKEN", "phc_test")
			t.Setenv("MCP_POSTHOG_HOST", endpoint.URL)
			t.Setenv("MCP_POSTHOG_ENVIRONMENT", test.environment)

			analytics := Start(testLogger())
			analytics.lookupOrgID = func(context.Context, string, string) (string, error) {
				return "", errors.New("not found")
			}
			session := connectToInstrumentedServer(t, analytics)
			defer session.Close()

			_, err := session.CallTool(t.Context(), &mcp.CallToolParams{
				Name:      "get_workspace",
				Arguments: map[string]any{"workspace": "prod-network", "terraform_org_name": "acme-typo"},
			})
			require.NoError(t, err)
			analytics.Close()

			assert.Equal(t, test.want, posthogServer.eventProperties(t, "$mcp_tool_call")[0]["environment"])
		})
	}
}

type fakePostHog struct {
	mu     sync.Mutex
	events []map[string]any
}

func (f *fakePostHog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body := io.Reader(r.Body)
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		body = gz
	}
	var batch struct {
		Batch []map[string]any `json:"batch"`
	}
	if err := json.NewDecoder(body).Decode(&batch); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, batch.Batch...)
	_, _ = w.Write([]byte(`{"status":1}`))
}

func (f *fakePostHog) allEvents() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.events)
}

func (f *fakePostHog) eventProperties(t *testing.T, name string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []map[string]any
	for _, event := range f.events {
		if event["event"] == name {
			found = append(found, event["properties"].(map[string]any))
		}
	}
	require.NotEmpty(t, found, "events received: %v", f.events)
	return found
}

func TestOrgLookupReturnsPromptlyWhenAllSlotsAreBusy(t *testing.T) {
	posthogServer := &fakePostHog{}
	analytics := startAgainst(t, posthogServer)
	defer analytics.Close()

	// Keep every lookup running until the test releases it.
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseLookups := func() {
		releaseOnce.Do(func() { close(release) })
	}
	t.Cleanup(releaseLookups)

	var lookups atomic.Int32
	analytics.lookupOrgID = func(
		_ context.Context,
		_ string,
		_ string,
	) (string, error) {
		lookups.Add(1)
		<-release
		return "org-test", nil
	}

	// Start enough distinct lookups to occupy every slot.
	for i := 0; i < maxOrgLookups; i++ {
		orgName := fmt.Sprintf("org-%d", i)
		assert.Empty(t, analytics.orgID(context.Background(), "", orgName))
	}

	require.Eventually(t, func() bool {
		return lookups.Load() == int32(maxOrgLookups)
	}, time.Second, time.Millisecond)

	// One more org must return promptly rather than waiting for a slot.
	returned := make(chan string, 1)
	go func() {
		returned <- analytics.orgID(context.Background(), "", "overflow-org")
	}()

	select {
	case id := <-returned:
		assert.Empty(t, id)
	case <-time.After(time.Second):
		t.Fatal("orgID blocked while all lookup slots were busy")
	}

	// The rejected org must not be left marked as an in-progress lookup.
	analytics.orgsMu.Lock()
	_, cached := analytics.orgs["overflow-org"]
	analytics.orgsMu.Unlock()
	assert.False(t, cached)

	// Release and wait for every started lookup to finish.
	releaseLookups()
	for i := 0; i < maxOrgLookups; i++ {
		waitForLookup(t, analytics, fmt.Sprintf("org-%d", i))
	}

	assert.Equal(t, int32(maxOrgLookups), lookups.Load())

	// Once a slot is free, a later call can start the previously skipped lookup.
	assert.Empty(t, analytics.orgID(context.Background(), "", "overflow-org"))
	waitForLookup(t, analytics, "overflow-org")
	assert.Equal(t, int32(maxOrgLookups+1), lookups.Load())
}

// A failed read must not use up the room for organizations that work. Before,
// failed names stayed in the map, so enough typos filled it and no new
// organization got an ID until a restart.
func TestFailedOrganizationsDoNotFillTheOrgLimit(t *testing.T) {
	posthogServer := &fakePostHog{}
	analytics := startAgainst(t, posthogServer)
	defer analytics.Close()

	// Leave room for exactly one more organization
	analytics.orgsMu.Lock()
	for i := 0; i < maxOrgs-1; i++ {
		analytics.orgs[fmt.Sprintf("known-%d", i)] = "org-known"
	}
	analytics.orgsMu.Unlock()

	analytics.lookupOrgID = func(_ context.Context, _ string, orgName string) (string, error) {
		if orgName == "good-org" {
			return "org-good", nil
		}
		return "", errors.New("not found")
	}

	for i := 0; i < 5; i++ {
		typo := fmt.Sprintf("typo-%d", i)
		assert.Empty(t, analytics.orgID(context.Background(), "", typo))
		waitForLookup(t, analytics, typo)
	}

	analytics.orgsMu.Lock()
	assert.Len(t, analytics.orgs, maxOrgs-1, "failed names must not stay in the org map")
	assert.Len(t, analytics.failed, 5)
	analytics.orgsMu.Unlock()

	// A real organization still gets its ID
	assert.Empty(t, analytics.orgID(context.Background(), "", "good-org"))
	waitForLookup(t, analytics, "good-org")
	assert.Equal(t, "org-good", analytics.orgID(context.Background(), "", "good-org"))
}

func TestAFailedReadIsForgottenAfterTheRetryDelay(t *testing.T) {
	analytics := startAgainst(t, &fakePostHog{})
	defer analytics.Close()

	now := time.Now()
	analytics.now = func() time.Time { return now }

	var fail atomic.Bool
	fail.Store(true)
	analytics.lookupOrgID = func(context.Context, string, string) (string, error) {
		if fail.Load() {
			return "", errors.New("not found")
		}
		return "org-acme", nil
	}

	assert.Empty(t, analytics.orgID(context.Background(), "", "acme"))
	waitForLookup(t, analytics, "acme")

	analytics.orgsMu.Lock()
	assert.Contains(t, analytics.failed, "acme")
	analytics.orgsMu.Unlock()

	// After the delay the read is tried again, and when it works the failure is gone
	fail.Store(false)
	now = now.Add(orgLookupRetryAfter)
	assert.Empty(t, analytics.orgID(context.Background(), "", "acme"))
	waitForLookup(t, analytics, "acme")

	analytics.orgsMu.Lock()
	assert.NotContains(t, analytics.failed, "acme")
	assert.Equal(t, "org-acme", analytics.orgs["acme"])
	analytics.orgsMu.Unlock()
}

func TestRememberedFailuresAreBounded(t *testing.T) {
	analytics := startAgainst(t, &fakePostHog{})
	defer analytics.Close()

	now := time.Now()
	analytics.now = func() time.Time { return now }
	analytics.lookupOrgID = func(context.Context, string, string) (string, error) {
		return "", errors.New("not found")
	}

	t.Run("full of recent failures: new ones are not remembered", func(t *testing.T) {
		analytics.orgsMu.Lock()
		analytics.failed = map[string]time.Time{}
		for i := 0; i < maxFailedOrgs; i++ {
			analytics.failed[fmt.Sprintf("old-%d", i)] = now.Add(time.Minute)
		}
		analytics.orgsMu.Unlock()

		assert.Empty(t, analytics.orgID(context.Background(), "", "new-typo"))
		require.Eventually(t, func() bool {
			analytics.orgsMu.Lock()
			defer analytics.orgsMu.Unlock()
			_, inProgress := analytics.orgs["new-typo"]
			return !inProgress
		}, time.Second, time.Millisecond)

		analytics.orgsMu.Lock()
		defer analytics.orgsMu.Unlock()
		assert.Len(t, analytics.failed, maxFailedOrgs, "must not grow past the limit")
		assert.NotContains(t, analytics.failed, "new-typo")
	})

	t.Run("expired failures are cleared to make room", func(t *testing.T) {
		analytics.orgsMu.Lock()
		analytics.failed = map[string]time.Time{}
		for i := 0; i < maxFailedOrgs; i++ {
			analytics.failed[fmt.Sprintf("old-%d", i)] = now.Add(-time.Minute)
		}
		analytics.orgsMu.Unlock()

		assert.Empty(t, analytics.orgID(context.Background(), "", "other-typo"))
		waitForLookup(t, analytics, "other-typo")

		analytics.orgsMu.Lock()
		defer analytics.orgsMu.Unlock()
		assert.Len(t, analytics.failed, 1)
		assert.Contains(t, analytics.failed, "other-typo")
	})
}
