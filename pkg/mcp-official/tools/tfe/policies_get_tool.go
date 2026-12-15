// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/hashicorp/go-tfe"
	"github.com/hashicorp/terraform-mcp-server/pkg/mcp-official/client"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TFEPolicyDetails contains metadata for an individually managed TFC/TFE policy.
type TFEPolicyDetails struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	Kind             string `json:"kind"`
	EnforcementLevel string `json:"enforcement_level"`
	PolicySetCount   int    `json:"policy_set_count"`
	Query            string `json:"query,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
	OrganizationName string `json:"organization_name,omitempty"`
}

// GetTFEPolicyDetailsArguments identifies an individually managed TFC/TFE policy.
type GetTFEPolicyDetailsArguments struct {
	PolicyID string `json:"policy_id" jsonschema:"The ID of the TFC/TFE policy to fetch (e.g., 'pol-u3S5p2Uwk21keu1s')"`
}

func GetTFEPolicyDetailsTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "get_tfe_policy_details",
		Description: "Fetch detailed metadata for an individually managed Terraform Cloud or Enterprise policy whose ID starts with 'pol-'. For a public Registry policy ID that starts with 'policies/', use get_policy_details. If the TFC/TFE policy ID is not known, call get_tfe_policy_set_details to find policies associated with a policy set.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Get TFC/TFE policy details",
			OpenWorldHint:   jsonschema.Ptr(true),
			ReadOnlyHint:    true,
			DestructiveHint: jsonschema.Ptr(false),
		},
	}
}

func GetTFEPolicyDetailsFunc(ctx context.Context, request *mcp.CallToolRequest, input GetTFEPolicyDetailsArguments) (*mcp.CallToolResult, *TFEPolicyDetails, error) {
	policyID := strings.TrimSpace(input.PolicyID)
	if policyID == "" {
		return nil, nil, fmt.Errorf("policy_id must not be blank")
	}

	tfeClient, err := client.GetTfeClient(ctx, client.SessionIDFromRequest(request))
	if err != nil {
		return nil, nil, fmt.Errorf("getting Terraform client: %w", err)
	}

	policy, err := tfeClient.Policies.Read(ctx, policyID)
	if err != nil {
		return nil, nil, fmt.Errorf("reading policy %q: %w", policyID, err)
	}

	return nil, tfePolicyDetails(policy), nil
}

func tfePolicyDetails(policy *tfe.Policy) *TFEPolicyDetails {
	details := &TFEPolicyDetails{
		ID:               policy.ID,
		Name:             policy.Name,
		Description:      policy.Description,
		Kind:             string(policy.Kind),
		EnforcementLevel: string(policy.EnforcementLevel),
		PolicySetCount:   policy.PolicySetCount,
	}

	if policy.Query != nil {
		details.Query = *policy.Query
	}
	if !policy.UpdatedAt.IsZero() {
		details.UpdatedAt = policy.UpdatedAt.Format(time.RFC3339Nano)
	}
	if policy.Organization != nil {
		details.OrganizationName = policy.Organization.Name
	}

	return details
}
