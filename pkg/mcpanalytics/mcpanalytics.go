// Copyright IBM Corp. 2025
// SPDX-License-Identifier: MPL-2.0

// Package mcpanalytics sends MCP analytics for this server to a PostHog
// project chosen by whoever runs it. Nothing is sent unless
// MCP_POSTHOG_PROJECT_TOKEN is set.
package mcpanalytics

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"

	officialclient "github.com/hashicorp/terraform-mcp-server/pkg/mcp-official/client"
	"github.com/hashicorp/terraform-mcp-server/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/posthog/posthog-go"
	"github.com/posthog/posthog-go/posthogmcp"
	"github.com/posthog/posthog-go/posthogmcpsdk"
	log "github.com/sirupsen/logrus"
)

const shutdownTimeout = 2 * time.Second

const (
	// orgLookupTimeout only limits the org read itself. Setting up the HCP
	// Terraform client is not covered, so if HCP Terraform is down a lookup can
	// take about 43 seconds. The lookup keeps its slot until it finishes, so only
	// a few lookups can run at the same time
	orgLookupTimeout    = 2 * time.Second
	orgLookupRetryAfter = 10 * time.Minute
	maxOrgs             = 10000
	maxOrgLookups       = 16
)

// Analytics sends tool calls to PostHog. A nil *Analytics sends nothing, so
// callers need no check of their own.
type Analytics struct {
	client         posthog.Client
	logger         *log.Logger
	environment    string
	lookupOrgID    func(ctx context.Context, sessionID, orgName string) (string, error)
	now            func() time.Time
	orgsMu         sync.Mutex
	orgs           map[string]orgLookup
	orgLookupSlots chan struct{}
}

// orgLookup is an organization's ID once read, or when to read it again after
// a failed read. Its zero value is a read still in progress.
type orgLookup struct {
	id      string
	retryAt time.Time
}

// Start returns the analytics configured by MCP_POSTHOG_PROJECT_TOKEN,
// MCP_POSTHOG_HOST and MCP_POSTHOG_ENVIRONMENT, or nil when no token is set.
// Close must run before exit to send queued events.
func Start(logger *log.Logger) *Analytics {
	projectToken := os.Getenv("MCP_POSTHOG_PROJECT_TOKEN")
	if projectToken == "" {
		return nil
	}
	client, err := posthog.NewWithConfig(projectToken, posthog.Config{
		Endpoint:        os.Getenv("MCP_POSTHOG_HOST"),
		ShutdownTimeout: shutdownTimeout,
	})
	if err != nil {
		logger.Errorf("MCP analytics are off: %v", err)
		return nil
	}
	logger.Infof("Sending MCP analytics to PostHog")
	return &Analytics{
		client:         client,
		logger:         logger,
		environment:    strings.TrimSpace(os.Getenv("MCP_POSTHOG_ENVIRONMENT")),
		lookupOrgID:    readOrgID,
		now:            time.Now,
		orgs:           map[string]orgLookup{},
		orgLookupSlots: make(chan struct{}, maxOrgLookups),
	}
}

func (a *Analytics) Close() {
	if a == nil {
		return
	}
	if err := a.client.Close(); err != nil {
		a.logger.Errorf("Failed to send queued MCP analytics: %v", err)
	}
}

// Instrument sends srv's tool calls to PostHog. Tool arguments and results
// are never sent, since they can hold customer data.
func (a *Analytics) Instrument(srv *mcp.Server) {
	if a == nil {
		return
	}
	posthogmcpsdk.Instrument(srv, posthogmcp.New(a.client, posthogmcp.WithCaptureErrorMessages(false)),
		posthogmcpsdk.WithServerInfo("terraform-mcp-server", version.Version),
		posthogmcpsdk.WithCaptureParameters(false),
		posthogmcpsdk.WithCaptureResponses(false),
		// It would add a conversation_id argument to every tool, and a text
		// block to tool results in stateless mode.
		posthogmcpsdk.WithConversationID(false),
		posthogmcpsdk.WithProperties(a.callProperties),
		posthogmcpsdk.WithErrorHandler(func(_ context.Context, err error) {
			a.logger.Warnf("MCP analytics: %v", err)
		}),
	)
}

func (a *Analytics) callProperties(ctx context.Context, req *mcp.CallToolRequest, _ *mcp.CallToolResult, _ error) (posthog.Properties, error) {
	properties := a.orgProperties(ctx, req)
	if a.environment != "" {
		properties["environment"] = a.environment
	}
	return properties, nil
}

func (a *Analytics) orgProperties(ctx context.Context, req *mcp.CallToolRequest) posthog.Properties {
	var arguments struct {
		OrgName string `json:"terraform_org_name"`
	}
	if req == nil || req.Params == nil || json.Unmarshal(req.Params.Arguments, &arguments) != nil {
		return posthog.Properties{}
	}
	orgName := strings.TrimSpace(arguments.OrgName)
	if orgName == "" {
		return posthog.Properties{}
	}
	properties := posthog.Properties{"terraform_org_name": strings.ToLower(orgName)}
	if orgID := a.orgID(ctx, officialclient.SessionIDFromRequest(req), orgName); orgID != "" {
		properties["terraform_org_id"] = orgID

	}
	return properties
}

// orgID returns the organization's ID if it has been read. Otherwise it starts
// reading it in the background, so the tool result is never held up, and calls
// until the read finishes go without it.
func (a *Analytics) orgID(ctx context.Context, sessionID, orgName string) string {
	key := strings.ToLower(orgName)
	a.orgsMu.Lock()
	defer a.orgsMu.Unlock()
	lookup, seen := a.orgs[key]
	retry := !lookup.retryAt.IsZero() && !a.now().Before(lookup.retryAt)
	if seen && !retry || !seen && len(a.orgs) >= maxOrgs {
		return lookup.id
	}
	select {
	case a.orgLookupSlots <- struct{}{}:
		// A slot is available.
	default:
		// Do not block the tool response. A later call can retry.
		return ""
	}

	a.orgs[key] = orgLookup{}
	go func() {
		defer func() { <-a.orgLookupSlots }()
		a.readOrgIDInBackground(context.WithoutCancel(ctx), sessionID, orgName)
	}()
	return ""

}

func (a *Analytics) readOrgIDInBackground(ctx context.Context, sessionID, orgName string) {
	ctx, cancel := context.WithTimeout(ctx, orgLookupTimeout)
	defer cancel()
	lookup := orgLookup{}
	orgID, err := a.lookupOrgID(ctx, sessionID, orgName)
	if err != nil {
		a.logger.Warnf("MCP analytics: reading organization %q: %v", orgName, err)
		lookup.retryAt = a.now().Add(orgLookupRetryAfter)
	} else {
		lookup.id = orgID
	}
	a.orgsMu.Lock()
	defer a.orgsMu.Unlock()
	a.orgs[strings.ToLower(orgName)] = lookup
}

func readOrgID(ctx context.Context, sessionID, orgName string) (string, error) {
	tfeClient, err := officialclient.GetTfeClient(ctx, sessionID)
	if err != nil {
		return "", err
	}
	org, err := tfeClient.Organizations.Read(ctx, orgName)
	if err != nil {
		return "", err
	}
	return org.ExternalID, nil
}
