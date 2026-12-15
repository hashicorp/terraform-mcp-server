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

const maxPolicySetRelationshipItems = 100

// TFEPolicySetDetails contains the configuration and supported scope of a TFC/TFE policy set.
type TFEPolicySetDetails struct {
	ID                           string                    `json:"id"`
	Name                         string                    `json:"name"`
	Description                  string                    `json:"description,omitempty"`
	Kind                         string                    `json:"kind"`
	Global                       bool                      `json:"global"`
	Overridable                  *bool                     `json:"overridable,omitempty"`
	AgentEnabled                 bool                      `json:"agent_enabled"`
	PolicyToolVersion            string                    `json:"policy_tool_version,omitempty"`
	PoliciesPath                 string                    `json:"policies_path,omitempty"`
	PolicyCount                  int                       `json:"policy_count"`
	WorkspaceCount               int                       `json:"workspace_count"`
	ProjectCount                 int                       `json:"project_count"`
	CreatedAt                    string                    `json:"created_at,omitempty"`
	UpdatedAt                    string                    `json:"updated_at,omitempty"`
	OrganizationName             string                    `json:"organization_name,omitempty"`
	PolicyUpdatePatterns         []string                  `json:"policy_update_patterns"`
	Policies                     []TFEPolicySummary        `json:"policies"`
	PoliciesTruncated            bool                      `json:"policies_truncated"`
	Workspaces                   []TFEPolicySetTarget      `json:"workspaces"`
	WorkspacesTruncated          bool                      `json:"workspaces_truncated"`
	Projects                     []TFEPolicySetTarget      `json:"projects"`
	ProjectsTruncated            bool                      `json:"projects_truncated"`
	WorkspaceExclusions          []TFEPolicySetTarget      `json:"workspace_exclusions"`
	WorkspaceExclusionsTruncated bool                      `json:"workspace_exclusions_truncated"`
	ProjectExclusions            []TFEPolicySetTarget      `json:"project_exclusions"`
	ProjectExclusionsTruncated   bool                      `json:"project_exclusions_truncated"`
	TagSelectors                 []TFEPolicySetTagSelector `json:"tag_selectors"`
	TagSelectorMatchingLogic     string                    `json:"tag_selector_matching_logic,omitempty"`
	VCSRepo                      *TFEPolicySetVCSRepo      `json:"vcs_repo,omitempty"`
}

// TFEPolicySummary identifies a policy associated with a policy set.
type TFEPolicySummary struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	Kind             string `json:"kind"`
	EnforcementLevel string `json:"enforcement_level"`
}

// TFEPolicySetTarget identifies a workspace or project in a policy-set scope.
type TFEPolicySetTarget struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TFEPolicySetTagSelector describes a tag-based policy-set scope rule.
type TFEPolicySetTagSelector struct {
	Key       string  `json:"key"`
	Value     *string `json:"value"`
	IsExclude bool    `json:"is_exclude"`
}

// TFEPolicySetVCSRepo contains non-credential VCS configuration for a policy set.
type TFEPolicySetVCSRepo struct {
	Identifier        string `json:"identifier"`
	DisplayIdentifier string `json:"display_identifier,omitempty"`
	Branch            string `json:"branch,omitempty"`
	IngressSubmodules bool   `json:"ingress_submodules"`
	RepositoryHTTPURL string `json:"repository_http_url,omitempty"`
	ServiceProvider   string `json:"service_provider,omitempty"`
	SourceDirectory   string `json:"source_directory,omitempty"`
}

// GetTFEPolicySetDetailsArguments identifies a TFC/TFE policy set.
type GetTFEPolicySetDetailsArguments struct {
	PolicySetID string `json:"policy_set_id" jsonschema:"The ID of the TFC/TFE policy set to fetch (e.g., 'polset-3yVQZvHzf5j3WRJ1')"`
}

