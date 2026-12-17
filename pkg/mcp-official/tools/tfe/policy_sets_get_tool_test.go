// Copyright IBM Corp. 2025, 2026
// SPDX-License-Identifier: MPL-2.0

package tools

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/hashicorp/go-tfe"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetTFEPolicySetDetailsTool(t *testing.T) {
	tool := GetTFEPolicySetDetailsTool()

	assert.Equal(t, "get_tfe_policy_set_details", tool.Name)
	assert.Contains(t, tool.Description, "configuration and scope")
	assert.Contains(t, tool.Description, "list_workspace_policy_sets")
	assert.Contains(t, tool.Description, "100")
	assert.Contains(t, tool.Description, "global")
	assert.Nil(t, tool.InputSchema, "get_tfe_policy_set_details relies on the SDK deriving its input schema")

	require.NotNil(t, tool.Annotations)
	assert.Equal(t, "Get TFC/TFE policy set details", tool.Annotations.Title)
	require.NotNil(t, tool.Annotations.OpenWorldHint)
	assert.True(t, *tool.Annotations.OpenWorldHint)
	assert.True(t, tool.Annotations.ReadOnlyHint)
	require.NotNil(t, tool.Annotations.DestructiveHint)
	assert.False(t, *tool.Annotations.DestructiveHint)
}

func TestGetTFEPolicySetDetailsArgumentsSchema(t *testing.T) {
	schema, err := jsonschema.For[GetTFEPolicySetDetailsArguments](nil)
	require.NoError(t, err)

	assert.Equal(t, "object", schema.Type)
	assert.Equal(t, []string{"policy_set_id"}, schema.Required)
	policySetID := schema.Properties["policy_set_id"]
	require.NotNil(t, policySetID)
	assert.Equal(t, "string", policySetID.Type)
	assert.Contains(t, policySetID.Description, "polset-")
}

func TestGetTFEPolicySetDetailsOutputSchema(t *testing.T) {
	schema, ok := GetTFEPolicySetDetailsTool().OutputSchema.(*jsonschema.Schema)
	require.True(t, ok)
	assert.Equal(t, "object", schema.Type)
	require.NotNil(t, schema.AdditionalProperties)
	assert.NotNil(t, schema.AdditionalProperties.Not)

	schemaChecks := []struct {
		name     string
		response reflect.Type
		schema   *jsonschema.Schema
	}{
		{name: "details", response: reflect.TypeOf(TFEPolicySetDetails{}), schema: schema},
		{name: "policy", response: reflect.TypeOf(TFEPolicySummary{}), schema: tfePolicySummarySchema()},
		{name: "target", response: reflect.TypeOf(TFEPolicySetTarget{}), schema: tfePolicySetTargetSchema()},
		{name: "tag selector", response: reflect.TypeOf(TFEPolicySetTagSelector{}), schema: tfePolicySetTagSelectorSchema()},
		{name: "VCS repo", response: reflect.TypeOf(TFEPolicySetVCSRepo{}), schema: tfePolicySetVCSRepoSchema()},
	}
	for _, check := range schemaChecks {
		t.Run(check.name+" fields", func(t *testing.T) {
			inferred, err := jsonschema.ForType(check.response, nil)
			require.NoError(t, err)
			assert.Equal(t, inferred.PropertyOrder, check.schema.PropertyOrder)
			assert.Len(t, check.schema.Properties, len(inferred.Properties))
			for _, name := range inferred.PropertyOrder {
				assert.Contains(t, check.schema.Properties, name)
			}
		})
	}

	for _, name := range []string{
		"policy_update_patterns", "policies", "workspaces", "projects",
		"workspace_exclusions", "project_exclusions", "tag_selectors",
	} {
		property := schema.Properties[name]
		require.NotNil(t, property, "missing %s", name)
		assert.Equal(t, "array", property.Type, name)
		assert.Empty(t, property.Types, name)
		require.NotNil(t, property.Items, name)
	}
	for _, name := range []string{
		"policies_truncated", "workspaces_truncated", "projects_truncated",
		"workspace_exclusions_truncated", "project_exclusions_truncated",
	} {
		property := schema.Properties[name]
		require.NotNil(t, property, "missing %s", name)
		assert.Equal(t, "boolean", property.Type, name)
		assert.Contains(t, schema.Required, name)
	}

	resolved, err := schema.Resolve(nil)
	require.NoError(t, err)
	overridable := true

	responses := []*TFEPolicySetDetails{
		tfePolicySetDetails(&tfe.PolicySet{ID: "polset-empty", Name: "empty"}),
		{
			ID:                       "polset-populated",
			Name:                     "production",
			Description:              "Production guardrails",
			Kind:                     "sentinel",
			Overridable:              &overridable,
			PolicyToolVersion:        "0.31.0",
			PoliciesPath:             "policies/production",
			CreatedAt:                "2026-12-14T10:00:00Z",
			UpdatedAt:                "2026-12-14T11:00:00Z",
			OrganizationName:         "example-org",
			PolicyUpdatePatterns:     []string{"policies/**"},
			TagSelectorMatchingLogic: "all",
			Policies: []TFEPolicySummary{{
				ID:               "pol-123",
				Name:             "require-tags",
				Kind:             "sentinel",
				EnforcementLevel: "advisory",
			}},
			Workspaces:          []TFEPolicySetTarget{{ID: "ws-123", Name: "production"}},
			Projects:            []TFEPolicySetTarget{},
			WorkspaceExclusions: []TFEPolicySetTarget{},
			ProjectExclusions:   []TFEPolicySetTarget{},
			TagSelectors: []TFEPolicySetTagSelector{{
				Key: "environment",
			}},
			VCSRepo: &TFEPolicySetVCSRepo{
				Identifier:        "example/policies",
				DisplayIdentifier: "example/policies",
				Branch:            "main",
				RepositoryHTTPURL: "https://example.test/example/policies",
				ServiceProvider:   "github",
				SourceDirectory:   "/policy-sets",
			},
		},
	}

	for _, response := range responses {
		data, err := json.Marshal(response)
		require.NoError(t, err)
		var value any
		require.NoError(t, json.Unmarshal(data, &value))
		assert.NoError(t, resolved.Validate(&value), string(data))
	}
}

