// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

// Package mcpanalytics sends MCP analytics for this server to a PostHog
// project chosen by whoever runs it. Nothing is sent unless
// MCP_POSTHOG_PROJECT_TOKEN is set.
package mcpanalytics

import (
	"context"
	"encoding/json"
	"errors"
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
	// orgLookupTimeout only limits the org read itself, not the setup of the
	// HCP Terraform client. If HCP Terraform refuses connections or returns
	// errors, a lookup fails in about 3 seconds. If it accepts the connection
	// and never answers, a lookup can take about 43 seconds (4 tries of 10
	// seconds each). A lookup keeps its slot until it finishes, so at most
	// maxOrgLookups run at the same time
	orgLookupTimeout    = 2 * time.Second
	orgLookupRetryAfter = 10 * time.Minute
	// maxOrgs limits the organizations whose ID was read. Failed reads don't
	// count toward it, so typo'd names can't fill it up.
	maxOrgs = 10000
	// maxFailedOrgs limits how many failed reads are remembered. When it is
	// full, new failures are not remembered, so those names are looked up again
	// on the next call.
	maxFailedOrgs = 1000
	maxOrgLookups = 16
)

// Analytics sends tool calls to PostHog. A nil *Analytics sends nothing, so
// callers need no check of their own.
type Analytics struct {
	client      posthog.Client
	logger      *log.Logger
	environment string
	lookupOrgID func(ctx context.Context, sessionID, orgName string) (string, error)
	now         func() time.Time
	orgsMu      sync.Mutex
	// orgs holds each organization's ID once read. An empty ID means a read is
	// still in progress.
	orgs map[string]string
	// failed holds when to read an organization again after a failed read.
	failed         map[string]time.Time
	orgLookupSlots chan struct{}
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
		orgs:           map[string]string{},
		failed:         map[string]time.Time{},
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

	// Already read, or a read is in progress
	if id, ok := a.orgs[key]; ok {
		return id
	}
	// Failed recently: wait out the retry delay
	if retryAt, ok := a.failed[key]; ok {
		if a.now().Before(retryAt) {
			return ""
		}
		delete(a.failed, key)
	}
	if len(a.orgs) >= maxOrgs {
		return ""
	}
	select {
	case a.orgLookupSlots <- struct{}{}:
		// A slot is available.
	default:
		// Do not block the tool response. A later call can retry.
		return ""
	}

	a.orgs[key] = ""
	go func() {
		defer func() { <-a.orgLookupSlots }()
		a.readOrgIDInBackground(context.WithoutCancel(ctx), sessionID, orgName)
	}()
	return ""
}

func (a *Analytics) readOrgIDInBackground(ctx context.Context, sessionID, orgName string) {
	ctx, cancel := context.WithTimeout(ctx, orgLookupTimeout)
	defer cancel()
	orgID, err := a.lookupOrgID(ctx, sessionID, orgName)
	if err == nil && orgID == "" {
		err = errors.New("the organization has no ID")
	}
	key := strings.ToLower(orgName)

	a.orgsMu.Lock()
	defer a.orgsMu.Unlock()
	if err != nil {
		a.logger.Warnf("MCP analytics: reading organization %q: %v", orgName, err)
		// Drop the in-progress marker so a failed name doesn't count toward maxOrgs
		delete(a.orgs, key)
		a.rememberFailure(key)
		return
	}
	a.orgs[key] = orgID
}

// rememberFailure records a failed read so it isn't retried before the retry
// delay. a.orgsMu must be held.
func (a *Analytics) rememberFailure(key string) {
	now := a.now()
	if len(a.failed) >= maxFailedOrgs {
		for name, retryAt := range a.failed {
			if !now.Before(retryAt) {
				delete(a.failed, name)
			}
		}
		if len(a.failed) >= maxFailedOrgs {
			return
		}
	}
	a.failed[key] = now.Add(orgLookupRetryAfter)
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