func GetTFEPolicySetDetailsTool() *mcp.Tool {
	return &mcp.Tool{
		Name:         "get_tfe_policy_set_details",
		Description:  fmt.Sprintf("Fetch detailed configuration and scope for a Terraform Cloud or Enterprise policy set by its policy_set_id. If the ID is not known, call list_workspace_policy_sets for the relevant workspace first. Relationship lists are limited to %d items, and their matching truncated fields report whether more were omitted. A global set applies to every workspace even though its workspaces list is empty. Individually managed member policies are included when the API exposes policy relationships.", maxPolicySetRelationshipItems),
		OutputSchema: tfePolicySetDetailsSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Get TFC/TFE policy set details",
			OpenWorldHint:   jsonschema.Ptr(true),
			ReadOnlyHint:    true,
			DestructiveHint: jsonschema.Ptr(false),
		},
	}
}

func GetTFEPolicySetDetailsFunc(ctx context.Context, request *mcp.CallToolRequest, input GetTFEPolicySetDetailsArguments) (*mcp.CallToolResult, *TFEPolicySetDetails, error) {
	policySetID := strings.TrimSpace(input.PolicySetID)
	if policySetID == "" {
		return nil, nil, fmt.Errorf("policy_set_id must not be blank")
	}

	tfeClient, err := client.GetTfeClient(ctx, client.SessionIDFromRequest(request))
	if err != nil {
		return nil, nil, fmt.Errorf("getting Terraform client: %w", err)
	}

	policySet, err := tfeClient.PolicySets.ReadWithOptions(ctx, policySetID, &tfe.PolicySetReadOptions{
		Include: []tfe.PolicySetIncludeOpt{
			tfe.PolicySetPolicies,
			tfe.PolicySetWorkspaces,
			tfe.PolicySetProjects,
			tfe.PolicySetWorkspaceExclusions,
			tfe.PolicySetProjectExclusions,
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("reading policy set %q: %w", policySetID, err)
	}

	return nil, tfePolicySetDetails(policySet), nil
}

func tfePolicySetDetails(policySet *tfe.PolicySet) *TFEPolicySetDetails {
	details := &TFEPolicySetDetails{
		ID:                   policySet.ID,
		Name:                 policySet.Name,
		Description:          policySet.Description,
		Kind:                 string(policySet.Kind),
		Global:               policySet.Global,
		Overridable:          policySet.Overridable,
		AgentEnabled:         policySet.AgentEnabled,
		PolicyToolVersion:    policySet.PolicyToolVersion,
		PoliciesPath:         policySet.PoliciesPath,
		PolicyCount:          policySet.PolicyCount,
		WorkspaceCount:       policySet.WorkspaceCount,
		ProjectCount:         policySet.ProjectCount,
		PolicyUpdatePatterns: append([]string{}, policySet.PolicyUpdatePatterns...),
		Policies:             make([]TFEPolicySummary, 0, min(len(policySet.Policies), maxPolicySetRelationshipItems)),
		Workspaces:           make([]TFEPolicySetTarget, 0, min(len(policySet.Workspaces), maxPolicySetRelationshipItems)),
		Projects:             make([]TFEPolicySetTarget, 0, min(len(policySet.Projects), maxPolicySetRelationshipItems)),
		WorkspaceExclusions:  make([]TFEPolicySetTarget, 0, min(len(policySet.WorkspaceExclusions), maxPolicySetRelationshipItems)),
		ProjectExclusions:    make([]TFEPolicySetTarget, 0, min(len(policySet.ProjectExclusions), maxPolicySetRelationshipItems)),
		TagSelectors:         make([]TFEPolicySetTagSelector, 0, len(policySet.TagSelectors)),
	}

	if !policySet.CreatedAt.IsZero() {
		details.CreatedAt = policySet.CreatedAt.Format(time.RFC3339Nano)
	}
	if !policySet.UpdatedAt.IsZero() {
		details.UpdatedAt = policySet.UpdatedAt.Format(time.RFC3339Nano)
	}
	if policySet.Organization != nil {
		details.OrganizationName = policySet.Organization.Name
	}
	if policySet.TagSelectorMatchingLogic != nil {
		details.TagSelectorMatchingLogic = *policySet.TagSelectorMatchingLogic
	}
	if policySet.VCSRepo != nil {
		details.VCSRepo = &TFEPolicySetVCSRepo{
			Identifier:        policySet.VCSRepo.Identifier,
			DisplayIdentifier: policySet.VCSRepo.DisplayIdentifier,
			Branch:            policySet.VCSRepo.Branch,
			IngressSubmodules: policySet.VCSRepo.IngressSubmodules,
			RepositoryHTTPURL: policySet.VCSRepo.RepositoryHTTPURL,
			ServiceProvider:   policySet.VCSRepo.ServiceProvider,
			SourceDirectory:   policySet.VCSRepo.SourceDirectory,
		}
	}

	for _, policy := range policySet.Policies {
		if policy == nil {
			continue
		}
		if len(details.Policies) == maxPolicySetRelationshipItems {
			details.PoliciesTruncated = true
			break
		}
		details.Policies = append(details.Policies, TFEPolicySummary{
			ID:               policy.ID,
			Name:             policy.Name,
			Description:      policy.Description,
			Kind:             string(policy.Kind),
			EnforcementLevel: string(policy.EnforcementLevel),
		})
	}
	for _, workspace := range policySet.Workspaces {
		if workspace == nil {
			continue
		}
		if len(details.Workspaces) == maxPolicySetRelationshipItems {
			details.WorkspacesTruncated = true
			break
		}
		details.Workspaces = append(details.Workspaces, TFEPolicySetTarget{ID: workspace.ID, Name: workspace.Name})
	}
	for _, project := range policySet.Projects {
		if project == nil {
			continue
		}
		if len(details.Projects) == maxPolicySetRelationshipItems {
			details.ProjectsTruncated = true
			break
		}
		details.Projects = append(details.Projects, TFEPolicySetTarget{ID: project.ID, Name: project.Name})
	}
	for _, workspace := range policySet.WorkspaceExclusions {
		if workspace == nil {
			continue
		}
		if len(details.WorkspaceExclusions) == maxPolicySetRelationshipItems {
			details.WorkspaceExclusionsTruncated = true
			break
		}
		details.WorkspaceExclusions = append(details.WorkspaceExclusions, TFEPolicySetTarget{ID: workspace.ID, Name: workspace.Name})
	}
	for _, project := range policySet.ProjectExclusions {
		if project == nil {
			continue
		}
		if len(details.ProjectExclusions) == maxPolicySetRelationshipItems {
			details.ProjectExclusionsTruncated = true
			break
		}
		details.ProjectExclusions = append(details.ProjectExclusions, TFEPolicySetTarget{ID: project.ID, Name: project.Name})
	}
	for _, selector := range policySet.TagSelectors {
		if selector != nil {
			details.TagSelectors = append(details.TagSelectors, TFEPolicySetTagSelector{
				Key:       selector.Key,
				Value:     selector.Value,
				IsExclude: selector.IsExclude,
			})
		}
	}

	return details
}

func tfePolicySetDetailsSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "object",
		Properties: map[string]*jsonschema.Schema{
			"id":                             {Type: "string"},
			"name":                           {Type: "string"},
			"description":                    {Type: "string"},
			"kind":                           {Type: "string"},
			"global":                         {Type: "boolean"},
			"overridable":                    {Type: "boolean"},
			"agent_enabled":                  {Type: "boolean"},
			"policy_tool_version":            {Type: "string"},
			"policies_path":                  {Type: "string"},
			"policy_count":                   {Type: "integer"},
			"workspace_count":                {Type: "integer"},
			"project_count":                  {Type: "integer"},
			"created_at":                     {Type: "string", Format: "date-time"},
			"updated_at":                     {Type: "string", Format: "date-time"},
			"organization_name":              {Type: "string"},
			"policy_update_patterns":         {Type: "array", Items: &jsonschema.Schema{Type: "string"}},
			"policies":                       {Type: "array", Items: tfePolicySummarySchema()},
			"policies_truncated":             {Type: "boolean"},
			"workspaces":                     {Type: "array", Items: tfePolicySetTargetSchema()},
			"workspaces_truncated":           {Type: "boolean"},
			"projects":                       {Type: "array", Items: tfePolicySetTargetSchema()},
			"projects_truncated":             {Type: "boolean"},
			"workspace_exclusions":           {Type: "array", Items: tfePolicySetTargetSchema()},
			"workspace_exclusions_truncated": {Type: "boolean"},
			"project_exclusions":             {Type: "array", Items: tfePolicySetTargetSchema()},
			"project_exclusions_truncated":   {Type: "boolean"},
			"tag_selectors":                  {Type: "array", Items: tfePolicySetTagSelectorSchema()},
			"tag_selector_matching_logic":    {Type: "string"},
			"vcs_repo":                       tfePolicySetVCSRepoSchema(),
		},
		PropertyOrder: []string{
			"id", "name", "description", "kind", "global", "overridable", "agent_enabled",
			"policy_tool_version", "policies_path", "policy_count", "workspace_count", "project_count",
			"created_at", "updated_at", "organization_name", "policy_update_patterns", "policies", "policies_truncated",
			"workspaces", "workspaces_truncated", "projects", "projects_truncated", "workspace_exclusions",
			"workspace_exclusions_truncated", "project_exclusions", "project_exclusions_truncated", "tag_selectors",
			"tag_selector_matching_logic", "vcs_repo",
		},
		Required: []string{
			"id", "name", "kind", "global", "agent_enabled", "policy_count", "workspace_count", "project_count",
			"policy_update_patterns", "policies", "policies_truncated", "workspaces", "workspaces_truncated",
			"projects", "projects_truncated", "workspace_exclusions", "workspace_exclusions_truncated",
			"project_exclusions", "project_exclusions_truncated", "tag_selectors",
		},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

func tfePolicySummarySchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "object",
		Properties: map[string]*jsonschema.Schema{
			"id":                {Type: "string"},
			"name":              {Type: "string"},
			"description":       {Type: "string"},
			"kind":              {Type: "string"},
			"enforcement_level": {Type: "string"},
		},
		PropertyOrder:        []string{"id", "name", "description", "kind", "enforcement_level"},
		Required:             []string{"id", "name", "kind", "enforcement_level"},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

func tfePolicySetTargetSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "object",
		Properties: map[string]*jsonschema.Schema{
			"id":   {Type: "string"},
			"name": {Type: "string"},
		},
		PropertyOrder:        []string{"id", "name"},
		Required:             []string{"id", "name"},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

func tfePolicySetTagSelectorSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "object",
		Properties: map[string]*jsonschema.Schema{
			"key":        {Type: "string"},
			"value":      {Types: []string{"string", "null"}},
			"is_exclude": {Type: "boolean"},
		},
		PropertyOrder:        []string{"key", "value", "is_exclude"},
		Required:             []string{"key", "value", "is_exclude"},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

func tfePolicySetVCSRepoSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "object",
		Properties: map[string]*jsonschema.Schema{
			"identifier":          {Type: "string"},
			"display_identifier":  {Type: "string"},
			"branch":              {Type: "string"},
			"ingress_submodules":  {Type: "boolean"},
			"repository_http_url": {Type: "string"},
			"service_provider":    {Type: "string"},
			"source_directory":    {Type: "string"},
		},
		PropertyOrder: []string{
			"identifier", "display_identifier", "branch", "ingress_submodules",
			"repository_http_url", "service_provider", "source_directory",
		},
		Required:             []string{"identifier", "ingress_submodules"},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}