func TestGetTFEPolicySetDetailsFuncRejectsBlankPolicySetID(t *testing.T) {
	tests := []struct {
		name        string
		policySetID string
	}{
		{name: "empty", policySetID: ""},
		{name: "whitespace only", policySetID: " \t\n "},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := GetTFEPolicySetDetailsFunc(t.Context(), nil, GetTFEPolicySetDetailsArguments{PolicySetID: test.policySetID})

			require.EqualError(t, err, "policy_set_id must not be blank")
		})
	}
}

func TestTFEPolicySetDetailsCoversPolicySetAttributes(t *testing.T) {
	assertMapsAllAttributes(t, reflect.TypeOf(tfe.PolicySet{}), reflect.TypeOf(TFEPolicySetDetails{}), nil)
}

func TestTFEPolicySetDetails(t *testing.T) {
	overridable := true
	tagValue := "production"
	matchingLogic := "all"
	createdAt := time.Date(2026, time.December, 13, 9, 0, 0, 0, time.UTC)
	updatedAt := createdAt.Add(time.Hour)

	details := tfePolicySetDetails(&tfe.PolicySet{
		ID:                   "polset-123",
		Name:                 "production",
		Description:          "Production guardrails",
		Kind:                 tfe.Sentinel,
		Overridable:          &overridable,
		AgentEnabled:         true,
		PolicyToolVersion:    "0.31.0",
		PoliciesPath:         "policies/production",
		PolicyCount:          1,
		WorkspaceCount:       1,
		ProjectCount:         1,
		CreatedAt:            createdAt,
		UpdatedAt:            updatedAt,
		Organization:         &tfe.Organization{Name: "example-org"},
		PolicyUpdatePatterns: []string{"policies/**"},
		Policies: []*tfe.Policy{nil, {
			ID:               "pol-123",
			Name:             "require-tags",
			Description:      "Requires owner tags",
			Kind:             tfe.Sentinel,
			EnforcementLevel: tfe.EnforcementAdvisory,
		}},
		Workspaces:          []*tfe.Workspace{nil, {ID: "ws-123", Name: "workspace"}},
		Projects:            []*tfe.Project{{ID: "prj-123", Name: "project"}},
		WorkspaceExclusions: []*tfe.Workspace{{ID: "ws-456", Name: "excluded workspace"}},
		ProjectExclusions:   []*tfe.Project{{ID: "prj-456", Name: "excluded project"}},
		TagSelectors: []*tfe.PolicySetTagSelectorAttr{{
			Key:       "environment",
			Value:     &tagValue,
			IsExclude: false,
		}, nil},
		TagSelectorMatchingLogic: &matchingLogic,
		VCSRepo: &tfe.VCSRepo{
			Identifier:        "example/policies",
			DisplayIdentifier: "example/policies",
			Branch:            "main",
			IngressSubmodules: true,
			OAuthTokenID:      "ot-secret-reference",
			WebhookURL:        "https://example.test/secret-webhook",
			RepositoryHTTPURL: "https://example.test/example/policies",
			ServiceProvider:   "github",
			SourceDirectory:   "/policy-sets",
		},
	})

	assert.Equal(t, "polset-123", details.ID)
	assert.Equal(t, "example-org", details.OrganizationName)
	assert.Equal(t, createdAt.Format(time.RFC3339Nano), details.CreatedAt)
	assert.Equal(t, updatedAt.Format(time.RFC3339Nano), details.UpdatedAt)
	assert.Equal(t, []TFEPolicySummary{{
		ID:               "pol-123",
		Name:             "require-tags",
		Description:      "Requires owner tags",
		Kind:             "sentinel",
		EnforcementLevel: "advisory",
	}}, details.Policies)
	assert.Equal(t, []TFEPolicySetTarget{{ID: "ws-123", Name: "workspace"}}, details.Workspaces)
	assert.Equal(t, []TFEPolicySetTarget{{ID: "prj-123", Name: "project"}}, details.Projects)
	assert.False(t, details.PoliciesTruncated)
	assert.False(t, details.WorkspacesTruncated)
	assert.False(t, details.ProjectsTruncated)
	assert.False(t, details.WorkspaceExclusionsTruncated)
	assert.False(t, details.ProjectExclusionsTruncated)
	assert.Equal(t, matchingLogic, details.TagSelectorMatchingLogic)
	require.NotNil(t, details.VCSRepo)
	assert.Equal(t, "example/policies", details.VCSRepo.Identifier)

	data, err := json.Marshal(details.VCSRepo)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "ot-secret-reference")
	assert.NotContains(t, string(data), "secret-webhook")

	empty := tfePolicySetDetails(&tfe.PolicySet{})
	assert.NotNil(t, empty.PolicyUpdatePatterns)
	assert.NotNil(t, empty.Policies)
	assert.NotNil(t, empty.Workspaces)
	assert.NotNil(t, empty.Projects)
	assert.NotNil(t, empty.WorkspaceExclusions)
	assert.NotNil(t, empty.ProjectExclusions)
	assert.NotNil(t, empty.TagSelectors)
}

func TestTFEPolicySetDetailsLimitsRelationships(t *testing.T) {
	tests := []struct {
		name      string
		count     int
		truncated bool
	}{
		{name: "at limit", count: maxPolicySetRelationshipItems},
		{name: "over limit", count: maxPolicySetRelationshipItems + 1, truncated: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			policySet := &tfe.PolicySet{
				PolicyCount:    test.count,
				WorkspaceCount: test.count,
				ProjectCount:   test.count,
			}
			for range test.count {
				policySet.Policies = append(policySet.Policies, &tfe.Policy{})
				policySet.Workspaces = append(policySet.Workspaces, &tfe.Workspace{})
				policySet.Projects = append(policySet.Projects, &tfe.Project{})
				policySet.WorkspaceExclusions = append(policySet.WorkspaceExclusions, &tfe.Workspace{})
				policySet.ProjectExclusions = append(policySet.ProjectExclusions, &tfe.Project{})
			}

			details := tfePolicySetDetails(policySet)
			expected := min(test.count, maxPolicySetRelationshipItems)
			assert.Len(t, details.Policies, expected)
			assert.Len(t, details.Workspaces, expected)
			assert.Len(t, details.Projects, expected)
			assert.Len(t, details.WorkspaceExclusions, expected)
			assert.Len(t, details.ProjectExclusions, expected)
			assert.Equal(t, test.truncated, details.PoliciesTruncated)
			assert.Equal(t, test.truncated, details.WorkspacesTruncated)
			assert.Equal(t, test.truncated, details.ProjectsTruncated)
			assert.Equal(t, test.truncated, details.WorkspaceExclusionsTruncated)
			assert.Equal(t, test.truncated, details.ProjectExclusionsTruncated)
			assert.Equal(t, test.count, details.PolicyCount)
			assert.Equal(t, test.count, details.WorkspaceCount)
			assert.Equal(t, test.count, details.ProjectCount)
		})
	}
}
